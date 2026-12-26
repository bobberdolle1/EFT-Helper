//go:build !windows

package main

import "context"

// runRadioHotkeys is a clean no-op on non-Windows platforms so Linux builds and tests pass effortlessly.
func runRadioHotkeys(ctx context.Context, bindings []radioHotkey, beep bool, logf func(string, ...any), onTrigger func(radioHotkey)) error {
	if logf != nil {
		logf("INFO hotkeys: OS global hotkeys are only active on Windows (skipped %d bindings)", len(bindings))
	}
	<-ctx.Done()
	return nil
}

func startRadioUpdates(context.Context, func(string, ...any)) func() bool { return nil }

func eftDocumentsDir() string { return "" }

func discoverEFTInstallFromRegistry() []string {
	return nil
}
