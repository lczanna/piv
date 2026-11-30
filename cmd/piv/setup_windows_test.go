//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsPivInstalledRequiresFile(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "piv.exe")
	if isPivInstalled(exe) {
		t.Fatalf("missing executable should not count as installed")
	}
	if err := os.Mkdir(exe, 0o755); err != nil {
		t.Fatal(err)
	}
	if isPivInstalled(exe) {
		t.Fatalf("directory at executable path should not count as installed")
	}
	if err := os.Remove(exe); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("placeholder"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !isPivInstalled(exe) {
		t.Fatalf("file at executable path should count as installed")
	}
}

func TestNormalizeWindowsPathForCompare(t *testing.T) {
	got := normalizeWindowsPathForCompare(`\\?\C:\Users\user\AppData\Local\Programs\Piv\..\Piv\piv.exe`)
	want := filepath.Clean(`c:\users\user\appdata\local\programs\piv\piv.exe`)
	if got != want {
		t.Fatalf("normalized path = %q, want %q", got, want)
	}
}
