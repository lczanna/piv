package main

import (
	"testing"
)

func TestParseServeOptionsAcceptsFlagsAfterFilePath(t *testing.T) {
	opts, err := parseServeOptions([]string{
		"testdata/sample_sales.csv",
		"--model", "testdata/sample_sales.cubes.yaml",
		"--host", "127.0.0.1",
		"--port", "18080",
		"--no-open",
	})
	if err != nil {
		t.Fatalf("parseServeOptions error: %v", err)
	}
	if opts.FilePath != "testdata/sample_sales.csv" {
		t.Fatalf("unexpected file path: %q", opts.FilePath)
	}
	if opts.Model != "testdata/sample_sales.cubes.yaml" {
		t.Fatalf("unexpected model path: %q", opts.Model)
	}
	if opts.Host != "127.0.0.1" {
		t.Fatalf("unexpected host: %q", opts.Host)
	}
	if opts.Port != 18080 {
		t.Fatalf("unexpected port: %d", opts.Port)
	}
	if !opts.NoOpen {
		t.Fatal("expected --no-open true")
	}
}

func TestParseServeOptionsDefaultsHostToLoopback(t *testing.T) {
	opts, err := parseServeOptions([]string{"testdata/sample_sales.csv"})
	if err != nil {
		t.Fatalf("parseServeOptions error: %v", err)
	}
	if opts.Host != "127.0.0.1" {
		t.Fatalf("expected loopback host, got %q", opts.Host)
	}
}

func TestParseServeOptionsRejectsNonLoopbackHost(t *testing.T) {
	if _, err := parseServeOptions([]string{
		"testdata/sample_sales.csv",
		"--host",
		"0.0.0.0",
	}); err == nil {
		t.Fatalf("expected non-loopback host to be rejected")
	}
}

func TestResolveServeModelPathPrefersFlag(t *testing.T) {
	t.Setenv("CUBE_CONFIG", "from_env.yaml")
	got := resolveServeModelPath("from_flag.yaml")
	if got != "from_flag.yaml" {
		t.Fatalf("expected flag model path, got %q", got)
	}
}

func TestResolveServeModelPathFallsBackToEnv(t *testing.T) {
	t.Setenv("CUBE_CONFIG", "from_env.yaml")
	got := resolveServeModelPath("")
	if got != "from_env.yaml" {
		t.Fatalf("expected env model path, got %q", got)
	}
}

func TestResolveServeModelPathTrimsWhitespace(t *testing.T) {
	t.Setenv("CUBE_CONFIG", "  from_env.yaml  ")
	got := resolveServeModelPath("   ")
	if got != "from_env.yaml" {
		t.Fatalf("expected trimmed env model path, got %q", got)
	}
}
