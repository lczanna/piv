// Package config loads Piv's user settings file.
//
// The file is a short commented `key = value` list at
// %LOCALAPPDATA%\Piv\config.ini. Each friendly key maps onto the PIV_*
// environment setting the server already reads, so there is one settings
// mechanism underneath; an explicitly set environment variable always wins
// over the file. Advanced users may also write raw `PIV_NAME = value` lines.
package config

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Setting is one user-facing option in config.ini.
type Setting struct {
	Key     string
	Env     string
	Default string
	Help    string
}

// Settings lists the documented options, in file order.
var Settings = []Setting{
	{Key: "data_limit_rows", Env: "PIV_DATA_LIMIT_VISIBLE_ROWS", Default: "1000",
		Help: "Rows shown per field before the 'Others' row in the default preview. 0 shows everything (slow on big fields)."},
	{Key: "cache_dir", Env: "PIV_CACHE_DIR", Default: "",
		Help: "Where Piv keeps fast Parquet copies of CSV files. Blank = %LOCALAPPDATA%\\Piv\\cache."},
	{Key: "cache_max_gb", Env: "PIV_CACHE_MAX_GB", Default: "10",
		Help: "Cache size limit in GB; least recently opened files are removed first. 0 = no limit."},
	{Key: "memory_limit", Env: "PIV_DUCKDB_MEMORY_LIMIT", Default: "",
		Help: "Maximum memory for queries, e.g. 8GB. Blank = DuckDB default (80% of RAM)."},
	{Key: "threads", Env: "PIV_DUCKDB_THREADS", Default: "",
		Help: "Query threads. Blank = automatic."},
	{Key: "temp_directory", Env: "PIV_DUCKDB_TEMP_DIRECTORY", Default: "",
		Help: "Spill folder for queries larger than memory. Blank = DuckDB default."},
}

// DefaultPath returns %LOCALAPPDATA%\Piv\config.ini (or the platform user
// config dir elsewhere).
func DefaultPath() string {
	if base := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); base != "" {
		return filepath.Join(base, "Piv", "config.ini")
	}
	if base, err := os.UserConfigDir(); err == nil && base != "" {
		return filepath.Join(base, "Piv", "config.ini")
	}
	return ""
}

// Parse reads `key = value` lines into a map from PIV_* env name to value.
// Blank values mean "use the default" and are omitted. Unknown friendly keys
// are reported so a typo does not silently do nothing.
func Parse(text string) (map[string]string, []string) {
	byKey := map[string]string{}
	for _, setting := range Settings {
		byKey[setting.Key] = setting.Env
	}
	values := map[string]string{}
	var problems []string
	scanner := bufio.NewScanner(strings.NewReader(text))
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "[") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			problems = append(problems, fmt.Sprintf("line %d: expected key = value", lineNo))
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.Trim(strings.TrimSpace(value), `"`)
		env := byKey[strings.ToLower(key)]
		if env == "" && strings.HasPrefix(strings.ToUpper(key), "PIV_") {
			env = strings.ToUpper(key)
		}
		if env == "" {
			problems = append(problems, fmt.Sprintf("line %d: unknown setting %q", lineNo, key))
			continue
		}
		if value != "" {
			values[env] = value
		}
	}
	return values, problems
}

// Apply loads the file at path (missing is fine) and exports its values as
// environment variables that are not already set. It returns any problems
// worth logging.
func Apply(path string) []string {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return []string{err.Error()}
	}
	values, problems := Parse(string(data))
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if _, set := os.LookupEnv(name); set {
			continue
		}
		_ = os.Setenv(name, values[name])
	}
	return problems
}

// Template renders a commented config file with every documented setting.
func Template() string {
	var b strings.Builder
	b.WriteString("# Piv settings\n")
	b.WriteString("#\n")
	b.WriteString("# Edit a value, save, then choose Quit Piv from the tray icon. Piv restarts\n")
	b.WriteString("# with the new settings the next time you use 'Analyze in Excel with Piv'.\n")
	b.WriteString("# Leave a value blank to use the default.\n")
	for _, setting := range Settings {
		b.WriteString("\n# " + setting.Help + "\n")
		b.WriteString(setting.Key + " = " + setting.Default + "\n")
	}
	return b.String()
}

// EnsureFile writes the template to path if no file exists yet.
func EnsureFile(path string) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("no config path")
	}
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(Template()), 0o644)
}
