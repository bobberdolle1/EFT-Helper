package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	winMM         = windows.NewLazySystemDLL("winmm.dll")
	waveOpen      = winMM.NewProc("waveInOpen")
	waveClose     = winMM.NewProc("waveInClose")
	wavePrepare   = winMM.NewProc("waveInPrepareHeader")
	waveUnprepare = winMM.NewProc("waveInUnprepareHeader")
	waveAdd       = winMM.NewProc("waveInAddBuffer")
	waveStart     = winMM.NewProc("waveInStart")
	waveReset     = winMM.NewProc("waveInReset")
	wavePlay      = winMM.NewProc("PlaySoundW")
	keyState      = user32DLL.NewProc("GetAsyncKeyState")
	voiceBusy     atomic.Bool
)

// WAVEFORMATEX and WAVEHDR. WinMM owns the two pinned buffers only between
// waveInPrepareHeader and waveInUnprepareHeader, not during the HTTP request.
type radioPCM struct {
	format, channels       uint16
	rate, bytesPerSecond   uint32
	alignment, bits, extra uint16
}
type radioWaveHeader struct {
	data             *byte
	length, recorded uint32
	user             uintptr
	flags, loops     uint32
	next, reserved   uintptr
}

func voiceKeyHeld() bool {
	// Only check the registered push-to-talk key, and only after WM_HOTKEY.
	down, _, _ := keyState.Call(0x36)
	return down&0x8000 != 0
}

func recordRadioVoice(ctx context.Context) ([]byte, error) {
	format := radioPCM{format: 1, channels: 1, rate: 16000, bytesPerSecond: 32000, alignment: 2, bits: 16}
	var dev uintptr
	if code, _, _ := waveOpen.Call(uintptr(unsafe.Pointer(&dev)), 0xffffffff, uintptr(unsafe.Pointer(&format)), 0, 0, 0); code != 0 {
		return nil, fmt.Errorf("микрофон недоступен: Windows %d", code)
	}
	defer waveClose.Call(dev)
	buf := make([]byte, voicePCMMax)
	h := radioWaveHeader{data: &buf[0], length: uint32(len(buf))}
	var pins runtime.Pinner
	pins.Pin(&h)
	pins.Pin(&buf[0])
	defer pins.Unpin()
	ptr, size := uintptr(unsafe.Pointer(&h)), unsafe.Sizeof(h)
	if code, _, _ := wavePrepare.Call(dev, ptr, size); code != 0 {
		return nil, fmt.Errorf("prepare PCM: %d", code)
	}
	defer waveUnprepare.Call(dev, ptr, size)
	if !voiceKeyHeld() {
		return nil, nil
	}
	if code, _, _ := waveAdd.Call(dev, ptr, size); code != 0 {
		return nil, fmt.Errorf("buffer PCM: %d", code)
	}
	if code, _, _ := waveStart.Call(dev); code != 0 {
		waveReset.Call(dev)
		return nil, fmt.Errorf("capture PCM: %d", code)
	}
	deadline := time.Now().Add(6 * time.Second)
	for ctx.Err() == nil && time.Now().Before(deadline) && voiceKeyHeld() {
		time.Sleep(20 * time.Millisecond)
	}
	// Reset synchronously returns the partially filled buffer on key-up.
	if code, _, _ := waveReset.Call(dev); code != 0 {
		return nil, fmt.Errorf("finish PCM: %d", code)
	}
	if ctx.Err() != nil || h.recorded < 8000 {
		return nil, nil
	}
	return buf[:h.recorded], nil
}

func voiceConsent() (bool, error) {
	dir := filepath.Join(os.Getenv("LOCALAPPDATA"), "EftShtab")
	file := filepath.Join(dir, "voice-enabled")
	if _, err := os.Stat(file); err == nil {
		return true, nil
	} else if !os.IsNotExist(err) {
		return false, err
	}
	msg, _ := syscall.UTF16PtrFromString("Включить голосовой канал?\n\nТолько при удержании 6 после Ctrl+Alt+6 рация передаёт до 6 секунд звука в ваш Штаб для распознавания. Записи не сохраняются.\n\nДля первого вопроса нажмите сочетание ещё раз. Отключить: Radio.cmd → 4.")
	title, _ := syscall.UTF16PtrFromString("Штаб · микрофон")
	// MB_YESNO | MB_ICONQUESTION | MB_DEFBUTTON2 | MB_SETFOREGROUND
	choice, _, _ := user32DLL.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), 0x10124)
	if choice != 6 {
		return false, nil
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return false, err
	}
	return false, os.WriteFile(file, []byte("1"), 0600)
}

func startVoiceQuestion(ctx context.Context, cfg radioConfig, logf func(string, ...any)) {
	if !voiceBusy.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer voiceBusy.Store(false)
		if err := askRadioVoice(ctx, cfg); err != nil && ctx.Err() == nil {
			logf("WARN voice: %v", err)
			if cfg.Beep {
				procMessageBeep.Call(0x10)
			}
		}
	}()
}

func askRadioVoice(ctx context.Context, cfg radioConfig) error {
	if ok, err := voiceConsent(); err != nil || !ok {
		return err
	}
	pcm, err := recordRadioVoice(ctx)
	if err != nil || len(pcm) == 0 {
		return err
	}
	var wav []byte
	if cfg.Token == "" && cfg.SSHHost != "" {
		ctx, cancel := context.WithTimeout(ctx, 28*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "ssh", "-T", "-oBatchMode=yes", "-oConnectTimeout=5", "--", cfg.SSHHost, env("EFT_REMOTE_BIN", ".local/bin/eft-shtab")+" voice")
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		cmd.Stdin = bytes.NewReader(pcm)
		wav, err = cmd.Output()
		if err == nil && !voiceAudio(wav) {
			return errors.New("voice unavailable")
		}
	} else {
		wav, err = cfg.requestVoice(ctx, pcm)
	}
	if err != nil {
		return err
	}
	// SND_MEMORY | SND_NODEFAULT. Synchronous on this worker, never on the hotkey loop.
	ok, _, _ := wavePlay.Call(uintptr(unsafe.Pointer(&wav[0])), 0, 6)
	if ok == 0 {
		return errors.New("не удалось воспроизвести ответ")
	}
	return nil
}
