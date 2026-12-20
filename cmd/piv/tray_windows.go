//go:build windows

package main

import (
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"piv/internal/config"
	"piv/internal/filecube"
	"piv/internal/server"
)

const (
	trayWindowClass = "PivTrayWindow"
	trayIconID      = 1
	trayTimerID     = 1
	trayMessage     = wmUser + 1
	trayQuitCommand = 1001
	trayOpenLogs    = 1002
	trayCopyStatus  = 1003
	trayUninstall   = 1004
	traySettings    = 1005
	trayLocate      = 1006
)

const (
	wmNull       = 0x0000
	wmDestroy    = 0x0002
	wmClose      = 0x0010
	wmCommand    = 0x0111
	wmTimer      = 0x0113
	wmContext    = 0x007B
	wmLButtonUp  = 0x0202
	wmRButtonUp  = 0x0205
	wmUser       = 0x0400
	ninSelect    = wmUser
	ninKeySelect = wmUser + 1
)

const (
	nimAdd        = 0x00000000
	nimModify     = 0x00000001
	nimDelete     = 0x00000002
	nimSetVersion = 0x00000004
	nifMessage    = 0x00000001
	nifIcon       = 0x00000002
	nifTip        = 0x00000004
	nifInfo       = 0x00000010
	notifyV4      = 4
)

const (
	mfString    = 0x00000000
	mfGrayed    = 0x00000001
	mfSeparator = 0x00000800
	tpmRight    = 0x00000002
	tpmRetCmd   = 0x00000100
	niifInfo    = 0x00000001
	niifWarning = 0x00000002
	niifError   = 0x00000003
)

var (
	user32  = syscall.NewLazyDLL("user32.dll")
	shell32 = syscall.NewLazyDLL("shell32.dll")
	kernel  = syscall.NewLazyDLL("kernel32.dll")

	procAppendMenuW       = user32.NewProc("AppendMenuW")
	procCreateIcon        = user32.NewProc("CreateIcon")
	procCreateIconFromRes = user32.NewProc("CreateIconFromResourceEx")
	procCreatePopupMenu   = user32.NewProc("CreatePopupMenu")
	procCreateWindowExW   = user32.NewProc("CreateWindowExW")
	procDefWindowProcW    = user32.NewProc("DefWindowProcW")
	procDestroyIcon       = user32.NewProc("DestroyIcon")
	procDestroyMenu       = user32.NewProc("DestroyMenu")
	procDestroyWindow     = user32.NewProc("DestroyWindow")
	procDispatchMessageW  = user32.NewProc("DispatchMessageW")
	procGetCursorPos      = user32.NewProc("GetCursorPos")
	procGetSystemMetrics  = user32.NewProc("GetSystemMetrics")
	procGetMessageW       = user32.NewProc("GetMessageW")
	procLoadIconW         = user32.NewProc("LoadIconW")
	procPostMessageW      = user32.NewProc("PostMessageW")
	procPostQuitMessage   = user32.NewProc("PostQuitMessage")
	procRegisterClassW    = user32.NewProc("RegisterClassW")
	procSetForeground     = user32.NewProc("SetForegroundWindow")
	procSetTimer          = user32.NewProc("SetTimer")
	procTrackPopupMenu    = user32.NewProc("TrackPopupMenu")
	procTranslateMessage  = user32.NewProc("TranslateMessage")
	procShellNotifyIconW  = shell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandleW  = kernel.NewProc("GetModuleHandleW")
	trayWndProcCallback   = syscall.NewCallback(trayWndProc)
	currentTrayApp        *trayApp
	currentTrayAppProtect sync.Mutex
)

type trayApp struct {
	host       string
	port       int
	hwnd       uintptr
	greenIcon  uintptr
	yellowIcon uintptr
	dispatcher *filecube.Dispatcher
	errCh      chan error
	logPath    string

	mu           sync.Mutex
	issueText    string
	progressText string
	missing      string
	links        sourceLinks
	converting   string
	closeOnce    sync.Once
}

