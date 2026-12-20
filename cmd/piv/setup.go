package main

import (
	"errors"
	"flag"
)

var errSetupCancelled = errors.New("setup cancelled")

type setupOptions struct {
	NoStart        bool
	Quiet          bool
	InstallOptions installOptions
}

func runSetup(args []string) error {
	opts, err := parseSetupOptions(args)
	if err != nil {
		return err
	}
	return runSetupImpl(opts)
}

func parseSetupOptions(args []string) (setupOptions, error) {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	noStart := fs.Bool("no-start", false, "install without starting the tray")
	quiet := fs.Bool("quiet", false, "install without Windows dialog boxes")
	noTask := fs.Bool("no-task", false, "skip Task Scheduler startup registration")
	noMenu := fs.Bool("no-menu", false, "skip Explorer context-menu registration")
	host := fs.String("host", "127.0.0.1", "service bind host")
	port := fs.Int("port", 19840, "service port")
	if err := fs.Parse(args); err != nil {
		return setupOptions{}, err
	}
	if fs.NArg() != 0 {
		return setupOptions{}, errors.New("setup does not take arguments")
	}
	normalizedHost, err := normalizeLoopbackHost(*host)
	if err != nil {
		return setupOptions{}, err
	}
	return setupOptions{
		NoStart: *noStart,
		Quiet:   *quiet,
		InstallOptions: installOptions{
			NoTask:      *noTask,
			NoMenu:      *noMenu,
			ServiceHost: normalizedHost,
			ServicePort: *port,
		},
	}, nil
}
