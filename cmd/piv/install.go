package main

import (
	"errors"
	"flag"

	"piv/internal/filecube"
)

type installOptions struct {
	NoTask      bool
	NoMenu      bool
	ServicePort int
	ServiceHost string
}

func runInstall(args []string) error {
	opts, err := parseInstallOptions(args)
	if err != nil {
		return err
	}
	return runInstallImpl(opts)
}

func runUninstall(args []string) error {
	fs := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("uninstall does not take arguments")
	}
	return runUninstallImpl()
}

func parseInstallOptions(args []string) (installOptions, error) {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	noTask := fs.Bool("no-task", false, "skip Task Scheduler startup registration")
	noMenu := fs.Bool("no-menu", false, "skip Explorer context-menu registration")
	host := fs.String("host", "127.0.0.1", "service bind host")
	port := fs.Int("port", filecube.DefaultPort, "service port")
	if err := fs.Parse(args); err != nil {
		return installOptions{}, err
	}
	if fs.NArg() != 0 {
		return installOptions{}, errors.New("install does not take arguments")
	}
	normalizedHost, err := normalizeLoopbackHost(*host)
	if err != nil {
		return installOptions{}, err
	}
	return installOptions{
		NoTask:      *noTask,
		NoMenu:      *noMenu,
		ServiceHost: normalizedHost,
		ServicePort: *port,
	}, nil
}