type point struct {
	X int32
	Y int32
}

type msg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

type wndClass struct {
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
}

type notifyIconData struct {
	Size             uint32
	HWnd             uintptr
	ID               uint32
	Flags            uint32
	CallbackMessage  uint32
	Icon             uintptr
	Tip              [128]uint16
	State            uint32
	StateMask        uint32
	Info             [256]uint16
	VersionOrTimeout uint32
	InfoTitle        [64]uint16
	InfoFlags        uint32
	GUID             [16]byte
	BalloonIcon      uintptr
}

func runTrayImpl(opts serviceOptions) error {
	logPath, closeLog, err := setupTrayLogging()
	if err != nil {
		return err
	}
	defer closeLog()
	for _, problem := range configProblems {
		log.Printf("config.ini: %s", problem)
	}
	app := &trayApp{
		host:    endpointHost(opts.Host),
		port:    opts.Port,
		errCh:   make(chan error, 1),
		logPath: logPath,
		links:   sourceLinks(filepath.Join(pivUserDataDir(), "links")),
	}
	dispatcher := filecube.NewDispatcher(filecube.Options{
		Catalog:        "piv",
		IdleTTL:        opts.IdleTTL,
		ResolveMissing: app.links.resolve,
		Events: filecube.Events{
			SourceMissing: func(event filecube.Event) {
				app.mu.Lock()
				same := app.missing == event.Path
				app.missing = event.Path
				app.mu.Unlock()
				if !same {
					app.recordIssue("Choose Locate missing file in the Piv tray menu to reconnect " + filepath.Base(event.Path))
				}
			},
			FileLoadStarted: func(event filecube.Event) { app.setProgress("Opening " + filepath.Base(event.Path) + "...") },
			FileLoadFailed: func(event filecube.Event) {
				app.setProgress("")
				app.recordIssue(formatEventError("Couldn't load file", event))
			},
			FileLoadFinished: func(event filecube.Event) {
				app.mu.Lock()
				if app.missing == event.Path {
					app.missing = ""
				}
				announce := app.converting == event.Path
				if announce {
					app.converting = ""
				}
				app.progressText = ""
				app.issueText = ""
				app.mu.Unlock()
				if announce {
					app.showBalloon("Ready for analysis", trayFileLabel(filecube.LoadedFile{Path: event.Path, RowCount: event.RowCount}), niifInfo)
				}
			},
			CSVOptimizationStarted: func(event filecube.Event) {
				app.mu.Lock()
				app.converting = event.Path
				app.mu.Unlock()
				app.setProgress("Preparing " + filepath.Base(event.Path) + "...")
				app.showBalloon("Piv", conversionStartMessage(event), niifInfo)
			},
			CSVOptimizationProgress: func(event filecube.Event) {
				app.setProgress(conversionProgressText(event))
			},
			CSVOptimizationFinished: func(event filecube.Event) {
				// A staged CSV can already be serving Excel when its cache finishes.
				app.mu.Lock()
				if app.converting == event.Path {
					app.progressText = "Building field list for " + filepath.Base(event.Path) + "..."
				}
				app.mu.Unlock()
			},
			CSVOptimizationFailed: func(event filecube.Event) {
				app.setProgress("")
				app.recordIssue(formatEventError("Couldn't optimize CSV", event))
			},
		},
	})
	bindAddr := net.JoinHostPort(opts.Host, fmt.Sprintf("%d", opts.Port))
	app.dispatcher = dispatcher
	go func() {
		err := server.New(bindAddr, dispatcher).Start()
		if err != nil {
			app.errCh <- err
		}
	}()
	return app.run()
}

