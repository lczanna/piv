package main

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"strings"
	"time"

	"piv/internal/filecube"
	"piv/internal/server"
)

type serviceOptions struct {
	Host    string
	Port    int
	IdleTTL time.Duration
}

func runService(args []string) error {
	opts, err := parseServiceOptions(args)
	if err != nil {
		return err
	}
	dispatcher := filecube.NewDispatcher(filecube.Options{
		Catalog: "piv",
		IdleTTL: opts.IdleTTL,
	})
	bindAddr := net.JoinHostPort(opts.Host, fmt.Sprintf("%d", opts.Port))
	fmt.Printf("Piv service XMLA endpoint: http://%s:%d/xmla\n", endpointHost(opts.Host), opts.Port)
	return server.New(bindAddr, dispatcher).Start()
}

func parseServiceOptions(args []string) (serviceOptions, error) {
	fs := flag.NewFlagSet("service", flag.ContinueOnError)
	host := fs.String("host", "127.0.0.1", "bind host")
	port := fs.Int("port", filecube.DefaultPort, "XMLA port")
	idleMinutes := fs.Int("idle-minutes", 60, "minutes before an inactive file connection is dropped")
	if err := fs.Parse(args); err != nil {
		return serviceOptions{}, err
	}
	if fs.NArg() != 0 {
		return serviceOptions{}, errors.New("service does not take a file path; use piv open <file>")
	}
	opts := serviceOptions{
		Host:    strings.TrimSpace(*host),
		Port:    *port,
		IdleTTL: time.Duration(*idleMinutes) * time.Minute,
	}
	normalizedHost, err := normalizeLoopbackHost(opts.Host)
	if err != nil {
		return serviceOptions{}, err
	}
	opts.Host = normalizedHost
	if opts.Port <= 0 {
		opts.Port = filecube.DefaultPort
	}
	if opts.IdleTTL <= 0 {
		opts.IdleTTL = time.Hour
	}
	return opts, nil
}
