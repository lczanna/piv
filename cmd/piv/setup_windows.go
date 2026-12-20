//go:build windows

package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	setupMessageOK               = 0x00000000
	setupMessageOKCancel         = 0x00000001
	setupMessageIconError        = 0x00000010
	setupMessageIconInformation  = 0x00000040
	setupMessageDefaultButtonOne = 0x00000000
	setupMessageSetForeground    = 0x00010000
	setupMessageTopMost          = 0x00040000
	setupMessageIDOK             = 1
	setupMessageIDCancel         = 2
)

const (
	setupChoiceReinstall = 1001
	setupChoiceUninstall = 1002
)

const (
	taskDialogOKButton          = 0x0001
	taskDialogCancelButton      = 0x0008
	taskDialogUseHIconMain      = 0x0002
	taskDialogAllowCancellation = 0x0008
	taskDialogPositionRelative  = 0x1000
	taskDialogSizeToContent     = 0x01000000
)

var (
	setupUser32            = syscall.NewLazyDLL("user32.dll")
	setupKernel            = syscall.NewLazyDLL("kernel32.dll")
	setupComctl32          = syscall.NewLazyDLL("comctl32.dll")
	procSetupMessageBoxW   = setupUser32.NewProc("MessageBoxW")
	procGetForeground      = setupUser32.NewProc("GetForegroundWindow")
	procCloseHandle        = setupKernel.NewProc("CloseHandle")
	procCreateSnapshot     = setupKernel.NewProc("CreateToolhelp32Snapshot")
	procOpenProcess        = setupKernel.NewProc("OpenProcess")
	procProcess32FirstW    = setupKernel.NewProc("Process32FirstW")
	procProcess32NextW     = setupKernel.NewProc("Process32NextW")
	procQueryProcessImage  = setupKernel.NewProc("QueryFullProcessImageNameW")
	procTerminateProcess   = setupKernel.NewProc("TerminateProcess")
	procTaskDialogIndirect = setupComctl32.NewProc("TaskDialogIndirect")
)

const (
	toolhelpSnapshotProcess        = 0x00000002
	processTerminate               = 0x0001
	processQueryLimitedInformation = 0x1000
)

const maxWindowsPath = 32768

// commctrl.h packs TASKDIALOGCONFIG and TASKDIALOG_BUTTON on 1-byte
// boundaries, even on Win64. Byte arrays prevent Go from inserting padding
// before pointers. Keep the backing UTF-16 strings alive across the call.
type dialogPointer [unsafe.Sizeof(uintptr(0))]byte

func dialogPtr(p uintptr) (raw dialogPointer) {
	if len(raw) == 8 {
		binary.LittleEndian.PutUint64(raw[:], uint64(p))
	} else {
		binary.LittleEndian.PutUint32(raw[:], uint32(p))
	}
	return raw
}

type taskDialogConfig struct {
	Size                                                                             uint32
	Parent, Instance                                                                 dialogPointer
	Flags, CommonButtons                                                             uint32
	WindowTitle, MainIcon, MainInstruction, Content                                  dialogPointer
	ButtonCount                                                                      uint32
	Buttons                                                                          dialogPointer
	DefaultButton                                                                    int32
	RadioButtonCount                                                                 uint32
	RadioButtons                                                                     dialogPointer
	DefaultRadioButton                                                               int32
	VerificationText, ExpandedInformation, ExpandedControlText, CollapsedControlText dialogPointer
	FooterIcon, Footer, Callback, CallbackData                                       dialogPointer
	Width                                                                            uint32
}

type taskDialogButton struct {
	ButtonID int32
	Text     dialogPointer
}

type setupDialogButton struct {
	ID   int
	Text string
}

type processEntry32 struct {
	Size              uint32
	Usage             uint32
	ProcessID         uint32
	DefaultHeapID     uintptr
	ModuleID          uint32
	Threads           uint32
	ParentProcessID   uint32
	PriorityClassBase int32
	Flags             uint32
	ExeFile           [260]uint16
}