func (a *trayApp) run() error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	currentTrayAppProtect.Lock()
	currentTrayApp = a
	currentTrayAppProtect.Unlock()
	defer func() {
		currentTrayAppProtect.Lock()
		if currentTrayApp == a {
			currentTrayApp = nil
		}
		currentTrayAppProtect.Unlock()
	}()

	instance, _, err := procGetModuleHandleW.Call(0)
	if instance == 0 {
		return fmt.Errorf("GetModuleHandleW failed: %w", err)
	}

	className := mustUTF16Ptr(trayWindowClass)
	wc := wndClass{
		WndProc:   trayWndProcCallback,
		Instance:  instance,
		ClassName: className,
	}
	atom, _, err := procRegisterClassW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 && !isWinErr(err, 1410) {
		return fmt.Errorf("RegisterClassW failed: %w", err)
	}

	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(mustUTF16Ptr("Piv"))),
		0,
		0, 0, 0, 0,
		0,
		0,
		instance,
		0,
	)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowExW failed: %w", err)
	}
	a.hwnd = hwnd
	traySize := trayIconSize()
	a.greenIcon = loadEmbeddedTrayIcon(traySize, traySize)
	if a.greenIcon == 0 {
		a.greenIcon = createSolidIcon(22, 130, 76)
	}
	a.yellowIcon = createSolidIcon(214, 158, 46)
	defer a.close()

	if err := a.addTrayIcon(); err != nil {
		return err
	}
	procSetTimer.Call(a.hwnd, trayTimerID, 1000, 0)
	a.showBalloon("Piv is running", "Right-click the Piv tray icon to see status, uninstall, or quit. Right-click CSV and Parquet files to analyze them in Excel.", niifInfo)

	var message msg
	for {
		ret, _, err := procGetMessageW.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0)
		if int32(ret) == -1 {
			return fmt.Errorf("GetMessageW failed: %w", err)
		}
		if ret == 0 {
			return nil
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&message)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&message)))
	}
}

func trayWndProc(hwnd uintptr, message uint32, wParam uintptr, lParam uintptr) uintptr {
	app := trayAppForWindow(hwnd)
	switch message {
	case trayMessage:
		if app != nil && isTrayMenuEvent(uint32(lParam)) {
			app.showMenu()
			return 0
		}
	case wmTimer:
		if app != nil && wParam == trayTimerID {
			app.refreshStatus()
			return 0
		}
	case wmCommand:
		switch lowWord(wParam) {
		case trayQuitCommand:
			procPostMessageW.Call(hwnd, wmClose, 0, 0)
			return 0
		case trayOpenLogs:
			if app != nil {
				app.openLogFolder()
			}
			return 0
		case trayCopyStatus:
			if app != nil {
				app.copyStatus()
			}
			return 0
		case traySettings:
			if app != nil {
				app.openSettings()
			}
			return 0
		case trayUninstall:
			if app != nil {
				app.uninstallFromTray()
			}
			return 0
		}
	case wmClose:
		procDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		if app != nil {
			app.close()
		}
		procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return ret
}

func isTrayMenuEvent(lParam uint32) bool {
	event := uint32(lowWord(uintptr(lParam)))
	switch event {
	case wmLButtonUp, wmRButtonUp, wmContext, ninSelect, ninKeySelect:
		return true
	default:
		return false
	}
}

func trayAppForWindow(hwnd uintptr) *trayApp {
	currentTrayAppProtect.Lock()
	defer currentTrayAppProtect.Unlock()
	if currentTrayApp != nil && currentTrayApp.hwnd == hwnd {
		return currentTrayApp
	}
	return nil
}

func (a *trayApp) addTrayIcon() error {
	data := a.notifyData(nifMessage | nifIcon | nifTip)
	if ret, _, err := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&data))); ret == 0 {
		return fmt.Errorf("Shell_NotifyIconW add failed: %w", err)
	}
	data.VersionOrTimeout = notifyV4
	procShellNotifyIconW.Call(nimSetVersion, uintptr(unsafe.Pointer(&data)))
	return nil
}

