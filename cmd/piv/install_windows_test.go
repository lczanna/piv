//go:build windows

package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestContextMenuKeysIncludeSystemAndExtensionLocations(t *testing.T) {
	keys := contextMenuKeys(".csv")
	if len(keys) != 2 {
		t.Fatalf("expected two registry locations, got %#v", keys)
	}
	if keys[0] != `HKCU\Software\Classes\SystemFileAssociations\.csv\shell\PivAnalyze` {
		t.Fatalf("unexpected primary key: %q", keys[0])
	}
	if keys[1] != `HKCU\Software\Classes\.csv\shell\PivAnalyze` {
		t.Fatalf("unexpected extension fallback key: %q", keys[1])
	}
}

func TestQuoteCmdPathWrapsAndStripsQuotes(t *testing.T) {
	got := quoteCmdPath(`C:\Users\user\Programs\Piv"bad"\piv.exe`)
	if got != `"C:\Users\user\Programs\Pivbad\piv.exe"` {
		t.Fatalf("unexpected quoted path: %q", got)
	}
}

func TestContextMenuCommandOpensSelectedFileThroughODCFlow(t *testing.T) {
	got := contextMenuCommand(`C:\Users\user\AppData\Local\Programs\Piv\piv.exe`, installOptions{
		ServiceHost: "127.0.0.1",
		ServicePort: 19840,
	})
	want := `"C:\Users\user\AppData\Local\Programs\Piv\piv.exe" open --host 127.0.0.1 --port 19840 "%1"`
	if got != want {
		t.Fatalf("unexpected context menu command:\nwant %s\n got %s", want, got)
	}
}

func TestWindowsSystemCommandDoesNotDependOnPATH(t *testing.T) {
	got := strings.ToLower(windowsSystemCommand("reg"))
	wantSuffix := strings.ToLower(filepath.Join("System32", "reg.exe"))
	if !strings.HasSuffix(got, wantSuffix) {
		t.Fatalf("expected reg to resolve under System32, got %q", got)
	}
}

func TestShellExtensionManifestMatchesNativeCommandCLSID(t *testing.T) {
	manifest, err := shellextAssetBytes("AppxManifest.xml")
	if err != nil {
		t.Fatalf("embedded AppxManifest.xml missing: %v", err)
	}
	text := string(manifest)

	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatalf("runtime.Caller failed")
	}
	source, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", "shellext", "pivshellext.c"))
	if err != nil {
		t.Fatalf("read shellext source: %v", err)
	}
	const clsid = "7A4D7E96-2A19-4B6A-9C4F-7D7E14E5C201"
	if !strings.Contains(text, `Clsid="`+clsid+`"`) || !strings.Contains(text, `Id="`+clsid+`"`) {
		t.Fatalf("manifest does not reference shell extension CLSID %s", clsid)
	}
	if !strings.Contains(string(source), clsid) {
		t.Fatalf("shellext source does not declare CLSID %s", clsid)
	}
	for _, ext := range []string{".csv", ".parquet", ".pq"} {
		if !strings.Contains(text, `<desktop5:ItemType Type="`+ext+`">`) {
			t.Fatalf("manifest missing context-menu item type %s", ext)
		}
	}
	if !strings.Contains(text, `Executable="piv.exe"`) || !strings.Contains(text, `Path="PivShellExt.dll"`) {
		t.Fatalf("manifest must reference piv.exe and PivShellExt.dll in the package root")
	}
	for _, asset := range []string{"piv-150.png", "piv-44.png"} {
		if _, err := shellextAssetBytes(asset); err != nil {
			t.Fatalf("embedded logo %s missing: %v", asset, err)
		}
	}
}
