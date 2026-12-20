package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"piv/internal/filecube"
)

type openOptions struct {
	FilePath string
	Host     string
	Port     int
	NoOpen   bool
}

func runOpen(args []string) error {
	opts, err := parseOpenOptions(args)
	if err != nil {
		return err
	}
	odcPath, err := generateFileODC(opts.FilePath, endpointHost(opts.Host), opts.Port)
	if err != nil {
		return err
	}
	fmt.Printf("ODC file: %s\n", odcPath)
	if !opts.NoOpen {
		if err := ensureServiceForOpen(opts); err != nil {
			return err
		}
		// Start converting/indexing the file now; Excel takes seconds to
		// start, and its first request joins the in-flight load.
		requestPrewarm(opts)
		if handled, err := launchConnectedWorkbook(opts); err != nil {
			fmt.Fprintf(os.Stderr, "Piv could not create a connected workbook. Opening the standard ODC instead. %v\n", err)
		} else if handled {
			return nil
		}
		if err := openODC(odcPath, 0); err != nil {
			return err
		}
	}
	return nil
}

func parseOpenOptions(args []string) (openOptions, error) {
	fs := flag.NewFlagSet("open", flag.ContinueOnError)
	host := fs.String("host", "127.0.0.1", "service host")
	port := fs.Int("port", filecube.DefaultPort, "service port")
	noOpen := fs.Bool("no-open", false, "write ODC without opening it")
	if err := fs.Parse(normalizeOpenArgs(args)); err != nil {
		return openOptions{}, err
	}
	if fs.NArg() != 1 {
		return openOptions{}, errors.New("open requires exactly one CSV or Parquet file path")
	}
	path, err := filepath.Abs(fs.Arg(0))
	if err != nil {
		return openOptions{}, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return openOptions{}, err
	}
	if info.IsDir() {
		return openOptions{}, fmt.Errorf("open requires a file path, got directory: %s", path)
	}
	if !isSupportedOpenFile(path) {
		return openOptions{}, fmt.Errorf("unsupported file type %q; Piv v1 supports CSV and Parquet", filepath.Ext(path))
	}
	opts := openOptions{
		FilePath: path,
		Host:     strings.TrimSpace(*host),
		Port:     *port,
		NoOpen:   *noOpen,
	}
	opts.Host, err = normalizeLoopbackHost(opts.Host)
	if err != nil {
		return openOptions{}, err
	}
	if opts.Port <= 0 {
		opts.Port = filecube.DefaultPort
	}
	return opts, nil
}

func normalizeOpenArgs(args []string) []string {
	flags := make([]string, 0, len(args))
	positionals := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		token := args[i]
		if !strings.HasPrefix(token, "-") {
			positionals = append(positionals, token)
			continue
		}
		flags = append(flags, token)
		if !strings.Contains(token, "=") && openFlagTakesValue(token) {
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				flags = append(flags, args[i+1])
				i++
			}
		}
	}
	return append(flags, positionals...)
}

func openFlagTakesValue(flagName string) bool {
	switch flagName {
	case "--host", "-host", "--port", "-port":
		return true
	default:
		return false
	}
}

func isSupportedOpenFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".csv", ".parquet", ".pq":
		return true
	default:
		return false
	}
}

// requestPrewarm asks the running service to start loading the file. It is
// best-effort: any failure just means Excel's first request does the work.
func requestPrewarm(opts openOptions) bool {
	body, err := json.Marshal(map[string]string{"path": opts.FilePath})
	if err != nil {
		return false
	}
	client := &http.Client{Timeout: time.Second}
	url := fmt.Sprintf("http://%s:%d/prewarm", endpointHost(opts.Host), opts.Port)
	resp, err := client.Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusAccepted
}