func (a *trayApp) refreshStatus() {
	select {
	case err := <-a.errCh:
		a.recordIssue("Service failed: " + err.Error())
	default:
	}
	data := a.notifyData(nifIcon | nifTip)
	procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&data)))
}

func (a *trayApp) notifyData(flags uint32) notifyIconData {
	a.mu.Lock()
	issue := a.issueText
	a.mu.Unlock()
	icon := a.greenIcon
	if strings.TrimSpace(issue) != "" {
		icon = a.yellowIcon
	}
	data := notifyIconData{
		Size:            uint32(unsafe.Sizeof(notifyIconData{})),
		HWnd:            a.hwnd,
		ID:              trayIconID,
		Flags:           flags,
		CallbackMessage: trayMessage,
		Icon:            icon,
	}
	fillUTF16(data.Tip[:], a.tooltip(issue))
	return data
}

// setProgress shows (or with "" clears) conversion progress in the tray
// tooltip; the once-a-second tray timer pushes it to the shell.
func (a *trayApp) setProgress(text string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.progressText = text
	a.mu.Unlock()
}

func (a *trayApp) tooltip(issue string) string {
	if strings.TrimSpace(issue) != "" {
		return "Piv has an issue"
	}
	a.mu.Lock()
	progress := a.progressText
	a.mu.Unlock()
	if progress != "" {
		return truncateMenuText(progress, 120)
	}
	count := len(a.dispatcher.LoadedFiles())
	if count == 0 {
		return fmt.Sprintf("Piv running on %s:%d", a.host, a.port)
	}
	if count == 1 {
		return fmt.Sprintf("Piv running - 1 file loaded")
	}
	return fmt.Sprintf("Piv running - %d files loaded", count)
}

func (a *trayApp) showMenu() {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)

	a.mu.Lock()
	issue, progress, missing := a.issueText, a.progressText, a.missing
	a.mu.Unlock()
	if progress != "" {
		appendMenuText(menu, mfString|mfGrayed, 0, truncateMenuText(progress, 110))
	} else if strings.TrimSpace(issue) == "" {
		appendMenuText(menu, mfString|mfGrayed, 0, fmt.Sprintf("Piv running on %s:%d", a.host, a.port))
	} else {
		appendMenuText(menu, mfString|mfGrayed, 0, "Piv has an issue")
		appendMenuText(menu, mfString|mfGrayed, 0, truncateMenuText(issue, 90))
	}
	appendMenuSeparator(menu)

	if missing != "" {
		appendMenuText(menu, mfString, trayLocate, "Locate missing file...")
	}
	files := a.dispatcher.LoadedFiles()
	if len(files) == 0 {
		appendMenuText(menu, mfString|mfGrayed, 0, "No files loaded")
	} else {
		appendMenuText(menu, mfString|mfGrayed, 0, fmt.Sprintf("Loaded files (%d)", len(files)))
		for i, file := range files {
			if i >= 8 {
				appendMenuText(menu, mfString|mfGrayed, 0, fmt.Sprintf("...and %d more", len(files)-i))
				break
			}
			appendMenuText(menu, mfString|mfGrayed, 0, trayFileLabel(file))
		}
	}
	appendMenuSeparator(menu)
	appendMenuText(menu, mfString, traySettings, "Settings...")
	appendMenuText(menu, mfString, trayOpenLogs, "Open Logs")
	appendMenuText(menu, mfString, trayCopyStatus, "Copy Status")
	appendMenuSeparator(menu)
	appendMenuText(menu, mfString, trayUninstall, "Uninstall Piv...")
	appendMenuText(menu, mfString, trayQuitCommand, "Quit Piv")

	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForeground.Call(a.hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(menu, tpmRight|tpmRetCmd, uintptr(pt.X), uintptr(pt.Y), 0, a.hwnd, 0)
	if cmd == trayQuitCommand {
		procPostMessageW.Call(a.hwnd, wmClose, 0, 0)
	} else if cmd == trayOpenLogs {
		a.openLogFolder()
	} else if cmd == trayCopyStatus {
		a.copyStatus()
	} else if cmd == trayLocate {
		a.locateMissing(missing)
	} else if cmd == traySettings {
		a.openSettings()
	} else if cmd == trayUninstall {
		a.uninstallFromTray()
	}
	procPostMessageW.Call(a.hwnd, wmNull, 0, 0)
}