func runSetupImpl(opts setupOptions) error {
	currentExe, err := os.Executable()
	if err != nil {
		return err
	}
	installDir := pivInstallDir()
	installedExe := filepath.Join(installDir, "piv.exe")
	installed := isPivInstalled(installedExe)
	if !opts.Quiet {
		if installed {
			switch chooseInstalledSetupAction(installedExe) {
			case setupChoiceReinstall:
			case setupChoiceUninstall:
				if err := uninstallExistingFromSetup(currentExe, installedExe); err != nil {
					showSetupError(opts, err)
					return err
				}
				showSetupUninstallSuccess(opts)
				return nil
			default:
				return errSetupCancelled
			}
		} else if !confirmSetup(opts, installedExe) {
			return errSetupCancelled
		}
	}
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		showSetupError(opts, err)
		return err
	}
	stopInstalledPivForUpdate(currentExe, installedExe)
	if err := copyFileForSetup(currentExe, installedExe); err != nil {
		showSetupError(opts, err)
		return err
	}
	if err := runInstallForExe(opts.InstallOptions, installedExe); err != nil {
		showSetupError(opts, err)
		return err
	}
	trayStarted := false
	trayPID := 0
	if !opts.NoStart {
		pid, err := startTray(installedExe, opts.InstallOptions)
		if err != nil {
			showSetupError(opts, err)
			return err
		}
		if err := waitForTrayHealth(opts.InstallOptions, pid, 10*time.Second); err != nil {
			showSetupError(opts, err)
			return err
		}
		trayStarted = true
		trayPID = pid
	}
	fmt.Printf("Piv installed to %s\n", installedExe)
	showSetupSuccess(opts, installedExe, trayStarted, trayPID)
	return nil
}

func isPivInstalled(installedExe string) bool {
	info, err := os.Stat(installedExe)
	return err == nil && !info.IsDir()
}

func chooseInstalledSetupAction(installedExe string) int {
	content := fmt.Sprintf(
		"Piv is already installed for this Windows user.\n\nInstalled app:\n%s\n\nChoose Reinstall to replace the installed app with this installer and refresh startup plus Explorer integration.\n\nChoose Uninstall to remove Piv from this user profile.",
		installedExe,
	)
	button, ok := setupTaskDialogCustom(
		"Piv Setup",
		"Piv is already installed",
		content,
		[]setupDialogButton{
			{ID: setupChoiceReinstall, Text: "Reinstall"},
			{ID: setupChoiceUninstall, Text: "Uninstall"},
			{ID: setupMessageIDCancel, Text: "Cancel"},
		},
		setupChoiceReinstall,
	)
	if ok {
		return button
	}
	choice := setupMessageBox(
		"Piv is already installed",
		"Piv is already installed for this Windows user.\n\nClick OK to reinstall Piv from this installer, or Cancel to leave the existing installation unchanged.",
		setupMessageOKCancel|setupMessageIconInformation|setupMessageDefaultButtonOne,
	)
	if choice == setupMessageIDOK {
		return setupChoiceReinstall
	}
	return setupMessageIDCancel
}

func uninstallExistingFromSetup(currentExe string, installedExe string) error {
	stopInstalledPivForUpdate(currentExe, installedExe)
	if err := runUninstallImpl(); err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Clean(currentExe), filepath.Clean(installedExe)) {
		_ = os.Remove(installedExe)
		_ = os.Remove(filepath.Dir(installedExe))
	}
	return nil
}

func showSetupUninstallSuccess(opts setupOptions) {
	if opts.Quiet {
		return
	}
	setupMessageBox(
		"Piv Uninstalled",
		"Piv was uninstalled from this Windows user.\n\nThe startup registration and Explorer right-click entries were removed.",
		setupMessageOK|setupMessageIconInformation,
	)
}

func isSetupExecutable() bool {
	name := strings.ToLower(strings.TrimSuffix(filepath.Base(os.Args[0]), filepath.Ext(os.Args[0])))
	return strings.Contains(name, "setup") || strings.Contains(name, "install")
}

func copyFileForSetup(src string, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = os.Remove(dst)
	return os.Rename(tmp, dst)
}

func stopInstalledPivForUpdate(currentExe string, installedExe string) {
	if strings.EqualFold(filepath.Clean(currentExe), filepath.Clean(installedExe)) {
		return
	}
	if _, err := os.Stat(installedExe); err != nil {
		return
	}
	_ = terminateProcessesByImagePath(installedExe)
	time.Sleep(500 * time.Millisecond)
}

func terminateProcessesByImagePath(targetPath string) error {
	target, err := filepath.Abs(targetPath)
	if err != nil {
		target = targetPath
	}
	target = normalizeWindowsPathForCompare(target)
	snapshot, _, err := procCreateSnapshot.Call(toolhelpSnapshotProcess, 0)
	if snapshot == 0 || snapshot == ^uintptr(0) {
		return fmt.Errorf("CreateToolhelp32Snapshot failed: %w", err)
	}
	defer procCloseHandle.Call(snapshot)

	entry := processEntry32{Size: uint32(unsafe.Sizeof(processEntry32{}))}
	ok, _, err := procProcess32FirstW.Call(snapshot, uintptr(unsafe.Pointer(&entry)))
	if ok == 0 {
		return fmt.Errorf("Process32FirstW failed: %w", err)
	}
	currentPID := uint32(os.Getpid())
	for ok != 0 {
		if entry.ProcessID != 0 && entry.ProcessID != currentPID {
			if handle, matched := openProcessByTargetPath(entry.ProcessID, target); matched {
				procTerminateProcess.Call(handle, 0)
				procCloseHandle.Call(handle)
			} else if handle != 0 {
				procCloseHandle.Call(handle)
			}
		}
		ok, _, _ = procProcess32NextW.Call(snapshot, uintptr(unsafe.Pointer(&entry)))
	}
	return nil
}

