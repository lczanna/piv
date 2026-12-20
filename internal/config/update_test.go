package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdatingSettingsPreservesAdvancedOptions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.ini")
	if err := os.WriteFile(path, []byte("# Comments\r\nPIV_DATA_LIMIT_VISIBLE_ROWS=2500\r\nthreads = 3\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{"data_limit_rows": "500", "drill_preview": "1000", "detail_rows": "100", "workbook_aggregate": "1"} {
		if err := SetChoice(path, k, v); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	settings, problems := Parse(string(data))
	if len(problems) != 0 || settings["PIV_DATA_LIMIT_VISIBLE_ROWS"] != "500" || settings["PIV_DATA_LIMIT_MAX_VISIBLE_TUPLES"] != "1000" || settings["PIV_DUCKDB_THREADS"] != "3" || settings["PIV_DETAIL_ROWS"] != "100" || settings["PIV_WORKBOOK_AGGREGATE"] != "1" || !strings.HasPrefix(string(data), "# Comments\r\n") {
		t.Fatalf("bad config %q %v", data, problems)
	}
}