func (a *trayApp) uninstallFromTray() {
	if a == nil {
		return
	}
	confirmed := setupMessageBox(
		"Uninstall Piv",
		"Uninstall Piv for this Windows user?\n\nThis will:\n- Remove the Windows startup task.\n- Remove the CSV and Parquet right-click menu entries.\n- Remove the installed Piv app and tray icon.\n- Quit the running tray service.\n\nPiv's cached copies of CSV files are removed. Your source CSV/Parquet files, Excel workbooks, and logs are not deleted.",
		setupMessageOKCancel|setupMessageIconInformation,
	)
	if confirmed != setupMessageIDOK {
		return
	}
	if err := runUninstallImpl(); err != nil {
		setupMessageBox("Piv Uninstall Failed", err.Error(), setupMessageOK|setupMessageIconError)
		return
	}
	setupMessageBox(
		"Piv Uninstalled",
		"Piv was uninstalled for this Windows user.\n\nThe tray service will now exit. The Explorer right-click option should disappear after Explorer refreshes.",
		setupMessageOK|setupMessageIconInformation,
	)
	procPostMessageW.Call(a.hwnd, wmClose, 0, 0)
}

func (a *trayApp) recordIssue(message string) {
	message = strings.TrimSpace(message)
	if message == "" {
		return
	}
	log.Print(message)
	a.mu.Lock()
	a.issueText = message
	a.mu.Unlock()
	a.showBalloon("Piv needs attention", message, niifWarning)
}

func (a *trayApp) clearIssue() {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.issueText = ""
	a.mu.Unlock()
}

func (a *trayApp) showBalloon(title string, message string, flags uint32) {
	if a == nil || a.hwnd == 0 || strings.TrimSpace(message) == "" {
		return
	}
	data := a.notifyData(nifInfo | nifTip | nifIcon)
	fillUTF16(data.InfoTitle[:], title)
	fillUTF16(data.Info[:], truncateMenuText(message, 220))
	data.InfoFlags = flags
	procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&data)))
}

// openAdvancedSettings creates config.ini with commented defaults if needed and
// opens it in Notepad.
func (a *trayApp) openAdvancedSettings() {
	if a == nil {
		return
	}
	path := config.DefaultPath()
	if err := config.EnsureFile(path); err != nil {
		a.recordIssue("Couldn't create settings file: " + err.Error())
		return
	}
	_ = exec.Command("notepad.exe", path).Start()
}

func (a *trayApp) openLogFolder() {
	if a == nil || strings.TrimSpace(a.logPath) == "" {
		return
	}
	_ = exec.Command("explorer.exe", filepath.Dir(a.logPath)).Start()
}

func (a *trayApp) copyStatus() {
	if a == nil {
		return
	}
	cmd := exec.Command("clip.exe")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return
	}
	_, _ = io.WriteString(stdin, a.statusText())
	_ = stdin.Close()
	_ = cmd.Wait()
}

