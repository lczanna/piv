package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExcelMode(t *testing.T) {
	for raw, want := range map[string]string{"": "standard", "other": "standard", "Connected": "connected", " fast ": "fast"} {
		t.Setenv("PIV_EXCEL_MODE", raw)
		if got := ExcelMode(); got != want {
			t.Errorf("ExcelMode(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestParseMapsFriendlyKeysAndRawFlags(t *testing.T) {
	values, problems := Parse(`
# comment
data_limit_rows = 2000
cache_max_gb = "25"
memory_limit =
PIV_XMLA_LOG_TRANSPORT_HEADERS = 1
datalimit_rows = 5
not a setting
`)
	if values["PIV_DATA_LIMIT_VISIBLE_ROWS"] != "2000" || values["PIV_CACHE_MAX_GB"] != "25" {
		t.Fatalf("friendly keys not mapped: %#v", values)
	}
	if _, ok := values["PIV_DUCKDB_MEMORY_LIMIT"]; ok {
		t.Fatalf("blank values must fall back to defaults: %#v", values)
	}
	if values["PIV_XMLA_LOG_TRANSPORT_HEADERS"] != "1" {
		t.Fatalf("raw PIV_ lines should pass through: %#v", values)
	}
	if len(problems) != 2 {
		t.Fatalf("expected the typo and the malformed line reported, got %v", problems)
	}
}

func TestApplyNeverOverridesExplicitEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.ini")
	if err := os.WriteFile(path, []byte("data_limit_rows = 2000\ncache_max_gb = 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PIV_DATA_LIMIT_VISIBLE_ROWS", "500")
	t.Setenv("PIV_CACHE_MAX_GB", "")
	os.Unsetenv("PIV_CACHE_MAX_GB")
	Apply(path)
	if got := os.Getenv("PIV_DATA_LIMIT_VISIBLE_ROWS"); got != "500" {
		t.Fatalf("explicit env must win, got %q", got)
	}
	if got := os.Getenv("PIV_CACHE_MAX_GB"); got != "3" {
		t.Fatalf("file value should apply when env is unset, got %q", got)
	}
}

func TestTemplateRoundTripsToDefaults(t *testing.T) {
	values, problems := Parse(Template())
	if len(problems) != 0 {
		t.Fatalf("template must parse cleanly: %v", problems)
	}
	for _, setting := range Settings {
		if setting.Default == "" {
			continue
		}
		if values[setting.Env] != setting.Default {
			t.Fatalf("%s: template value %q, want default %q", setting.Key, values[setting.Env], setting.Default)
		}
	}
	if !strings.Contains(Template(), "Quit Piv") {
		t.Fatalf("template should explain how to apply changes")
	}
}