func openProcessByTargetPath(pid uint32, target string) (uintptr, bool) {
	handle, _, _ := procOpenProcess.Call(processQueryLimitedInformation|processTerminate, 0, uintptr(pid))
	if handle == 0 {
		return 0, false
	}
	var buf [maxWindowsPath]uint16
	size := uint32(len(buf))
	ret, _, _ := procQueryProcessImage.Call(handle, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if ret == 0 || size == 0 {
		return handle, false
	}
	path := syscall.UTF16ToString(buf[:size])
	return handle, normalizeWindowsPathForCompare(path) == target
}

func normalizeWindowsPathForCompare(path string) string {
	return strings.ToLower(filepath.Clean(strings.TrimPrefix(path, `\\?\`)))
}

func startTray(exe string, opts installOptions) (int, error) {
	cmd := exec.Command(exe, "tray", "--host", opts.ServiceHost, "--port", fmt.Sprintf("%d", opts.ServicePort))
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000008}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
}

func waitForTrayHealth(opts installOptions, pid int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 500 * time.Millisecond}
	url := fmt.Sprintf("http://%s:%d/health", endpointHost(opts.ServiceHost), opts.ServicePort)
	var lastErr error
	for time.Now().Before(deadline) {
		resp, err := client.Get(url)
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK && (pid <= 0 || strings.Contains(string(body), fmt.Sprintf(`"pid":%d`, pid))) {
				return nil
			}
			lastErr = fmt.Errorf("health check returned HTTP %d", resp.StatusCode)
			if resp.StatusCode == http.StatusOK && pid > 0 {
				lastErr = fmt.Errorf("health check reached a different Piv process; expected pid %d, got %s", pid, strings.TrimSpace(string(body)))
			}
		} else {
			lastErr = err
		}
		time.Sleep(250 * time.Millisecond)
	}
	if lastErr == nil {
		return fmt.Errorf("Piv tray did not become ready at %s before setup timed out", url)
	}
	return fmt.Errorf("Piv tray did not become ready at %s: %w", url, lastErr)
}

func confirmSetup(opts setupOptions, installedExe string) bool {
	message := fmt.Sprintf(
		"Piv will be installed for your Windows user. No administrator rights are required.\n\n"+
			"Install location:\n%s\n\n"+
			"Setup will add \"%s\" to the right-click menu for CSV and Parquet files, start Piv with Windows, and start the tray service now.\n\n"+
			"Security: Piv listens only on %s:%d and rejects non-local requests.",
		installedExe,
		contextMenuLabel,
		endpointHost(opts.InstallOptions.ServiceHost),
		opts.InstallOptions.ServicePort,
	)
	if opts.InstallOptions.NoMenu {
		message = strings.ReplaceAll(message, "add \""+contextMenuLabel+"\" to the right-click menu for CSV and Parquet files, ", "skip right-click menu registration, ")
	}
	if opts.InstallOptions.NoTask {
		message = strings.ReplaceAll(message, "start Piv with Windows, ", "skip Windows startup registration, ")
	}
	if opts.NoStart {
		message = strings.ReplaceAll(message, "and start the tray service now.", "and leave the tray service stopped.")
	}
	return setupMessageBox("Install Piv", message, setupMessageOKCancel|setupMessageIconInformation|setupMessageDefaultButtonOne) == setupMessageIDOK
}

func showSetupSuccess(opts setupOptions, installedExe string, trayStarted bool, trayPID int) {
	if opts.Quiet {
		return
	}
	var status strings.Builder
	status.WriteString("Piv was installed successfully.\n\n")
	status.WriteString("Installed app:\n")
	status.WriteString(installedExe)
	status.WriteString("\n\n")
	if opts.InstallOptions.NoMenu {
		status.WriteString("Right-click menu: skipped\n")
	} else {
		status.WriteString("Right-click menu: added for CSV and Parquet files\n")
	}
	if opts.InstallOptions.NoTask {
		status.WriteString("Startup: skipped\n")
	} else {
		status.WriteString("Startup: Piv will run when you sign in to Windows\n")
	}
	if trayStarted {
		status.WriteString("Tray service: running now")
		if trayPID > 0 {
			status.WriteString(fmt.Sprintf(" (pid %d)", trayPID))
		}
		status.WriteByte('\n')
		status.WriteString("Endpoint: http://")
		status.WriteString(endpointHost(opts.InstallOptions.ServiceHost))
		status.WriteString(fmt.Sprintf(":%d/xmla\n\n", opts.InstallOptions.ServicePort))
		status.WriteString("Look for the Piv icon in the system tray. If it is not immediately visible, open the Windows tray overflow menu.\n\n")
		status.WriteString("Right-click the Piv icon to see status, uninstall, or quit.")
	} else {
		status.WriteString("Tray service: not started by setup\n")
	}
	setupMessageBox("Piv Installed", status.String(), setupMessageOK|setupMessageIconInformation)
}

func showSetupError(opts setupOptions, err error) {
	if opts.Quiet || err == nil {
		return
	}
	message := "Piv setup did not finish.\n\n" + err.Error() + "\n\nNo administrator rights are required. If this keeps happening, check:\n" + filepath.Join(pivUserDataDir(), "logs")
	setupMessageBox("Piv Setup Failed", message, setupMessageOK|setupMessageIconError)
}

func setupMessageBox(title string, message string, flags uintptr) int {
	commonButtons := uint32(taskDialogOKButton)
	if flags&setupMessageOKCancel != 0 {
		commonButtons |= taskDialogCancelButton
	}
	if button, ok := setupTaskDialog("Piv Setup", title, message, commonButtons); ok {
		return button
	}
	titlePtr, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return 0
	}
	messagePtr, err := syscall.UTF16PtrFromString(message)
	if err != nil {
		return 0
	}
	ret, _, _ := procSetupMessageBoxW.Call(
		setupDialogParent(),
		uintptr(unsafe.Pointer(messagePtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		flags|setupMessageSetForeground|setupMessageTopMost,
	)
	return int(ret)
}

func setupTaskDialog(windowTitle, mainInstruction, content string, commonButtons uint32) (int, bool) {
	return showTaskDialog(windowTitle, mainInstruction, content, commonButtons, nil, 0)
}

func setupTaskDialogCustom(windowTitle, mainInstruction, content string, buttons []setupDialogButton, defaultButton int) (int, bool) {
	if len(buttons) == 0 {
		return 0, false
	}
	return showTaskDialog(windowTitle, mainInstruction, content, 0, buttons, defaultButton)
}

func showTaskDialog(windowTitle, mainInstruction, content string, commonButtons uint32, buttons []setupDialogButton, defaultButton int) (int, bool) {
	if err := procTaskDialogIndirect.Find(); err != nil {
		return 0, false
	}
	// Packed pointer fields are opaque to Go. Pin the referenced storage
	// until Windows has finished reading all of the dialog controls.
	var pins runtime.Pinner
	defer pins.Unpin()
	label := func(text string) dialogPointer {
		ptr := mustUTF16Ptr(text)
		pins.Pin(ptr)
		return dialogPtr(uintptr(unsafe.Pointer(ptr)))
	}
	cfg := taskDialogConfig{
		Size:            uint32(unsafe.Sizeof(taskDialogConfig{})),
		Parent:          dialogPtr(setupDialogParent()),
		Flags:           taskDialogAllowCancellation | taskDialogPositionRelative | taskDialogSizeToContent,
		CommonButtons:   commonButtons,
		WindowTitle:     label(windowTitle),
		MainInstruction: label(mainInstruction),
		Content:         label(content),
		DefaultButton:   int32(defaultButton),
	}
	taskButtons := make([]taskDialogButton, len(buttons))
	for i, b := range buttons {
		taskButtons[i] = taskDialogButton{ButtonID: int32(b.ID), Text: label(b.Text)}
	}
	if len(buttons) > 0 {
		pins.Pin(&taskButtons[0])
		cfg.ButtonCount = uint32(len(buttons))
		cfg.Buttons = dialogPtr(uintptr(unsafe.Pointer(&taskButtons[0])))
	}
	icon := loadEmbeddedTrayIcon(32, 32)
	if icon != 0 {
		defer procDestroyIcon.Call(icon)
		cfg.Flags |= taskDialogUseHIconMain
		cfg.MainIcon = dialogPtr(icon)
	}
	var button int32
	ret, _, _ := procTaskDialogIndirect.Call(uintptr(unsafe.Pointer(&cfg)), uintptr(unsafe.Pointer(&button)), 0, 0)
	if ret != 0 {
		return 0, false
	}
	if button == 0 {
		return setupMessageIDCancel, true
	}
	return int(button), true
}

func setupDialogParent() uintptr {
	window, _, _ := procGetForeground.Call()
	return window
}