func (a *trayApp) statusText() string {
	a.mu.Lock()
	issue := a.issueText
	a.mu.Unlock()
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Piv tray\nEndpoint: http://%s:%d/xmla\n", a.host, a.port))
	if a.logPath != "" {
		b.WriteString("Log: " + a.logPath + "\n")
	}
	if strings.TrimSpace(issue) != "" {
		b.WriteString("Issue: " + issue + "\n")
	}
	files := a.dispatcher.LoadedFiles()
	b.WriteString(fmt.Sprintf("Loaded files: %d\n", len(files)))
	for _, file := range files {
		b.WriteString(fmt.Sprintf("- %s", file.Path))
		if file.RowCount >= 0 {
			b.WriteString(fmt.Sprintf(" (%s rows)", formatInt(file.RowCount)))
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func (a *trayApp) close() {
	a.closeOnce.Do(func() {
		if a.hwnd != 0 {
			data := notifyIconData{
				Size: uint32(unsafe.Sizeof(notifyIconData{})),
				HWnd: a.hwnd,
				ID:   trayIconID,
			}
			procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&data)))
		}
		if a.greenIcon != 0 {
			procDestroyIcon.Call(a.greenIcon)
		}
		if a.yellowIcon != 0 {
			procDestroyIcon.Call(a.yellowIcon)
		}
	})
}

func trayFileLabel(file filecube.LoadedFile) string {
	label := filepath.Base(file.Path)
	if file.RowCount >= 0 {
		label += " - " + formatInt(file.RowCount) + " rows"
	}
	return truncateMenuText(label, 120)
}

func appendMenuText(menu uintptr, flags uint32, id uintptr, text string) {
	procAppendMenuW.Call(menu, uintptr(flags), id, uintptr(unsafe.Pointer(mustUTF16Ptr(text))))
}

func appendMenuSeparator(menu uintptr) {
	procAppendMenuW.Call(menu, mfSeparator, 0, 0)
}

func createSolidIcon(red byte, green byte, blue byte) uintptr {
	const width = 16
	const height = 16
	andMask := make([]byte, width*height/8)
	xorMask := make([]byte, width*height*4)
	for i := 0; i < width*height; i++ {
		offset := i * 4
		xorMask[offset] = blue
		xorMask[offset+1] = green
		xorMask[offset+2] = red
		xorMask[offset+3] = 255
	}
	icon, _, _ := procCreateIcon.Call(
		0,
		width,
		height,
		1,
		32,
		uintptr(unsafe.Pointer(&andMask[0])),
		uintptr(unsafe.Pointer(&xorMask[0])),
	)
	if icon != 0 {
		return icon
	}
	fallback, _, _ := procLoadIconW.Call(0, 32512)
	return fallback
}

// trayIconSize is the notification-area icon size for the current DPI
// (16px at 100%, 20 at 125%, 24 at 150%, 32 at 200%). The manifest declares
// per-monitor DPI awareness, so this is the real pixel size and the ICO's
// matching hand-tuned frame is used instead of an upscaled 16px one.
func trayIconSize() int {
	const smCXSmIcon = 49
	size, _, _ := procGetSystemMetrics.Call(smCXSmIcon)
	if size < 16 || size > 256 {
		return 16
	}
	return int(size)
}

func loadEmbeddedTrayIcon(width int, height int) uintptr {
	image := chooseICOImage(pivIconICO, width)
	if len(image) == 0 {
		return 0
	}
	icon, _, _ := procCreateIconFromRes.Call(
		uintptr(unsafe.Pointer(&image[0])),
		uintptr(len(image)),
		1,
		0x00030000,
		uintptr(width),
		uintptr(height),
		0,
	)
	return icon
}

func chooseICOImage(data []byte, target int) []byte {
	if len(data) < 6 || data[2] != 1 || data[3] != 0 {
		return nil
	}
	count := int(binaryLE16(data[4:6]))
	if count <= 0 || len(data) < 6+count*16 {
		return nil
	}
	bestOffset := 0
	bestSize := 0
	bestScore := int(^uint(0) >> 1)
	for i := 0; i < count; i++ {
		entry := data[6+i*16 : 6+(i+1)*16]
		size := int(entry[0])
		if size == 0 {
			size = 256
		}
		bytesLen := int(binaryLE32(entry[8:12]))
		offset := int(binaryLE32(entry[12:16]))
		if bytesLen <= 0 || offset <= 0 || offset+bytesLen > len(data) {
			continue
		}
		score := absInt(size - target)
		if size < target {
			score += target
		}
		if score < bestScore {
			bestScore = score
			bestOffset = offset
			bestSize = bytesLen
		}
	}
	if bestOffset == 0 || bestSize == 0 {
		return nil
	}
	return data[bestOffset : bestOffset+bestSize]
}

