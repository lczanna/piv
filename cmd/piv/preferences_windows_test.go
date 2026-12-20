//go:build windows

package main

import (
	"testing"
	"unsafe"
)

func TestWindowsDialogsMatchPackedABI(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("release target is Windows amd64")
	}
	if unsafe.Sizeof(taskDialogConfig{}) != 160 || unsafe.Sizeof(taskDialogButton{}) != 12 || unsafe.Offsetof(taskDialogButton{}.Text) != 4 || unsafe.Sizeof(openFileName{}) != 152 {
		t.Fatal("incorrect common dialog layout")
	}
	if choiceCaption("drill_preview", "0") != "Use per-field limit only" || choiceCaption("drill_preview", "5000") != "5,000" {
		t.Fatal("unexpected drill preview captions")
	}
	if choiceCaption("data_limit_columns", "0") != "Follow rows" || choiceCaption("detail_rows", "1000") != "1,000" {
		t.Fatal("unexpected setting captions")
	}
	if choiceCaption("excel_mode", "fast") != "Fast" || choiceCaption("excel_mode", "connected") != "Connected" || choiceCaption("excel_mode", "other") != "Standard" {
		t.Fatal("unexpected Excel mode captions")
	}
}
