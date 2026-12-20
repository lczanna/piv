package main

import (
	"errors"
	"flag"
	"os"
	"strings"
)

type serveOptions struct {
	FilePath string
	Table    string
	Model    string
	Host     string
	Port     int
	NoOpen   bool
}

func runServe(args []string) error {
	opts, err := parseServeOptions(args)
	if err != nil {
		return err
	}
	return runServeImpl(opts)
}

func parseServeOptions(args []string) (serveOptions, error) {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	table := fs.String("table", "", "table name (for duckdb files)")
	host := fs.String("host", "127.0.0.1", "bind host (default loopback only)")
	port := fs.Int("port", 8080, "server port")
	model := fs.String("model", "", "model yaml path")
	noOpen := fs.Bool("no-open", false, "disable auto-open")
	if err := fs.Parse(normalizeServeArgs(args)); err != nil {
		return serveOptions{}, err
	}
	if fs.NArg() < 1 {
		return serveOptions{}, errors.New("serve requires a file path")
	}

	opts := serveOptions{
		FilePath: fs.Arg(0),
		Table:    *table,
		Model:    resolveServeModelPath(*model),
		Host:     strings.TrimSpace(*host),
		Port:     *port,
		NoOpen:   *noOpen,
	}
	normalizedHost, err := normalizeLoopbackHost(opts.Host)
	if err != nil {
		return serveOptions{}, err
	}
	opts.Host = normalizedHost
	return opts, nil
}

func normalizeServeArgs(args []string) []string {
	flags := make([]string, 0, len(args))
	positionals := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		token := args[i]
		if !strings.HasPrefix(token, "-") {
			positionals = append(positionals, token)
			continue
		}
		flags = append(flags, token)
		if !strings.Contains(token, "=") && serveFlagTakesValue(token) {
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				flags = append(flags, args[i+1])
				i++
			}
		}
	}
	return append(flags, positionals...)
}

func serveFlagTakesValue(flagName string) bool {
	switch flagName {
	case "--table", "-table", "--host", "-host", "--port", "-port", "--model", "-model":
		return true
	default:
		return false
	}
}

func resolveServeModelPath(flagModel string) string {
	model := strings.TrimSpace(flagModel)
	if model != "" {
		return model
	}
	return strings.TrimSpace(os.Getenv("CUBE_CONFIG"))
}
