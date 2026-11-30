//go:build windows

package main

import "testing"

func TestIsTrayMenuEventHandlesLegacyAndNotifyV4Events(t *testing.T) {
	for _, event := range []uint32{wmLButtonUp, wmRButtonUp, wmContext, ninSelect, ninKeySelect} {
		if !isTrayMenuEvent(event) {
			t.Fatalf("expected event %#x to open the tray menu", event)
		}
		if !isTrayMenuEvent(event | uint32(trayIconID)<<16) {
			t.Fatalf("expected notify v4 packed event %#x to open the tray menu", event)
		}
	}
	if isTrayMenuEvent(wmTimer) {
		t.Fatalf("timer event should not open the tray menu")
	}
}