func binaryLE16(data []byte) uint16 {
	if len(data) < 2 {
		return 0
	}
	return uint16(data[0]) | uint16(data[1])<<8
}

func binaryLE32(data []byte) uint32 {
	if len(data) < 4 {
		return 0
	}
	return uint32(data[0]) | uint32(data[1])<<8 | uint32(data[2])<<16 | uint32(data[3])<<24
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

func fillUTF16(dst []uint16, text string) {
	if len(dst) == 0 {
		return
	}
	for i := range dst {
		dst[i] = 0
	}
	encoded := syscall.StringToUTF16(text)
	if len(encoded) > len(dst) {
		encoded = encoded[:len(dst)]
		encoded[len(encoded)-1] = 0
	}
	copy(dst, encoded)
}

func mustUTF16Ptr(text string) *uint16 {
	ptr, err := syscall.UTF16PtrFromString(text)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	return ptr
}

func truncateMenuText(text string, limit int) string {
	text = strings.TrimSpace(text)
	if limit <= 0 || len(text) <= limit {
		return text
	}
	if limit <= 3 {
		return text[:limit]
	}
	return text[:limit-3] + "..."
}

func formatInt(value int64) string {
	text := fmt.Sprintf("%d", value)
	if len(text) <= 3 {
		return text
	}
	var b strings.Builder
	prefix := len(text) % 3
	if prefix == 0 {
		prefix = 3
	}
	b.WriteString(text[:prefix])
	for i := prefix; i < len(text); i += 3 {
		b.WriteByte(',')
		b.WriteString(text[i : i+3])
	}
	return b.String()
}

func lowWord(value uintptr) uintptr {
	return value & 0xffff
}

func isWinErr(err error, errno syscall.Errno) bool {
	if err == nil {
		return false
	}
	got, ok := err.(syscall.Errno)
	return ok && got == errno
}

func setupTrayLogging() (string, func(), error) {
	logDir := filepath.Join(pivUserDataDir(), "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return "", func() {}, err
	}
	path := filepath.Join(logDir, "piv.log")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return "", func() {}, err
	}
	log.SetOutput(file)
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	log.Printf("Piv tray starting")
	return path, func() {
		log.Printf("Piv tray stopping")
		_ = file.Close()
	}, nil
}

func formatEventError(prefix string, event filecube.Event) string {
	path := filepath.Base(event.Path)
	if path == "" {
		path = event.Path
	}
	if event.Err == nil {
		return strings.TrimSpace(prefix + ": " + path)
	}
	return strings.TrimSpace(prefix + ": " + path + ": " + event.Err.Error())
}

// conversionStartMessage tells the user up front that a large first open
// takes a moment; later opens reuse the cache.
func conversionStartMessage(event filecube.Event) string {
	name := filepath.Base(event.Path)
	if event.SourceBytes >= 200<<20 {
		return fmt.Sprintf("Preparing %s (%s) for analysis. This first open can take a little while; later opens are instant.", name, formatBytes(event.SourceBytes))
	}
	return "Preparing " + name + " for analysis..."
}

func conversionProgressText(event filecube.Event) string {
	seconds := int(event.Elapsed.Seconds())
	return fmt.Sprintf("Preparing %s - %ds, %s written", filepath.Base(event.Path), seconds, formatBytes(event.BytesWritten))
}

func formatBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/float64(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%d MB", n>>20)
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	default:
		return fmt.Sprintf("%d B", n)
	}
}
