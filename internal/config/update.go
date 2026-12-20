package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// SetChoice edits one documented option without discarding comments, custom
// settings or a user's explicit PIV_* spelling of the same setting.
func SetChoice(path, key, value string) error {
	var env string
	for _, s := range Settings {
		if s.Key == key {
			env = s.Env
			break
		}
	}
	if env == "" || strings.ContainsAny(value, "\n\r") {
		return fmt.Errorf("invalid setting %q", key)
	}
	if err := EnsureFile(path); err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	text := string(data)
	eol := "\n"
	if strings.Contains(text, "\r\n") {
		eol = "\r\n"
	}
	lines := strings.Split(text, eol)
	found := false
	for i, line := range lines {
		name, _, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k := strings.TrimSpace(name)
		if strings.EqualFold(k, key) || strings.EqualFold(k, env) {
			lines[i] = name + "= " + value
			found = true
		}
	}
	text = strings.Join(lines, eol)
	if !found {
		text = strings.TrimRight(text, "\r\n") + eol + key + " = " + value + eol
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "piv-settings-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(text)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), path)
}
