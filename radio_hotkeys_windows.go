//go:build windows

package main

import (
	"context"
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

const (
	winModAlt      = 0x0001
	winModControl  = 0x0002
	winModNoRepeat = 0x4000

	winWMHotkey = 0x0312
	winWMQuit   = 0x0012

	winMBOK = 0x00000000

	winHKEYCurrentUser  = ^uintptr(0x7ffffffe)
	winHKEYLocalMachine = ^uintptr(0x7ffffffd)
	winKeyRead          = 0x20019
	winKeyWOW6432Key    = 0x0200
	winRegSZ            = 1
	winRegExpandSZ      = 2
)

var (
	user32DLL             = syscall.NewLazyDLL("user32.dll")
	procRegisterHotKey    = user32DLL.NewProc("RegisterHotKey")
	procUnregisterHotKey  = user32DLL.NewProc("UnregisterHotKey")
	procGetMessageW       = user32DLL.NewProc("GetMessageW")
	procPeekMessageW      = user32DLL.NewProc("PeekMessageW")
	procPostThreadMessage = user32DLL.NewProc("PostThreadMessageW")
	procMessageBeep       = user32DLL.NewProc("MessageBeep")

	kernel32DLL            = syscall.NewLazyDLL("kernel32.dll")
	procGetCurrentThreadID = kernel32DLL.NewProc("GetCurrentThreadId")

	advapi32DLL       = syscall.NewLazyDLL("advapi32.dll")
	procRegOpenKeyExW = advapi32DLL.NewProc("RegOpenKeyExW")
	procRegQueryValW  = advapi32DLL.NewProc("RegQueryValueExW")
	procRegCloseKey   = advapi32DLL.NewProc("RegCloseKey")
)

type winPoint struct {
	X int32
	Y int32
}

// winMsg mirrors the Win32 MSG struct layout on both amd64 and 386.
type winMsg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      winPoint
	Private uint32
}

// runRadioHotkeys registers passive OS-level global hotkeys (zero overlays, zero hooks,
// zero input injection) on a dedicated locked OS thread and dispatches triggers until ctx ends.
func runRadioHotkeys(ctx context.Context, bindings []radioHotkey, cfg radioConfig, logf func(string, ...any), onTrigger func(radioHotkey)) error {
	if len(bindings) == 0 {
		<-ctx.Done()
		return nil
	}

	type startResult struct {
		tid uint32
		err error
	}
	started := make(chan startResult, 1)
	loopDone := make(chan struct{})

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(loopDone)

		tidR, _, _ := procGetCurrentThreadID.Call()
		tid := uint32(tidR)

		// Force Win32 message queue creation on this OS thread before registering hotkeys
		// or receiving WM_QUIT from the cancellation watcher.
		var msg winMsg
		procPeekMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, 0)

		byID := make(map[int]radioHotkey, len(bindings))
		registeredIDs := make([]int, 0, len(bindings))
		for _, b := range bindings {
			r, _, callErr := procRegisterHotKey.Call(
				0,
				uintptr(b.ID),
				uintptr(winModControl|winModAlt|winModNoRepeat),
				uintptr(b.VK),
			)
			if r == 0 {
				if logf != nil {
					logf("WARN hotkeys: failed to register %s (%s): %v", b.Combo, b.Action, callErr)
				}
				continue
			}
			byID[b.ID] = b
			registeredIDs = append(registeredIDs, b.ID)
			if logf != nil {
				logf("INFO hotkeys: registered %s -> %s (%s)", b.Combo, b.Action, b.Label)
			}
		}

		defer func() {
			for _, id := range registeredIDs {
				procUnregisterHotKey.Call(0, uintptr(id))
			}
		}()

		if len(registeredIDs) == 0 {
			started <- startResult{err: fmt.Errorf("no global hotkeys could be registered")}
			return
		}
		started <- startResult{tid: tid}

		lastTrigger := make(map[int]time.Time, len(registeredIDs))
		var speaker radioSpeaker
		for {
			ret, _, callErr := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
			// GetMessageW returns: >0 message received, 0 WM_QUIT, -1 error.
			signed := int32(ret)
			if signed <= 0 {
				if signed < 0 && logf != nil {
					logf("WARN hotkeys: GetMessageW exited with error: %v", callErr)
				}
				return
			}
			if msg.Message != winWMHotkey {
				continue
			}
			id := int(msg.WParam)
			binding, ok := byID[id]
			if !ok {
				continue
			}
			now := time.Now()
			if now.Sub(lastTrigger[id]) < 600*time.Millisecond {
				continue
			}
			lastTrigger[id] = now
			if binding.Action == string(quickVoice) || binding.Action == string(chatVoice) {
				speaker.start(ctx, cfg, binding, logf)
				continue
			}
			if cfg.Beep {
				playRadioBeep()
			}
			if onTrigger != nil {
				onTrigger(binding)
			}
		}
	}()

	res := <-started
	if res.err != nil {
		if logf != nil {
			logf("WARN hotkeys: %v (watcher continues without hotkeys)", res.err)
		}
		<-ctx.Done()
		return nil
	}

	// Wake the locked OS thread's GetMessageW loop cleanly when context is canceled.
	select {
	case <-ctx.Done():
		for range 5 {
			r, _, _ := procPostThreadMessage.Call(uintptr(res.tid), winWMQuit, 0, 0)
			if r != 0 {
				break
			}
			select {
			case <-loopDone:
				return nil
			case <-time.After(25 * time.Millisecond):
			}
		}
		select {
		case <-loopDone:
		case <-time.After(2 * time.Second):
		}
	case <-loopDone:
	}
	return nil
}

