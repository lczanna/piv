//go:build windows

package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestConnectedWorkbookLaunch(t *testing.T) {
	t.Setenv("PIV_EXCEL_MODE", "standard")
	if handled, err := launchConnectedWorkbook(openOptions{}); handled || err != nil {
		t.Fatalf("standard must use the existing launch path: %t %v", handled, err)
	}
	source := `C:\Users\Test\OneDrive\店's $budget;$(notes) & more.csv`
	opts := openOptions{Host: "localhost", Port: 19840, FilePath: source}
	for _, mode := range []string{"connected", "fast"} {
		cmd, err := workbookCommand(opts, mode)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.Join(cmd.Args, " "), source) || cmd.Args[len(cmd.Args)-1] != excelWorkbookScript {
			t.Fatal("file names must never become PowerShell source")
		}
		for _, setting := range []string{"PIV_OPEN_SOURCE=" + source, "PIV_OPEN_MODE=" + mode, "PIV_OPEN_URL=http://127.0.0.1:19840/xmla"} {
			found := false
			for _, entry := range cmd.Env {
				if entry == setting {
					found = true
				}
			}
			if !found {
				t.Fatalf("missing %q", setting)
			}
		}
	}
	opts.Host = "example.com"
	if _, err := workbookCommand(opts, "fast"); err == nil {
		t.Fatal("accepted non-loopback host")
	}
}

func TestExcelLaunchArgsForcesNewInstance(t *testing.T) {
	got := excelLaunchArgs(`C:\Users\user\AppData\Local\Temp\piv\odc\sales.odc`)
	want := []string{"/x", `C:\Users\user\AppData\Local\Temp\piv\odc\sales.odc`}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("excelLaunchArgs() = %#v, want %#v", got, want)
	}
}

func TestExecutableFromCommand(t *testing.T) {
	tests := []struct {
		name    string
		command string
		want    string
	}{
		{
			name:    "quoted command",
			command: `"C:\Program Files\Microsoft Office\root\Office16\EXCEL.EXE" "%1"`,
			want:    `C:\Program Files\Microsoft Office\root\Office16\EXCEL.EXE`,
		},
		{
			name:    "unquoted command with spaces",
			command: `C:\Program Files\Microsoft Office\root\Office16\EXCEL.EXE "%1"`,
			want:    `C:\Program Files\Microsoft Office\root\Office16\EXCEL.EXE`,
		},
		{
			name:    "simple command",
			command: `EXCEL.EXE "%1"`,
			want:    `EXCEL.EXE`,
		},
		{
			name:    "empty command",
			command: `   `,
			want:    ``,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := executableFromCommand(tt.command); got != tt.want {
				t.Fatalf("executableFromCommand(%q) = %q, want %q", tt.command, got, tt.want)
			}
		})
	}
}
