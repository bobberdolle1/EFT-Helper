package main

import "context"

func init() {
	radioSubcommandHook = func(ctx context.Context, args []string) error {
		cfg, err := parseRadioArgs(args)
		if err != nil {
			return err
		}
		return runRadioCompanion(ctx, cfg)
	}
}