func playRadioBeep() {
	procMessageBeep.Call(winMBOK)
}

// Windows can redirect Documents (e.g. OneDrive) before the game creates
// its screenshot folder. CSIDL_FLAG_DONT_VERIFY avoids creating it.
func eftDocumentsDir() string {
	const personal = 0x0005 | 0x4000
	var path [syscall.MAX_PATH]uint16
	getFolder := syscall.NewLazyDLL("shell32.dll").NewProc("SHGetFolderPathW")
	if hr, _, _ := getFolder.Call(0, personal, 0, 0, uintptr(unsafe.Pointer(&path[0]))); hr != 0 {
		return ""
	}
	return syscall.UTF16ToString(path[:])
}

// discoverEFTInstallFromRegistry performs a passive read-only registry lookup for
// Battlestate Games' official uninstall/install directory entries.
func discoverEFTInstallFromRegistry() []string {
	type regProbe struct {
		root   uintptr
		subkey string
		value  string
		access uint32
	}
	probes := []regProbe{
		{winHKEYLocalMachine, `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\EscapeFromTarkov`, "InstallLocation", winKeyRead},
		{winHKEYLocalMachine, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\EscapeFromTarkov`, "InstallLocation", winKeyRead | winKeyWOW6432Key},
		{winHKEYLocalMachine, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\EscapeFromTarkov`, "InstallLocation", winKeyRead},
		{winHKEYCurrentUser, `Software\Battlestate Games\Escape from Tarkov`, "InstallLocation", winKeyRead},
		{winHKEYCurrentUser, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\EscapeFromTarkov`, "InstallLocation", winKeyRead},
		{winHKEYLocalMachine, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\Steam App 3932890`, "InstallLocation", winKeyRead},
		{winHKEYLocalMachine, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\Steam App 3932890`, "InstallLocation", winKeyRead | winKeyWOW6432Key},
	}
	var out []string
	seen := map[string]bool{}
	for _, p := range probes {
		if val := readWinRegString(p.root, p.subkey, p.value, p.access); val != "" && !seen[val] {
			seen[val] = true
			out = append(out, val)
		}
	}
	return out
}

func readWinRegString(root uintptr, subkey, valueName string, access uint32) string {
	subkeyPtr, err := syscall.UTF16PtrFromString(subkey)
	if err != nil {
		return ""
	}
	var hKey uintptr
	r, _, _ := procRegOpenKeyExW.Call(
		root,
		uintptr(unsafe.Pointer(subkeyPtr)),
		0,
		uintptr(access),
		uintptr(unsafe.Pointer(&hKey)),
	)
	if r != 0 || hKey == 0 {
		return ""
	}
	defer procRegCloseKey.Call(hKey)

	valPtr, err := syscall.UTF16PtrFromString(valueName)
	if err != nil {
		return ""
	}
	var regType uint32
	var size uint32
	r, _, _ = procRegQueryValW.Call(
		hKey,
		uintptr(unsafe.Pointer(valPtr)),
		0,
		uintptr(unsafe.Pointer(&regType)),
		0,
		uintptr(unsafe.Pointer(&size)),
	)
	if r != 0 || size == 0 || size > 4096 || (regType != winRegSZ && regType != winRegExpandSZ) {
		return ""
	}
	buf := make([]uint16, size/2+1)
	r, _, _ = procRegQueryValW.Call(
		hKey,
		uintptr(unsafe.Pointer(valPtr)),
		0,
		uintptr(unsafe.Pointer(&regType)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
	)
	if r != 0 {
		return ""
	}
	return syscall.UTF16ToString(buf)
}
