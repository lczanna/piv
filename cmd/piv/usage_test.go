package main

import (
	"strings"
	"testing"
)

func TestUsageTextLeadsWithEndUserFlow(t *testing.T) {
	text := usageText()
	for _, want := range []string{"Analyze in Excel with Piv", "open <file>", "Developer commands:", "Settings file:", "piv <command> -h"} {
		if !strings.Contains(text, want) {
			t.Fatalf("usage text missing %q:\n%s", want, text)
		}
	}
	if strings.Index(text, "open <file>") > strings.Index(text, "serve <file>") {
		t.Fatalf("end-user commands should come before developer commands")
	}
}
