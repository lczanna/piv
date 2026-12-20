package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type replayOptions struct {
	FixtureDir string
	GoURL      string
	RefURL     string
	WriteDiffs string
}

func runReplay(args []string) error {
	opts, err := parseReplayOptions(args)
	if err != nil {
		return err
	}
	return runReplayImpl(opts)
}

func parseReplayOptions(args []string) (replayOptions, error) {
	fs := flag.NewFlagSet("replay", flag.ContinueOnError)
	goURL := fs.String("go-url", "http://127.0.0.1:8080/xmla", "go endpoint URL")
	var refURL string
	fs.StringVar(&refURL, "ref-url", "", "reference endpoint URL to compare against")
	fs.StringVar(&refURL, "python-url", "", "deprecated alias for --ref-url")
	writeDiffs := fs.String("write-diffs", "", "optional directory for mismatch payloads")
	if err := fs.Parse(normalizeReplayArgs(args)); err != nil {
		return replayOptions{}, err
	}
	if fs.NArg() < 1 {
		return replayOptions{}, errors.New("replay requires a fixture directory")
	}
	if strings.TrimSpace(refURL) == "" {
		return replayOptions{}, errors.New("replay requires --ref-url")
	}

	opts := replayOptions{
		FixtureDir: fs.Arg(0),
		GoURL:      strings.TrimSpace(*goURL),
		RefURL:     strings.TrimSpace(refURL),
		WriteDiffs: strings.TrimSpace(*writeDiffs),
	}
	return opts, nil
}

func normalizeReplayArgs(args []string) []string {
	flags := make([]string, 0, len(args))
	positionals := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		token := args[i]
		if !strings.HasPrefix(token, "-") {
			positionals = append(positionals, token)
			continue
		}
		flags = append(flags, token)
		if strings.HasPrefix(token, "--") && !strings.Contains(token, "=") && replayFlagTakesValue(token) {
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				flags = append(flags, args[i+1])
				i++
			}
		}
	}
	return append(flags, positionals...)
}

func replayFlagTakesValue(flagName string) bool {
	switch flagName {
	case "--go-url", "--ref-url", "--python-url", "--write-diffs":
		return true
	default:
		return false
	}
}

func runReplayImpl(opts replayOptions) error {
	files, err := requestFixtureFiles(opts.FixtureDir)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("no request fixtures found in %s", opts.FixtureDir)
	}

	if opts.WriteDiffs != "" {
		if err := os.MkdirAll(opts.WriteDiffs, 0o755); err != nil {
			return err
		}
	}

	client := &http.Client{Timeout: 60 * time.Second}
	mismatchCount := 0
	for _, file := range files {
		requestXML, err := os.ReadFile(file)
		if err != nil {
			return err
		}

		goResp, err := postSOAP(client, opts.GoURL, requestXML)
		if err != nil {
			return fmt.Errorf("go endpoint failed for %s: %w", filepath.Base(file), err)
		}
		refResp, err := postSOAP(client, opts.RefURL, requestXML)
		if err != nil {
			return fmt.Errorf("reference endpoint failed for %s: %w", filepath.Base(file), err)
		}

		normGo := normalizeXML(goResp)
		normRef := normalizeXML(refResp)
		if normGo != normRef {
			mismatchCount++
			fmt.Printf("mismatch: %s\n", filepath.Base(file))
			if opts.WriteDiffs != "" {
				base := strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
				if err := os.WriteFile(filepath.Join(opts.WriteDiffs, base+".go.xml"), goResp, 0o644); err != nil {
					return err
				}
				if err := os.WriteFile(filepath.Join(opts.WriteDiffs, base+".ref.xml"), refResp, 0o644); err != nil {
					return err
				}
			}
		} else {
			fmt.Printf("ok: %s\n", filepath.Base(file))
		}
	}

	fmt.Printf("replay summary: total=%d mismatches=%d\n", len(files), mismatchCount)
	if mismatchCount > 0 {
		return fmt.Errorf("replay found %d mismatches", mismatchCount)
	}
	return nil
}

func requestFixtureFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	files := []string{}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := strings.ToLower(entry.Name())
		if strings.HasSuffix(name, ".xml") && (strings.Contains(name, "request") || strings.HasPrefix(name, "req_")) {
			files = append(files, filepath.Join(dir, entry.Name()))
		}
	}
	sort.Strings(files)
	return files, nil
}

func postSOAP(client *http.Client, url string, body []byte) ([]byte, error) {
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "text/xml")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func normalizeXML(input []byte) string {
	dec := xml.NewDecoder(bytes.NewReader(input))
	var out strings.Builder
	stack := make([]xml.Name, 0, 8)

	for {
		tok, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				break
			}
			return collapseWhitespace(string(input))
		}

		switch t := tok.(type) {
		case xml.StartElement:
			stack = append(stack, t.Name)
			out.WriteByte('<')
			writeXMLName(&out, t.Name)
			if len(t.Attr) > 0 {
				attrs := make([]xml.Attr, 0, len(t.Attr))
				for _, attr := range t.Attr {
					if attr.Name.Space == "xmlns" || (attr.Name.Space == "" && attr.Name.Local == "xmlns") {
						continue
					}
					if strings.EqualFold(t.Name.Local, "Session") && strings.EqualFold(attr.Name.Local, "SessionId") {
						attr.Value = "{session}"
					}
					attrs = append(attrs, attr)
				}
				sort.Slice(attrs, func(i, j int) bool {
					li := attrs[i].Name.Space + ":" + attrs[i].Name.Local
					lj := attrs[j].Name.Space + ":" + attrs[j].Name.Local
					return li < lj
				})
				for _, attr := range attrs {
					out.WriteByte(' ')
					writeXMLName(&out, attr.Name)
					out.WriteString(`="`)
					xml.EscapeText(&out, []byte(attr.Value))
					out.WriteByte('"')
				}
			}
			out.WriteByte('>')
		case xml.EndElement:
			out.WriteString("</")
			writeXMLName(&out, t.Name)
			out.WriteByte('>')
			if n := len(stack); n > 0 {
				stack = stack[:n-1]
			}
		case xml.CharData:
			text := strings.TrimSpace(string(t))
			if text == "" {
				continue
			}
			if len(stack) > 0 && strings.EqualFold(stack[len(stack)-1].Local, "faultstring") {
				text = normalizeReplayFaultString(text)
			}
			xml.EscapeText(&out, []byte(text))
		}
	}
	return out.String()
}

func normalizeReplayFaultString(text string) string {
	trimmed := strings.TrimSpace(text)
	lower := strings.ToLower(trimmed)
	if strings.Contains(lower, "invalid xmla request") ||
		strings.Contains(lower, "xml syntax error") ||
		strings.Contains(lower, "specification mandates value for attribute xml") {
		return "{invalid-xml-fault}"
	}
	return trimmed
}

func writeXMLName(out *strings.Builder, name xml.Name) {
	if name.Space != "" {
		out.WriteString(name.Space)
		out.WriteByte(':')
	}
	out.WriteString(name.Local)
}

func collapseWhitespace(in string) string {
	return strings.Join(strings.Fields(in), " ")
}
