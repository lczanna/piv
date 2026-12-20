package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Store only user-confirmed links. The original path always wins if it
// exists again. These are local preferences, never workbook edits.
type sourceLinks string

func (dir sourceLinks) filename(original string) string {
	key := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(original))))
	return filepath.Join(string(dir), fmt.Sprintf("%x.link", key))
}

func (dir sourceLinks) resolve(original string) string {
	data, err := os.ReadFile(dir.filename(original))
	if err != nil {
		return ""
	}
	chosen := string(data)
	if !filepath.IsAbs(chosen) || !isSupportedOpenFile(chosen) {
		return ""
	}
	return chosen
}

func (dir sourceLinks) save(original, chosen string) error {
	if !filepath.IsAbs(original) || !filepath.IsAbs(chosen) || !isSupportedOpenFile(original) || !isSupportedOpenFile(chosen) {
		return fmt.Errorf("choose a CSV or Parquet file")
	}
	if _, err := os.Stat(original); !os.IsNotExist(err) {
		return fmt.Errorf("the original path is no longer missing. Refresh the PivotTable")
	}
	info, err := os.Stat(chosen)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("choose a file")
	}
	if err := os.MkdirAll(string(dir), 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(string(dir), "link-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(chosen)
	closed := tmp.Close()
	if err != nil {
		return err
	}
	if closed != nil {
		return closed
	}
	return os.Rename(tmp.Name(), dir.filename(original))
}
