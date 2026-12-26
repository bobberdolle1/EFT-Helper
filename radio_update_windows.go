package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Only the installed desktop companion participates, never a portable build
// or a CLI in another directory. Presence of the local script is the opt-in.
func startRadioUpdates(ctx context.Context, logf func(string, ...any)) func() bool {
	exe, err := os.Executable()
	dir := filepath.Join(os.Getenv("LOCALAPPDATA"), "EftShtab")
	if err != nil || !strings.EqualFold(exe, filepath.Join(dir, "eft-radio.exe")) {
		return nil
	}
	// The watcher baselines and transport are initialized. Do not depend on
	// Internet access or the availability of the player's server for rollback.
	pid := fmt.Sprint(os.Getpid())
	if err := os.WriteFile(filepath.Join(dir, "radio-ready"), []byte(pid+" "+appVersion), 0600); err != nil {
		logf("WARN radio: cannot report startup: %v", err)
	}
	script := filepath.Join(dir, "radio-update.ps1")
	enabled := func() bool {
		_, err := os.Stat(script)
		return err == nil
	}
	go func() {
		timer := time.NewTimer(time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			if !enabled() {
				timer.Reset(time.Minute)
				continue
			}
			// The updater must outlive this process during an atomic swap.
			ps := filepath.Join(os.Getenv("SystemRoot"), `System32\WindowsPowerShell\v1.0\powershell.exe`)
			cmd := exec.Command(ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "RemoteSigned", "-File", script, "-RadioPID", pid, "-CurrentVersion", appVersion)
			cmd.Dir = dir
			cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
			delay := 6 * time.Hour
			if err := cmd.Run(); err != nil {
				if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 10 {
					delay = 10 * time.Minute // EFT still open
				} else {
					logf("WARN radio: update check failed (%v); see radio-update.log", err)
					delay = 30 * time.Minute
				}
			}
			timer.Reset(delay)
		}
	}()
	return enabled
}
