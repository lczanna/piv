//go:build windows

package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"piv/internal/config"
)

type quickSetting struct {
	key, title string
	choices    []string
}

func (a *trayApp) openSettings() {
	path := config.DefaultPath()
	if err := config.EnsureFile(path); err != nil {
		a.recordIssue(err.Error())
		return
	}
	options := []quickSetting{
		{"excel_mode", "Excel mode", []string{"standard", "connected", "fast"}},
		{"data_limit_rows", "Row preview", []string{"500", "1000", "2000", "5000", "10000"}},
		{"data_limit_columns", "Column preview", []string{"0", "100", "250", "500", "1000"}},
		{"drill_preview", "Drill-down preview", []string{"500", "1000", "2000", "5000", "10000", "0"}},
		{"detail_rows", "Show Details", []string{"100", "500", "1000", "5000", "10000"}},
		{"workbook_aggregate", "Reuse summaries", []string{"0", "1"}},
	}
	data, err := os.ReadFile(path)
	if err != nil {
		a.recordIssue(err.Error())
		return
	}
	values, _ := config.Parse(string(data))
	var buttons []setupDialogButton
	var lines []string
	for i, opt := range options {
		value := ""
		for _, setting := range config.Settings {
			if setting.Key == opt.key {
				value = values[setting.Env]
				if value == "" {
					value = setting.Default
				}
				break
			}
		}
		lines = append(lines, opt.title+"   "+choiceCaption(opt.key, value))
		buttons = append(buttons, setupDialogButton{ID: 100 + i, Text: opt.title})
	}
	buttons = append(buttons, setupDialogButton{ID: 120, Text: "Advanced..."}, setupDialogButton{ID: 2, Text: "Close"})
	id, ok := setupTaskDialogCustom("Piv settings", "PivotTable defaults", strings.Join(lines, "\n")+"\n\nChoose a setting to change. Advanced opens config.ini.", buttons, 2)
	if !ok || id == 120 {
		a.openAdvancedSettings()
		return
	}
	if id < 100 || id >= 100+len(options) {
		return
	}
	opt := options[id-100]
	buttons = nil
	for i, n := range opt.choices {
		buttons = append(buttons, setupDialogButton{ID: 100 + i, Text: choiceCaption(opt.key, n)})
	}
	buttons = append(buttons, setupDialogButton{ID: 2, Text: "Cancel"})
	help := map[string]string{
		"excel_mode":         "Standard opens a connection file. Connected keeps the workbook connection open. Fast also skips automatic formatting and can reset custom formatting on refresh. Connected and Fast use Windows PowerShell to open a new workbook.",
		"data_limit_rows":    "The first value ranks the items. Others combines the remaining items. Grand totals include all matching records. Full data can slow Excel on large files.",
		"data_limit_columns": "Use a smaller preview for wide PivotTables with both rows and columns. Selecting Top N or Full data in Excel overrides this setting.",
		"drill_preview":      "For nested sums and counts, share this many items across the visible groups at each deeper level. Try 1,000 for a smaller preview. Totals include hidden items. Subtotals and Others add extra rows.",
		"detail_rows":        "Limit the source records returned by Show Details. Excel can request fewer rows.",
		"workbook_aggregate": "Experimental. Reuse small summaries of repeated layouts across Excel sessions for the same file version. This can use extra memory.",
	}
	id, ok = setupTaskDialogCustom("Piv settings", opt.title, help[opt.key], buttons, 2)
	if !ok || id < 100 || id >= 100+len(opt.choices) {
		return
	}
	if err := config.SetChoice(path, opt.key, opt.choices[id-100]); err != nil {
		a.recordIssue(err.Error())
		return
	}
	setupMessageBox("Piv settings", "Saved. Quit Piv from the tray menu, then open your file with Piv again to apply the new defaults.", setupMessageOK|setupMessageIconInformation)
}
func choiceCaption(key, value string) string {
	if key == "excel_mode" {
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "fast":
			return "Fast"
		case "connected":
			return "Connected"
		default:
			return "Standard"
		}
	}
	if key == "workbook_aggregate" {
		if value == "1" {
			return "On"
		}
		return "Off"
	}
	if key == "data_limit_columns" && value == "0" {
		return "Follow rows"
	}
	if key == "drill_preview" && value == "0" {
		return "Use per-field limit only"
	}
	if key == "data_limit_rows" && value == "0" {
		return "Full data"
	}
	if n, err := strconv.ParseInt(value, 10, 64); err == nil {
		return formatInt(n)
	}
	return value
}

// OPENFILENAMEW, with the extended fields used by the Explorer dialog.
type openFileName struct {
	size                           uint32
	owner, instance                uintptr
	filter, customFilter           *uint16
	maxCustomFilter, index         uint32
	file                           *uint16
	maxFile                        uint32
	fileTitle                      *uint16
	maxFileTitle                   uint32
	initialDir, title              *uint16
	flags                          uint32
	fileOffset, fileExtension      uint16
	defaultExt                     *uint16
	data, hook, template, reserved uintptr
	reserved2, flagsEx             uint32
}

func (a *trayApp) locateMissing(original string) {
	if original == "" {
		return
	}
	var file [maxWindowsPath]uint16
	filter := utf16.Encode([]rune("CSV and Parquet files\x00*.csv;*.parquet;*.pq\x00\x00"))
	dlg := openFileName{owner: a.hwnd, filter: &filter[0], index: 1, file: &file[0], maxFile: uint32(len(file)), title: mustUTF16Ptr("Locate the moved source file"), flags: 0x00080000 | 0x1000 | 0x800 | 0x8 | 0x4}
	dlg.size = uint32(unsafe.Sizeof(dlg))
	result, _, _ := syscall.NewLazyDLL("comdlg32.dll").NewProc("GetOpenFileNameW").Call(uintptr(unsafe.Pointer(&dlg)))
	if result == 0 {
		return
	}
	chosen := syscall.UTF16ToString(file[:])
	msg := fmt.Sprintf("Missing file\n%s\n\nUse this file instead\n%s\n\nThis affects every workbook using the missing path on this PC. Choose a file with the same columns. If the original returns it takes precedence.", original, chosen)
	if setupMessageBox("Reconnect source file", msg, setupMessageOKCancel|setupMessageIconInformation) != setupMessageIDOK {
		return
	}
	if err := a.links.save(original, chosen); err != nil {
		a.recordIssue(err.Error())
		return
	}
	a.mu.Lock()
	if a.missing == original {
		a.missing = ""
		a.issueText = ""
	}
	a.mu.Unlock()
	a.showBalloon("Source reconnected", "Refresh the PivotTable in Excel to load the selected file.", niifInfo)
}
