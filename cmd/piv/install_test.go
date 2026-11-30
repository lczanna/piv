package main

import "testing"

func TestParseInstallOptionsRejectsArguments(t *testing.T) {
	if _, err := parseInstallOptions([]string{"data.csv"}); err == nil {
		t.Fatalf("expected install to reject positional arguments")
	}
}

func TestRunUninstallRejectsArguments(t *testing.T) {
	if err := runUninstall([]string{"extra"}); err == nil {
		t.Fatalf("expected uninstall to reject arguments")
	}
}

func TestParseSetupOptions(t *testing.T) {
	opts, err := parseSetupOptions([]string{"--no-start", "--quiet", "--port", "19999"})
	if err != nil {
		t.Fatalf("parseSetupOptions returned error: %v", err)
	}
	if !opts.NoStart || !opts.Quiet || opts.InstallOptions.ServicePort != 19999 {
		t.Fatalf("unexpected setup options: %#v", opts)
	}
}

func TestParseInstallOptionsRejectsNonLoopbackHost(t *testing.T) {
	if _, err := parseInstallOptions([]string{"--host", "0.0.0.0"}); err == nil {
		t.Fatalf("expected install to reject non-loopback host")
	}
}
