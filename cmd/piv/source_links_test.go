package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSourceLinksRequireAMissingSourceAndAnExistingDataFile(t *testing.T) {
	dir := t.TempDir()
	links := sourceLinks(filepath.Join(dir, "links"))
	a, b := filepath.Join(dir, "sales.csv"), filepath.Join(dir, "new.csv")
	if err := links.save(a, b); err == nil {
		t.Fatal("accepted a missing replacement")
	}
	if err := os.WriteFile(b, []byte("A\n1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := links.save(a, b); err != nil {
		t.Fatal(err)
	}
	if got := links.resolve(a); got != b {
		t.Fatalf("resolved %q", got)
	}
	if err := os.WriteFile(a, []byte("A\n2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := links.save(a, b); err == nil {
		t.Fatal("overrode an existing source")
	}
}

func TestFileODCSeparatesSameBasename(t *testing.T) {
	dir := t.TempDir()
	a, err := generateFileODC(filepath.Join(dir, "a", "sales.csv"), "127.0.0.1", 19840)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(a)
	b, err := generateFileODC(filepath.Join(dir, "b", "sales.csv"), "127.0.0.1", 19840)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(b)
	if a == b {
		t.Fatal("concurrent opens could overwrite each other")
	}
}
