package main

import (
	"archive/zip"
	"bytes"
	"context"
	"embed"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

//go:embed payload/*
var payloadFS embed.FS

const (
	appTitle              = "VirtualDisplays"
	usbipVersion   uint16 = 0x0111
	opReqDevlist   uint16 = 0x8005
	opRepDevlist   uint16 = 0x0005
	opReqImport    uint16 = 0x8003
	opRepImport    uint16 = 0x0003
	usbipCmdSubmit uint32 = 1
	usbipCmdUnlink uint32 = 2
	usbipRetSubmit uint32 = 3
	usbipRetUnlink uint32 = 4

	WM_CREATE             = 0x0001
	WM_DESTROY            = 0x0002
	WM_CLOSE              = 0x0010
	WM_COMMAND            = 0x0111
	WM_SETFONT            = 0x0030
	WM_SETICON            = 0x0080
	WM_APP_AUTOSTART      = 0x8001
	WM_APP_WORK_DONE      = 0x8002
	WM_APP_WORK_ERROR     = 0x8003
	WM_APP_UI_FLUSH       = 0x8004
	WM_APP_DEFERRED_INIT  = 0x8005
	WM_APP_INIT_DONE      = 0x8006
	WM_APP_REFRESH_LIST   = 0x8007
	WM_APP_DRIVER_CHECK   = 0x8008
	WM_APP_PREVIEW_FRAME  = 0x8009
	WM_APP_ELEVATION_DONE = 0x800A
	WM_TIMER              = 0x0113
	WM_PAINT              = 0x000F
	ICON_SMALL            = 0
	ICON_BIG              = 1
	EM_SETSEL             = 0x00B1
	EM_REPLACESEL         = 0x00C2
	EM_LIMITTEXT          = 0x00C5
	EM_SETREADONLY        = 0x00CF
	WS_OVERLAPPEDWINDOW   = 0x00CF0000
	WS_VISIBLE            = 0x10000000
	WS_CHILD              = 0x40000000
	WS_BORDER             = 0x00800000
	WS_VSCROLL            = 0x00200000
	ES_MULTILINE          = 0x0004
	ES_AUTOVSCROLL        = 0x0040
	ES_READONLY           = 0x0800
	BS_PUSHBUTTON         = 0x00000000
	LBS_NOTIFY            = 0x00000001
	LB_ADDSTRING          = 0x0180
	LB_RESETCONTENT       = 0x0184
	LB_GETCURSEL          = 0x0188
	LB_GETTEXT            = 0x0189
	LB_GETTEXTLEN         = 0x018A
	LB_ERR                = ^uintptr(0)
	LBN_SELCHANGE         = 1
	HALFTONE              = 4
	SRCCOPY               = 0x00CC0020
	MONITORINFOF_PRIMARY  = 1
	CW_USEDEFAULT         = 0x80000000
	SW_SHOW               = 5
	SW_SHOWNORMAL         = 1
	COLOR_WINDOW          = 5
	DEFAULT_GUI_FONT      = 17
	IMAGE_ICON            = 1
	LR_LOADFROMFILE       = 0x0010
	LR_DEFAULTSIZE        = 0x0040

	idInstall     = 1001
	idStart       = 1002
	idStop        = 1003
	idLogs        = 1004
	idMatrix      = 1005
	idAdd         = 1101
	idRemove      = 1102
	idPreview     = 1103
	idShowLog     = 1104
	idDisplayList = 1105
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")

	procRegisterClassEx        = user32.NewProc("RegisterClassExW")
	procCreateWindowEx         = user32.NewProc("CreateWindowExW")
	procDefWindowProc          = user32.NewProc("DefWindowProcW")
	procShowWindow             = user32.NewProc("ShowWindow")
	procUpdateWindow           = user32.NewProc("UpdateWindow")
	procGetMessage             = user32.NewProc("GetMessageW")
	procTranslateMessage       = user32.NewProc("TranslateMessage")
	procDispatchMessage        = user32.NewProc("DispatchMessageW")
	procPostQuitMessage        = user32.NewProc("PostQuitMessage")
	procPostMessage            = user32.NewProc("PostMessageW")
	procDestroyWindow          = user32.NewProc("DestroyWindow")
	procSendMessage            = user32.NewProc("SendMessageW")
	procSetWindowText          = user32.NewProc("SetWindowTextW")
	procGetWindowText          = user32.NewProc("GetWindowTextW")
	procMessageBox             = user32.NewProc("MessageBoxW")
	procLoadCursor             = user32.NewProc("LoadCursorW")
	procLoadImage              = user32.NewProc("LoadImageW")
	procEnumDisplayMonitors    = user32.NewProc("EnumDisplayMonitors")
	procGetMonitorInfo         = user32.NewProc("GetMonitorInfoW")
	procBeginPaint             = user32.NewProc("BeginPaint")
	procEndPaint               = user32.NewProc("EndPaint")
	procGetClientRect          = user32.NewProc("GetClientRect")
	procGetDC                  = user32.NewProc("GetDC")
	procReleaseDC              = user32.NewProc("ReleaseDC")
	procSetTimer               = user32.NewProc("SetTimer")
	procKillTimer              = user32.NewProc("KillTimer")
	procInvalidateRect         = user32.NewProc("InvalidateRect")
	procTextOut                = gdi32.NewProc("TextOutW")
	procStretchBlt             = gdi32.NewProc("StretchBlt")
	procSetStretchBltMode      = gdi32.NewProc("SetStretchBltMode")
	procCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	procSelectObject           = gdi32.NewProc("SelectObject")
	procDeleteObject           = gdi32.NewProc("DeleteObject")
	procDeleteDC               = gdi32.NewProc("DeleteDC")
	procBitBlt                 = gdi32.NewProc("BitBlt")
	procGetModuleHandle        = kernel32.NewProc("GetModuleHandleW")
	procGetStockObject         = gdi32.NewProc("GetStockObject")
	procShellExecute           = shell32.NewProc("ShellExecuteW")
	procIsUserAnAdmin          = shell32.NewProc("IsUserAnAdmin")

	mainWnd         uintptr
	previewWnd      uintptr
	displayListWnd  uintptr
	previewBitmap   uintptr
	previewBmpW     int32
	previewBmpH     int32
	previewStop     chan struct{}
	previewMu       sync.Mutex
	editWnd         uintptr
	statusWnd       uintptr
	c005Wnd         uintptr
	c006Wnd         uintptr
	c013Wnd         uintptr
	logMu           sync.Mutex
	logFile         *os.File
	payloadRoot     string
	serverMu        sync.Mutex
	serverListener  net.Listener
	serverStop      chan struct{}
	monitorStop     chan struct{}
	diagMu          sync.RWMutex
	diagC005        = [4]byte{0x00, 0x00, 0x00, 0x00}
	diagC006        = [4]byte{0x15, 0x00, 0xff, 0xf0}
	diagC013        = [4]byte{0x00, 0x00, 0x00, 0x00}
	activeC013Post  = [4]byte{0x00, 0x00, 0x00, 0x00}
	autoAction      string
	startupLogPath  string
	workMu          sync.Mutex
	workRunning     bool
	workResult      string
	workError       string
	uiMu            sync.Mutex
	uiPendingLog    []string
	uiFlushPosted   bool
	uiPendingStatus string
	payloadReady    bool
	payloadInitErr  string
	displayItems    []string
	displayRecords  []displayRecord
	selectedDisplay int
	elevationAction string
	elevationOK     bool
)

type WNDCLASSEX struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type POINT struct{ X, Y int32 }

type RECT struct {
	Left, Top, Right, Bottom int32
}

type MONITORINFO struct {
	CbSize    uint32
	RcMonitor RECT
	RcWork    RECT
	DwFlags   uint32
}

type displayRecord struct {
	Name       string
	Instance   string
	DeviceName string
	IsVirtual  bool
}

type PAINTSTRUCT struct {
	Hdc         uintptr
	FErase      int32
	RcPaint     RECT
	FRestore    int32
	FIncUpdate  int32
	RgbReserved [32]byte
}
type MSG struct {
	Hwnd     uintptr
	Message  uint32
	WParam   uintptr
	LParam   uintptr
	Time     uint32
	Pt       POINT
	LPrivate uint32
}

func utf16Ptr(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func init() { selectedDisplay = -1 }

func loword(v uintptr) uint16 { return uint16(v & 0xffff) }
func hiword(v uintptr) uint16 { return uint16((v >> 16) & 0xffff) }
func getWindowText(hwnd uintptr) string {
	buf := make([]uint16, 256)
	n, _, _ := procGetWindowText.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return syscall.UTF16ToString(buf[:n])
}

func parseFourBytes(text string) ([4]byte, error) {
	var result [4]byte
	clean := strings.NewReplacer(" ", "", "-", "", ":", "", "0x", "", "0X", "").Replace(strings.TrimSpace(text))
	if len(clean) != 8 {
		return result, fmt.Errorf("expected exactly 8 hexadecimal characters, got %q", text)
	}
	decoded, err := hex.DecodeString(clean)
	if err != nil || len(decoded) != 4 {
		return result, fmt.Errorf("invalid four-byte hexadecimal value %q", text)
	}
	copy(result[:], decoded)
	return result, nil
}

func loadDiagnosticMatrixFromGUI() error {
	diagMu.Lock()
	diagC005 = [4]byte{0x00, 0x00, 0x00, 0x00}
	diagC006 = [4]byte{0x15, 0x00, 0xff, 0xf0}
	diagC013 = [4]byte{0x00, 0x00, 0x00, 0x00}
	activeC013Post = [4]byte{0x00, 0x00, 0x00, 0x00}
	diagMu.Unlock()
	return nil
}

func diagnosticReplies() ([4]byte, [4]byte, [4]byte) {
	diagMu.RLock()
	defer diagMu.RUnlock()
	return diagC005, diagC006, diagC013
}

func appendLog(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	if !strings.HasSuffix(line, "\n") {
		line += "\r\n"
	}
	stamp := time.Now().Format("2006-01-02 15:04:05.000 ")
	full := stamp + line

	logMu.Lock()
	if logFile != nil {
		_, _ = logFile.WriteString(full)
	}
	logMu.Unlock()

	post := false
	uiMu.Lock()
	if len(uiPendingLog) >= 300 {
		uiPendingLog = uiPendingLog[len(uiPendingLog)-200:]
		uiPendingLog = append(uiPendingLog, time.Now().Format("2006-01-02 15:04:05.000 ")+"[GUI log throttled: repetitive USB lines omitted]\r\n")
	}
	uiPendingLog = append(uiPendingLog, full)
	if !uiFlushPosted {
		uiFlushPosted = true
		post = true
	}
	uiMu.Unlock()
	if post && mainWnd != 0 {
		procPostMessage.Call(mainWnd, WM_APP_UI_FLUSH, 0, 0)
	}
}

func setStatus(text string) {
	post := false
	uiMu.Lock()
	uiPendingStatus = text
	if !uiFlushPosted {
		uiFlushPosted = true
		post = true
	}
	uiMu.Unlock()
	if post && mainWnd != 0 {
		procPostMessage.Call(mainWnd, WM_APP_UI_FLUSH, 0, 0)
	}
}

func flushUI() {
	uiMu.Lock()
	uiPendingLog = nil
	status := uiPendingStatus
	uiPendingStatus = ""
	uiFlushPosted = false
	uiMu.Unlock()

	if status != "" && statusWnd != 0 {
		procSetWindowText.Call(statusWnd, uintptr(unsafe.Pointer(utf16Ptr(status))))
	}
}

func messageBox(title, text string) {
	procMessageBox.Call(mainWnd, uintptr(unsafe.Pointer(utf16Ptr(text))), uintptr(unsafe.Pointer(utf16Ptr(title))), 0)
}

func isAdmin() bool {
	r, _, _ := procIsUserAnAdmin.Call()
	return r != 0
}

func startupTrace(format string, args ...any) {
	if startupLogPath == "" {
		startupLogPath = filepath.Join(os.TempDir(), "VirtualDisplays-startup.log")
	}
	line := time.Now().Format("2006-01-02 15:04:05.000 ") + fmt.Sprintf(format, args...) + "\r\n"
	f, err := os.OpenFile(startupLogPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err == nil {
		_, _ = f.WriteString(line)
		_ = f.Close()
	}
}

func elevateSelfWithAction(action string) bool {
	exe, err := os.Executable()
	if err != nil {
		startupTrace("Elevation failed: os.Executable: %v", err)
		return false
	}
	cwd, _ := os.Getwd()
	params := ""
	if action != "" {
		params = "--auto-" + action
	}
	startupTrace("Requesting elevation. Action=%s EXE=%s", action, exe)
	r, _, callErr := procShellExecute.Call(0,
		uintptr(unsafe.Pointer(utf16Ptr("runas"))),
		uintptr(unsafe.Pointer(utf16Ptr(exe))),
		uintptr(unsafe.Pointer(utf16Ptr(params))),
		uintptr(unsafe.Pointer(utf16Ptr(cwd))),
		SW_SHOWNORMAL)
	startupTrace("ShellExecute runas result=%d error=%v action=%s", r, callErr, action)
	return r > 32
}

func requestElevationAsync(action string) {
	uiMu.Lock()
	if elevationAction != "" {
		uiMu.Unlock()
		setStatus("Administrator request already in progress...")
		return
	}
	elevationAction = action
	elevationOK = false
	uiMu.Unlock()

	go func() {
		ok := elevateSelfWithAction(action)
		uiMu.Lock()
		elevationOK = ok
		uiMu.Unlock()
		if mainWnd != 0 {
			procPostMessage.Call(mainWnd, WM_APP_ELEVATION_DONE, 0, 0)
		}
	}()
}

func ensurePayload() error {
	baseData := os.Getenv("ProgramData")
	if !isAdmin() {
		baseData = os.Getenv("LocalAppData")
	}
	if baseData == "" {
		baseData = os.TempDir()
	}
	payloadRoot = filepath.Join(baseData, "VirtualDisplays")
	if err := os.MkdirAll(filepath.Join(payloadRoot, "logs"), 0755); err != nil {
		return err
	}
	for _, name := range []string{"drivers.zip", "VirtualDisplay.ico", "VirtualDisplay.png", "APP_LICENSES.txt", "THIRD_PARTY_NOTICES.txt", "README.txt"} {
		data, err := payloadFS.ReadFile("payload/" + name)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(payloadRoot, name), data, 0644); err != nil {
			return err
		}
	}
	if err := extractZip(filepath.Join(payloadRoot, "drivers.zip"), payloadRoot); err != nil {
		return err
	}
	lf, err := os.OpenFile(filepath.Join(payloadRoot, "logs", "VirtualDisplays.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	logFile = lf
	return nil
}

func extractZip(zipPath, dest string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer r.Close()
	cleanDest, _ := filepath.Abs(dest)
	for _, f := range r.File {
		target := filepath.Join(dest, filepath.FromSlash(f.Name))
		abs, _ := filepath.Abs(target)
		if !strings.HasPrefix(strings.ToLower(abs), strings.ToLower(cleanDest)+strings.ToLower(string(os.PathSeparator))) && abs != cleanDest {
			return errors.New("invalid path in embedded ZIP")
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		src, err := f.Open()
		if err != nil {
			return err
		}
		dst, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, f.Mode())
		if err != nil {
			src.Close()
			return err
		}
		_, cpErr := io.Copy(dst, src)
		src.Close()
		dst.Close()
		if cpErr != nil {
			return cpErr
		}
	}
	return nil
}

func runCommand(timeout time.Duration, path string, args ...string) (int, string) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		code = 1
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			code = 1460
		}
	}
	return code, strings.TrimSpace(string(out))
}

func installDrivers() error {
	setStatus("Installing drivers...")
	appendLog("Installing the embedded USB/IP drivers without modification.")
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	pnputil := filepath.Join(root, "System32", "pnputil.exe")
	infs := []string{
		filepath.Join(payloadRoot, "drivers", "ude", "usbip2_ude.inf"),
		filepath.Join(payloadRoot, "drivers", "filter", "usbip2_filter.inf"),
	}
	for _, inf := range infs {
		if _, err := os.Stat(inf); err != nil {
			return fmt.Errorf("Driver file is missing: %s", inf)
		}
		code, out := runCommand(90*time.Second, pnputil, "/add-driver", inf, "/install")
		appendLog("pnputil %s: ExitCode=%d\r\n%s", filepath.Base(inf), code, out)
		if code != 0 && !strings.Contains(strings.ToLower(out), "already") && !strings.Contains(strings.ToLower(out), "bereits") {
			return fmt.Errorf("Driver installation failed: %s", filepath.Base(inf))
		}
	}
	code, out := runCommand(60*time.Second, pnputil, "/scan-devices")
	appendLog("PnP scan: ExitCode=%d %s", code, out)
	setStatus("Drivers installed")
	return nil
}

func driverStackReady() bool {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	sc := filepath.Join(root, "System32", "sc.exe")
	for _, svc := range []string{"usbip2_ude", "usbip2_filter"} {
		code, out := runCommand(8*time.Second, sc, "query", svc)
		if code != 0 || !strings.Contains(strings.ToUpper(out), "STATE") {
			appendLog("Automatic driver check: %s missing or unavailable.", svc)
			return false
		}
	}
	return true
}

func automaticDriverCheck() {
	go func() {
		if driverStackReady() {
			appendLog("Automatic driver check: USB/IP drivers found.")
			setStatus("Ready")
			refreshDisplayListAsync()
			return
		}
		appendLog("Automatic driver check: install/repair required.")
		if mainWnd != 0 {
			procPostMessage.Call(mainWnd, WM_APP_DRIVER_CHECK, 0, 0)
		}
	}()
}

func queryDisplayRecords() []displayRecord {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	ps := filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	script := `$ErrorActionPreference='SilentlyContinue'; ` +
		`$mons = Get-CimInstance -Namespace root\wmi -ClassName WmiMonitorID | Where-Object Active; ` +
		`$targets = Get-CimInstance -Namespace root\wmi -ClassName WmiMonitorConnectionParams; ` +
		`$i=0; foreach($m in $mons){ $i++; $name=''; try { if($m.UserFriendlyName){ $name=[Text.Encoding]::ASCII.GetString([byte[]]$m.UserFriendlyName).Trim([char]0) } } catch {}; ` +
		`if([string]::IsNullOrWhiteSpace($name)){ $name='Display '+$i }; $inst=$m.InstanceName; ` +
		`$virt = ($inst -match '17E9|DISPLAYLINK|USB\\VID_17E9'); ` +
		`$dev=''; try { $dev=(Get-CimInstance Win32_DesktopMonitor | Where-Object { $_.PNPDeviceID -and ($inst -like ('*'+$_.PNPDeviceID.Replace('\','\\')+'*') -or $_.PNPDeviceID -match 'DISPLAYLINK|17E9') } | Select-Object -First 1 -ExpandProperty DeviceID) } catch {}; ` +
		`Write-Output ($name+[char]9+$inst+[char]9+$dev+[char]9+($(if($virt){'1'}else{'0'}))) }`
	code, out := runCommand(15*time.Second, ps, "-NoProfile", "-Command", script)
	if code != 0 {
		appendLog("Display enumeration failed: %s", out)
		return nil
	}
	var records []displayRecord
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		for len(parts) < 4 {
			parts = append(parts, "")
		}
		rec := displayRecord{
			Name:       strings.TrimSpace(parts[0]),
			Instance:   strings.TrimSpace(parts[1]),
			DeviceName: strings.TrimSpace(parts[2]),
			IsVirtual:  strings.TrimSpace(parts[3]) == "1",
		}
		records = append(records, rec)
	}
	return records
}

func queryDisplays() []string {
	recs := queryDisplayRecords()
	var items []string
	for _, r := range recs {
		name := r.Name
		if r.IsVirtual {
			name += "  (VirtualDisplays)"
		}
		items = append(items, name)
	}
	return items
}

func refreshDisplayListAsync() {
	go func() {
		recs := queryDisplayRecords()
		items := make([]string, 0, len(recs))
		for _, r := range recs {
			name := r.Name
			if r.IsVirtual {
				name += "  (VirtualDisplays)"
			}
			items = append(items, name)
		}
		uiMu.Lock()
		displayRecords = append([]displayRecord(nil), recs...)
		displayItems = append([]string(nil), items...)
		uiMu.Unlock()
		if mainWnd != 0 {
			procPostMessage.Call(mainWnd, WM_APP_REFRESH_LIST, 0, 0)
		}
	}()
}

func refreshDisplayListUI() {
	if displayListWnd == 0 {
		return
	}
	uiMu.Lock()
	items := append([]string(nil), displayItems...)
	sel := selectedDisplay
	uiMu.Unlock()

	procSendMessage.Call(displayListWnd, LB_RESETCONTENT, 0, 0)
	if len(items) == 0 {
		txt := "No active displays detected"
		procSendMessage.Call(displayListWnd, LB_ADDSTRING, 0, uintptr(unsafe.Pointer(utf16Ptr(txt))))
		return
	}
	for _, item := range items {
		procSendMessage.Call(displayListWnd, LB_ADDSTRING, 0, uintptr(unsafe.Pointer(utf16Ptr(item))))
	}
	if sel >= 0 && sel < len(items) {
		// LB_SETCURSEL = 0x0186
		procSendMessage.Call(displayListWnd, 0x0186, uintptr(sel), 0)
	}
}

type monitorEnumContext struct {
	Rects []RECT
}

var collectMonitorRectsCallback = syscall.NewCallback(func(hmon, hdc, rectPtr, data uintptr) uintptr {
	ctx := (*monitorEnumContext)(unsafe.Pointer(data))
	var mi MONITORINFO
	mi.CbSize = uint32(unsafe.Sizeof(mi))
	r, _, _ := procGetMonitorInfo.Call(hmon, uintptr(unsafe.Pointer(&mi)))
	if r != 0 {
		ctx.Rects = append(ctx.Rects, mi.RcMonitor)
	}
	return 1
})

func allMonitorRects() []RECT {
	ctx := monitorEnumContext{}
	procEnumDisplayMonitors.Call(0, 0, collectMonitorRectsCallback, uintptr(unsafe.Pointer(&ctx)))
	return ctx.Rects
}

func selectedDisplayIndex() int {
	uiMu.Lock()
	defer uiMu.Unlock()
	return selectedDisplay
}

func selectBestVirtualDisplayIndex() int {
	uiMu.Lock()
	defer uiMu.Unlock()

	if selectedDisplay >= 0 && selectedDisplay < len(displayRecords) && displayRecords[selectedDisplay].IsVirtual {
		return selectedDisplay
	}
	for i, r := range displayRecords {
		if r.IsVirtual {
			return i
		}
	}
	if selectedDisplay >= 0 && selectedDisplay < len(displayRecords) {
		return selectedDisplay
	}
	return -1
}

func targetMonitorRect() (RECT, bool) {
	rects := allMonitorRects()
	if len(rects) == 0 {
		return RECT{}, false
	}

	idx := selectBestVirtualDisplayIndex()
	if idx < 0 {
		return RECT{}, false
	}

	// WMI monitor order and EnumDisplayMonitors order generally align for active
	// displays on Windows. Use the selected record index when possible.
	if idx < len(rects) {
		return rects[idx], true
	}

	// If ordering differs, prefer the last non-primary-looking rect as a safe
	// fallback for an added virtual display rather than always the first
	// secondary monitor.
	if len(rects) > 1 {
		return rects[len(rects)-1], true
	}
	return rects[0], true
}

func replacePreviewBitmap(hbmp uintptr, w, h int32) {
	previewMu.Lock()
	old := previewBitmap
	previewBitmap = hbmp
	previewBmpW = w
	previewBmpH = h
	previewMu.Unlock()
	if old != 0 {
		procDeleteObject.Call(old)
	}
}

func capturePreviewFrame() bool {
	src, ok := targetMonitorRect()
	if !ok {
		return false
	}
	srcW := src.Right - src.Left
	srcH := src.Bottom - src.Top
	if srcW <= 0 || srcH <= 0 {
		return false
	}

	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return false
	}
	defer procReleaseDC.Call(0, screenDC)

	memDC, _, _ := procCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return false
	}
	defer procDeleteDC.Call(memDC)

	hbmp, _, _ := procCreateCompatibleBitmap.Call(screenDC, uintptr(srcW), uintptr(srcH))
	if hbmp == 0 {
		return false
	}

	oldObj, _, _ := procSelectObject.Call(memDC, hbmp)
	okBlt, _, _ := procBitBlt.Call(
		memDC,
		0, 0, uintptr(srcW), uintptr(srcH),
		screenDC,
		uintptr(src.Left), uintptr(src.Top),
		SRCCOPY,
	)
	if oldObj != 0 {
		procSelectObject.Call(memDC, oldObj)
	}
	if okBlt == 0 {
		procDeleteObject.Call(hbmp)
		return false
	}

	replacePreviewBitmap(hbmp, srcW, srcH)
	return true
}

func startPreviewWorker() {
	if previewStop != nil {
		return
	}
	previewStop = make(chan struct{})
	stop := previewStop
	go func() {
		t := time.NewTicker(250 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				if previewWnd == 0 {
					continue
				}
				if capturePreviewFrame() {
					procPostMessage.Call(previewWnd, WM_APP_PREVIEW_FRAME, 0, 0)
				}
			}
		}
	}()
}

func stopPreviewWorker() {
	if previewStop != nil {
		closeSafe(previewStop)
		previewStop = nil
	}
	previewMu.Lock()
	old := previewBitmap
	previewBitmap = 0
	previewBmpW = 0
	previewBmpH = 0
	previewMu.Unlock()
	if old != 0 {
		procDeleteObject.Call(old)
	}
}

func drawPreviewFrame(hwnd, hdc uintptr) {
	var client RECT
	procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&client)))
	dstW := client.Right - client.Left
	dstH := client.Bottom - client.Top

	previewMu.Lock()
	defer previewMu.Unlock()

	hbmp := previewBitmap
	srcW := previewBmpW
	srcH := previewBmpH

	if hbmp == 0 || srcW <= 0 || srcH <= 0 {
		msg := "Waiting for selected virtual display..."
		procTextOut.Call(hdc, 18, 18, uintptr(unsafe.Pointer(utf16Ptr(msg))), uintptr(len(msg)))
		return
	}

	memDC, _, _ := procCreateCompatibleDC.Call(hdc)
	if memDC == 0 {
		return
	}
	defer procDeleteDC.Call(memDC)

	oldObj, _, _ := procSelectObject.Call(memDC, hbmp)
	procSetStretchBltMode.Call(hdc, HALFTONE)
	procStretchBlt.Call(
		hdc,
		0, 0, uintptr(dstW), uintptr(dstH),
		memDC,
		0, 0, uintptr(srcW), uintptr(srcH),
		SRCCOPY,
	)
	if oldObj != 0 {
		procSelectObject.Call(memDC, oldObj)
	}
}

func previewWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case WM_CREATE:
		previewWnd = hwnd
		applyIconToWindow(hwnd)
		startPreviewWorker()
		return 0
	case WM_APP_PREVIEW_FRAME:
		procInvalidateRect.Call(hwnd, 0, 0)
		return 0
	case WM_PAINT:
		var ps PAINTSTRUCT
		hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		drawPreviewFrame(hwnd, hdc)
		procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case WM_CLOSE:
		stopPreviewWorker()
		previewWnd = 0
		procDestroyWindow.Call(hwnd)
		return 0
	case WM_DESTROY:
		if hwnd == previewWnd {
			stopPreviewWorker()
			previewWnd = 0
		}
		return 0
	}
	r, _, _ := procDefWindowProc.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func showVirtualDisplay() {
	// Refresh monitor metadata before opening. If multiple virtual displays exist,
	// the selected list entry decides which one is previewed.
	refreshDisplayListAsync()

	if previewWnd != 0 {
		stopPreviewWorker()
		startPreviewWorker()
		procShowWindow.Call(previewWnd, SW_SHOW)
		procUpdateWindow.Call(previewWnd)
		return
	}

	hinst, _, _ := procGetModuleHandle.Call(0)
	className := utf16Ptr("VirtualDisplaysPreviewWindow")
	cursor, _, _ := procLoadCursor.Call(0, 32512)

	wc := WNDCLASSEX{
		CbSize:        uint32(unsafe.Sizeof(WNDCLASSEX{})),
		LpfnWndProc:   syscall.NewCallback(previewWndProc),
		HInstance:     hinst,
		HCursor:       cursor,
		HbrBackground: COLOR_WINDOW + 1,
		LpszClassName: className,
	}
	procRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, _ := procCreateWindowEx.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(utf16Ptr("Virtual Display Preview"))),
		WS_OVERLAPPEDWINDOW|WS_VISIBLE,
		CW_USEDEFAULT, CW_USEDEFAULT, 720, 460,
		mainWnd, 0, hinst, 0,
	)
	if hwnd != 0 {
		previewWnd = hwnd
		applyIconToWindow(hwnd)
		procShowWindow.Call(hwnd, SW_SHOW)
		procUpdateWindow.Call(hwnd)
	}
}

func openLogs() {
	if payloadRoot == "" {
		return
	}
	logPath := filepath.Join(payloadRoot, "logs", "VirtualDisplays.log")
	if _, err := os.Stat(logPath); err == nil {
		procShellExecute.Call(0,
			uintptr(unsafe.Pointer(utf16Ptr("open"))),
			uintptr(unsafe.Pointer(utf16Ptr(logPath))),
			0, 0, SW_SHOWNORMAL)
		return
	}
	procShellExecute.Call(0,
		uintptr(unsafe.Pointer(utf16Ptr("open"))),
		uintptr(unsafe.Pointer(utf16Ptr(filepath.Join(payloadRoot, "logs")))),
		0, 0, SW_SHOWNORMAL)
}

func findUSBIP() string {
	exe, _ := os.Executable()
	pf := os.Getenv("ProgramFiles")
	pfx86 := os.Getenv("ProgramFiles(x86)")
	candidates := []string{
		filepath.Join(filepath.Dir(exe), "usbip.exe"),
		filepath.Join(payloadRoot, "usbip.exe"),
		filepath.Join(pf, "Virtual Cables Pro", "USBip", "usbip.exe"),
		filepath.Join(pf, "Virtual Surround Cables", "USBip", "usbip.exe"),
		filepath.Join(pf, "Virtual Driverless Hi-Fi Cable", "USBip", "usbip.exe"),
		filepath.Join(pf, "USBip", "usbip.exe"),
		filepath.Join(pfx86, "USBip", "usbip.exe"),
	}
	for _, p := range candidates {
		if p != "" {
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p
			}
		}
	}
	return ""
}

func detachAll(usbip string) {
	if usbip == "" {
		return
	}
	_, _ = runCommand(8*time.Second, usbip, "attach", "--stop-all")
	for i := 0; i < 16; i++ {
		_, _ = runCommand(3*time.Second, usbip, "detach", "--port", strconv.Itoa(i))
	}
}

func monitorCount() int {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	ps := filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := `@(Get-CimInstance -Namespace root\wmi -ClassName WmiMonitorID -ErrorAction SilentlyContinue | Where-Object Active).Count`
	code, out := runCommand(12*time.Second, ps, "-NoProfile", "-Command", cmd)
	if code != 0 {
		return 0
	}
	re := regexp.MustCompile(`\d+`)
	vals := re.FindAllString(out, -1)
	if len(vals) == 0 {
		return 0
	}
	n, _ := strconv.Atoi(vals[len(vals)-1])
	return n
}

type safeTestProfile struct {
	name     string
	c006     [4]byte
	c013Pre  [4]byte
	c013Post [4]byte
}

var safeTestProfiles = []safeTestProfile{
	{
		name:     "A-status0",
		c006:     [4]byte{0x15, 0x00, 0xff, 0xf0},
		c013Pre:  [4]byte{0x00, 0x00, 0x00, 0x00},
		c013Post: [4]byte{0x00, 0x00, 0x00, 0x00},
	},
	{
		name:     "B-status0",
		c006:     [4]byte{0x15, 0x01, 0xff, 0xf0},
		c013Pre:  [4]byte{0x00, 0x00, 0x00, 0x00},
		c013Post: [4]byte{0x00, 0x00, 0x00, 0x00},
	},
	{
		name:     "A-postBulk-status2",
		c006:     [4]byte{0x15, 0x00, 0xff, 0xf0},
		c013Pre:  [4]byte{0x00, 0x00, 0x00, 0x00},
		c013Post: [4]byte{0x02, 0x00, 0x00, 0x00},
	},
	{
		name:     "A-postBulk-status5",
		c006:     [4]byte{0x15, 0x00, 0xff, 0xf0},
		c013Pre:  [4]byte{0x00, 0x00, 0x00, 0x00},
		c013Post: [4]byte{0x05, 0x00, 0x00, 0x00},
	},
	{
		name:     "B-postBulk-status2",
		c006:     [4]byte{0x15, 0x01, 0xff, 0xf0},
		c013Pre:  [4]byte{0x00, 0x00, 0x00, 0x00},
		c013Post: [4]byte{0x02, 0x00, 0x00, 0x00},
	},
	{
		name:     "B-postBulk-status5",
		c006:     [4]byte{0x15, 0x01, 0xff, 0xf0},
		c013Pre:  [4]byte{0x00, 0x00, 0x00, 0x00},
		c013Post: [4]byte{0x05, 0x00, 0x00, 0x00},
	},
}

func setSafeTestProfile(p safeTestProfile) {
	diagMu.Lock()
	diagC005 = [4]byte{0, 0, 0, 0}
	diagC006 = p.c006
	diagC013 = p.c013Pre
	activeC013Post = p.c013Post
	diagMu.Unlock()
	appendLog("DEEP MATRIX PROFILE: %s C0/06=%x C0/13-pre=%x C0/13-postBulk=%x",
		p.name, p.c006, p.c013Pre, p.c013Post)
	if c006Wnd != 0 {
		procSetWindowText.Call(c006Wnd, uintptr(unsafe.Pointer(utf16Ptr(hex.EncodeToString(p.c006[:])))))
	}
	if c013Wnd != 0 {
		procSetWindowText.Call(c013Wnd, uintptr(unsafe.Pointer(utf16Ptr(hex.EncodeToString(p.c013Pre[:])))))
	}
}

func attachProfileOnce(usbip string, baseline int, p safeTestProfile) (bool, error) {
	setSafeTestProfile(p)
	appendLog("========== DEEP MATRIX TEST %s BEGIN ==========", p.name)
	setStatus("Testing " + p.name + "...")

	detachAll(usbip)
	stopServer()
	time.Sleep(600 * time.Millisecond)

	if err := startServer(); err != nil {
		return false, fmt.Errorf("%s server start: %w", p.name, err)
	}
	time.Sleep(400 * time.Millisecond)

	code, out := runCommand(15*time.Second, usbip, "--tcp-port", "3240", "list", "-r", "127.0.0.1")
	appendLog("%s DEVLIST ExitCode=%d\r\n%s", p.name, code, out)
	if code != 0 || !strings.Contains(out, "1-1") {
		stopServer()
		return false, fmt.Errorf("%s DEVLIST failed", p.name)
	}

	code, out = runCommand(30*time.Second, usbip, "--tcp-port", "3240", "attach", "-r", "127.0.0.1", "-b", "1-1", "--once")
	appendLog("%s ATTACH ExitCode=%d\r\n%s", p.name, code, out)
	if code != 0 {
		stopServer()
		return false, fmt.Errorf("%s attach failed", p.name)
	}

	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	pnputil := filepath.Join(root, "System32", "pnputil.exe")
	_, _ = runCommand(20*time.Second, pnputil, "/scan-devices")

	// Bounded observation window. We do not alter protocol values during this attach.
	for i := 0; i < 10; i++ {
		time.Sleep(1500 * time.Millisecond)
		n := monitorCount()
		appendLog("%s observation %d/10: monitors=%d baseline=%d", p.name, i+1, n, baseline)
		if n > baseline {
			appendLog("========== DEEP MATRIX SUCCESS %s: MONITOR %d -> %d ==========", p.name, baseline, n)
			setStatus("SUCCESS: " + p.name)
			displaySwitch := filepath.Join(root, "System32", "DisplaySwitch.exe")
			_, _ = runCommand(10*time.Second, displaySwitch, "/extend")
			return true, nil
		}
	}

	appendLog("========== DEEP MATRIX TEST %s NO MONITOR ==========", p.name)
	detachAll(usbip)
	stopServer()
	time.Sleep(1200 * time.Millisecond)
	return false, nil
}

func runSafeMatrix() {
	if !isPayloadReady() {
		setStatus("Initialization is still running...")
		appendLog("Matrix requested before initialization completed.")
		return
	}
	if !isAdmin() {
		setStatus("Administrator approval is required...")
		appendLog("Requesting UAC elevation for Deep Matrix.")
		startupTrace("Deep Matrix requesting UAC elevation.")
		if elevateSelfWithAction("matrix") {
			procDestroyWindow.Call(mainWnd)
		} else {
			messageBox("Administrator approval", "Elevation was cancelled or could not be started.")
			setStatus("Ready")
		}
		return
	}

	runWorker("Running deep DL-165 matrix...", func() error {
		if err := installDrivers(); err != nil {
			return err
		}
		usbip := findUSBIP()
		if usbip == "" {
			return errors.New("usbip.exe was not found")
		}
		baseline := monitorCount()
		appendLog("DEEP MATRIX START: baseline monitors=%d, profiles=%d", baseline, len(safeTestProfiles))
		for _, p := range safeTestProfiles {
			ok, err := attachProfileOnce(usbip, baseline, p)
			if err != nil {
				appendLog("Matrix profile %s error: %v", p.name, err)
				continue
			}
			if ok {
				appendLog("DEEP MATRIX STOPPED ON SUCCESS: %s", p.name)
				return nil
			}
		}
		appendLog("DEEP MATRIX FINISHED: no profile created a new monitor.")
		setStatus("Matrix complete - no monitor")
		return nil
	})
}

func startMonitor() {
	if !isPayloadReady() {
		setStatus("Initialization is still running...")
		appendLog("Start requested before initialization completed.")
		return
	}
	if !isAdmin() {
		setStatus("Administrator approval is required...")
		appendLog("Requesting UAC elevation for Add display.")
		requestElevationAsync("start")
		return
	}
	if err := loadDiagnosticMatrixFromGUI(); err != nil {
		messageBox("Invalid diagnostic value", err.Error())
		return
	}
	runWorker("Adding display...", func() error {
		startMonitorBlocking()
		return nil
	})
}

func startMonitorBlocking() {
	if !isAdmin() {
		setStatus("Administrator approval is required...")
		appendLog("Requesting UAC elevation for Add display.")
		if elevateSelfWithAction("start") {
			procDestroyWindow.Call(mainWnd)
		} else {
			messageBox("Administrator approval", "Elevation was cancelled or could not be started.")
			setStatus("Ready")
		}
		return
	}
	if err := loadDiagnosticMatrixFromGUI(); err != nil {
		appendLog("ERROR: %v", err)
		messageBox("Invalid diagnostic value", err.Error())
		return
	}
	go func() {
		if !driverStackReady() {
			if err := installDrivers(); err != nil {
				appendLog("ERROR: %v", err)
				setStatus("Driver error")
				appendLog("Driver error: %v", err)
				return
			}
		}
		usbip := findUSBIP()
		if usbip == "" {
			err := errors.New("usbip.exe was not found. The drivers are installed, but attaching the device requires the USB/IP client. Place usbip.exe next to the EXE or install a compatible USB/IP client.")
			appendLog("ERROR: %v", err)
			setStatus("usbip.exe fehlt")
			appendLog("USB/IP client missing: %v", err)
			return
		}
		appendLog("USB/IP-Client: %s", usbip)
		setStatus("Cleaning up the previous connection...")
		detachAll(usbip)
		stopServer()
		baseline := monitorCount()
		appendLog("Active monitors before attach: %d", baseline)
		if err := startServer(); err != nil {
			appendLog("Server error: %v", err)
			setStatus("Server error")
			return
		}
		time.Sleep(500 * time.Millisecond)
		code, out := runCommand(15*time.Second, usbip, "--tcp-port", "3240", "list", "-r", "127.0.0.1")
		appendLog("DEVLIST ExitCode=%d\r\n%s", code, out)
		if code != 0 || !strings.Contains(out, "1-1") {
			setStatus("DEVLIST failed")
			return
		}
		setStatus("Attaching USB graphics device...")
		code, out = runCommand(30*time.Second, usbip, "--tcp-port", "3240", "attach", "-r", "127.0.0.1", "-b", "1-1", "--once")
		appendLog("ATTACH ExitCode=%d\r\n%s", code, out)
		time.Sleep(time.Second)
		_, ports := runCommand(10*time.Second, usbip, "port")
		appendLog("%s", ports)
		if !strings.Contains(strings.ToLower(ports), "17e9") && !strings.Contains(ports, "1-1") {
			setStatus("Attach failed")
			return
		}
		root := os.Getenv("SystemRoot")
		if root == "" {
			root = `C:\Windows`
		}
		pnputil := filepath.Join(root, "System32", "pnputil.exe")
		_, _ = runCommand(30*time.Second, pnputil, "/scan-devices")
		setStatus("Adapter connected - waiting for monitor")
		appendLog("Attach confirmed. Stable DisplayLink path active: FF/00/00 + Bulk-OUT endpoint 0x01.")
		refreshDisplayListAsync()
		if monitorStop != nil {
			closeSafe(monitorStop)
		}
		monitorStop = make(chan struct{})
		stop := monitorStop
		go func() {
			ticker := time.NewTicker(2 * time.Second)
			defer ticker.Stop()
			elapsed := 0
			for {
				select {
				case <-stop:
					return
				case <-ticker.C:
					elapsed += 2
					n := monitorCount()
					if n > baseline {
						appendLog("MONITOR DETECTED: %d -> %d", baseline, n)
						setStatus("Display added")
						refreshDisplayListAsync()
						displaySwitch := filepath.Join(root, "System32", "DisplaySwitch.exe")
						_, _ = runCommand(10*time.Second, displaySwitch, "/extend")
						return
					}
					if elapsed == 10 || elapsed == 30 || elapsed == 60 || elapsed == 90 {
						appendLog("Waiting for DisplayLink monitor: %d seconds.", elapsed)
						refreshDisplayListAsync()
					}
				}
			}
		}()
	}()
}

func setWorkState(running bool) bool {
	workMu.Lock()
	defer workMu.Unlock()
	if running && workRunning {
		return false
	}
	workRunning = running
	return true
}

func beginDeferredInitialization() {
	setStatus("Initializing...")
	go func() {
		err := ensurePayload()
		workMu.Lock()
		if err != nil {
			payloadInitErr = err.Error()
			payloadReady = false
		} else {
			payloadInitErr = ""
			payloadReady = true
		}
		workMu.Unlock()
		procPostMessage.Call(mainWnd, WM_APP_INIT_DONE, 0, 0)
	}()
}

func isPayloadReady() bool {
	workMu.Lock()
	defer workMu.Unlock()
	return payloadReady
}

func runWorker(label string, fn func() error) {
	if !setWorkState(true) {
		appendLog("Another operation is already running.")
		setStatus("Busy")
		return
	}
	setStatus(label)
	appendLog("%s", label)
	go func() {
		err := fn()
		workMu.Lock()
		if err != nil {
			workError = err.Error()
			workResult = ""
		} else {
			workResult = label + " completed."
			workError = ""
		}
		workRunning = false
		workMu.Unlock()

		if err != nil {
			procPostMessage.Call(mainWnd, WM_APP_WORK_ERROR, 0, 0)
		} else {
			procPostMessage.Call(mainWnd, WM_APP_WORK_DONE, 0, 0)
		}
	}()
}

func installDriversFromGUI() {
	if !isPayloadReady() {
		setStatus("Initialization is still running...")
		appendLog("Driver installation requested before initialization completed.")
		return
	}
	if !isAdmin() {
		setStatus("Administrator approval is required...")
		appendLog("Requesting UAC elevation for driver installation.")
		requestElevationAsync("install")
		return
	}
	runWorker("Installing drivers...", func() error {
		return installDrivers()
	})
}

func stopEverything() {
	runWorker("Stopping and detaching...", func() error {
		stopEverythingBlocking()
		return nil
	})
}

func stopEverythingBlocking() {

	setStatus("Stopping / detaching...")
	if monitorStop != nil {
		closeSafe(monitorStop)
		monitorStop = nil
	}
	usbip := findUSBIP()
	detachAll(usbip)
	stopServer()
	appendLog("Stop / detach completed.")
	setStatus("Stopped")
}

func closeSafe(ch chan struct{}) { defer func() { _ = recover() }(); close(ch) }

// ---- Native USB/IP DL-165 server ----

var deviceDesc = []byte{18, 1, 0, 2, 0, 0, 0, 64, 0xE9, 0x17, 0x51, 0, 0, 1, 1, 2, 3, 1}
var interfaceDesc = []byte{9, 4, 0, 0, 1, 0xFF, 0, 0, 0}
var endpointOutDesc = []byte{7, 5, 1, 2, 0, 2, 0}
var vendorDesc = func() []byte {
	b := make([]byte, 12)
	b[0] = 12
	b[1] = 0x5F
	b[2] = 1
	b[3] = 0
	b[4] = 10
	binary.LittleEndian.PutUint16(b[5:7], 0x0200)
	b[7] = 4
	binary.LittleEndian.PutUint32(b[8:12], 2080000)
	return b
}()
var configDesc = func() []byte {
	total := 9 + len(interfaceDesc) + len(vendorDesc) + len(endpointOutDesc)
	b := []byte{9, 2, byte(total), byte(total >> 8), 1, 1, 0, 0x80, 50}
	b = append(b, interfaceDesc...)
	b = append(b, vendorDesc...)
	b = append(b, endpointOutDesc...)
	return b
}()
var edid = makeEDID()
var stringDescs = map[byte][]byte{0: {4, 3, 9, 4}, 1: usbString("DisplayLink"), 2: usbString("USB VGA Adaptor"), 3: usbString("STAGE4-DL165-0001")}

func usbString(s string) []byte {
	u, _ := syscall.UTF16FromString(s)
	if len(u) > 0 {
		u = u[:len(u)-1]
	}
	b := make([]byte, 2+len(u)*2)
	b[0] = byte(len(b))
	b[1] = 3
	for i, v := range u {
		binary.LittleEndian.PutUint16(b[2+i*2:], v)
	}
	return b
}

func makeEDID() []byte {
	// Keep the proven 128-byte EDID path used by the working laptop build.
	// Multiple Windows-selectable PC modes are advertised through Established
	// Timings and all eight Standard Timing slots. 1920x1080@60 remains the
	// preferred detailed timing.
	e := make([]byte, 128)
	copy(e, []byte{0x00, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x00})

	// Manufacturer/product/serial.
	e[8] = 0x5a
	e[9] = 0x63
	e[10] = 0x34
	e[11] = 0x12
	binary.LittleEndian.PutUint32(e[12:16], 1)

	e[16] = 1  // week
	e[17] = 36 // year = 2026
	e[18] = 1
	e[19] = 4 // EDID 1.4

	e[20] = 0x80 // digital input
	e[21] = 52   // nominal width cm
	e[22] = 29   // nominal height cm
	e[23] = 0x78
	e[24] = 0x0a

	// Established timings:
	// 640x480@60 and 800x600@60.
	e[35] = 0x21
	// 1024x768@60.
	e[36] = 0x08
	e[37] = 0x00

	// Eight Standard Timing Identification entries.
	// Byte 1 = horizontal/8 - 31.
	// Byte 2 high bits = aspect ratio, low six bits = refresh - 60.
	standard := [][2]byte{
		{0xb3, 0x00}, // 1680x1050 @60, 16:10
		{0xa9, 0xc0}, // 1600x900  @60, 16:9
		{0x95, 0x00}, // 1440x900  @60, 16:10
		{0x8b, 0xc0}, // 1360x768  @60, 16:9
		{0x81, 0x80}, // 1280x1024 @60, 5:4
		{0x81, 0xc0}, // 1280x720  @60, 16:9
		{0x61, 0x40}, // 1024x768  @60, 4:3
		{0x45, 0x40}, // 800x600   @60, 4:3
	}
	for i, st := range standard {
		e[38+i*2] = st[0]
		e[39+i*2] = st[1]
	}

	// Preferred detailed timing: 1920x1080 @ 60 Hz, 148.5 MHz.
	dt, _ := hex.DecodeString("023a801871382d40582c4500132b2100001e")
	copy(e[54:72], dt)

	desc := func(tag byte, text string) []byte {
		b := make([]byte, 18)
		b[3] = tag
		copy(b[5:], []byte(fmt.Sprintf("%-13.13s", text)))
		return b
	}
	copy(e[72:90], desc(0xfc, "Virtual 1080p"))
	copy(e[90:108], desc(0xff, "VDISP-DL165"))

	// Monitor range: 50-75 Hz vertical, 30-83 kHz horizontal,
	// max pixel clock 170 MHz. This covers every advertised mode above.
	copy(e[108:126], []byte{
		0x00, 0x00, 0x00, 0xfd, 0x00,
		50, 75, 30, 83, 17,
		0x00, 0x0a, 0x20, 0x20, 0x20, 0x20, 0x20, 0x20,
	})

	// No extension block is advertised. The proven DisplayLink 0x10A1
	// compatibility handler remains active and safely returns zero beyond
	// byte 127 if Windows probes the secondary EDID bank.
	e[126] = 0

	sum := 0
	for i := 0; i < 127; i++ {
		sum += int(e[i])
	}
	e[127] = byte((-sum) & 0xff)
	return e
}

func padBytes(in []byte, n int) []byte { b := make([]byte, n); copy(b, in); return b }
func deviceBaseRecord() []byte {
	b := bytes.NewBuffer(nil)
	b.Write(padBytes([]byte("/sys/devices/virtual/usbip/1-1"), 256))
	b.Write(padBytes([]byte("1-1"), 32))
	_ = binary.Write(b, binary.BigEndian, uint32(1))
	_ = binary.Write(b, binary.BigEndian, uint32(1))
	_ = binary.Write(b, binary.BigEndian, uint32(3))
	_ = binary.Write(b, binary.BigEndian, uint16(0x17e9))
	_ = binary.Write(b, binary.BigEndian, uint16(0x0051))
	_ = binary.Write(b, binary.BigEndian, uint16(0x0100))
	b.Write([]byte{0, 0, 0, 1, 1, 1})
	return b.Bytes()
}
func devlistRecord() []byte { b := deviceBaseRecord(); return append(b, []byte{0xff, 0, 0, 0}...) }

type sessionState struct {
	c005Seen      bool
	bulkSeen      bool
	c005Count     uint32
	followupCount uint32

	channelKey       [16]byte
	channelKeyValid  bool
	channelActive    bool
	channelAckCount  uint32
	channelEpoch     uint32
	bulkPacketCount  uint32
	bulkCaptureBytes int
	extendedEDIDSeen bool
}

func startServer() error {
	serverMu.Lock()
	defer serverMu.Unlock()
	if serverListener != nil {
		return nil
	}
	ln, err := net.Listen("tcp", "0.0.0.0:3240")
	if err != nil {
		return err
	}
	serverListener = ln
	serverStop = make(chan struct{})
	c5, c6, c13 := diagnosticReplies()
	appendLog("Native USB/IP server started: 0.0.0.0:3240; C0/05=%x C0/06=%x C0/13=%x", c5, c6, c13)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				select {
				case <-serverStop:
					return
				default:
					appendLog("Accept error: %v", err)
					return
				}
			}
			go handleClient(c)
		}
	}()
	return nil
}

func stopServer() {
	serverMu.Lock()
	defer serverMu.Unlock()
	if serverListener != nil {
		if serverStop != nil {
			closeSafe(serverStop)
		}
		_ = serverListener.Close()
		serverListener = nil
		appendLog("USB/IP server stopped.")
	}
}

func handleClient(c net.Conn) {
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	common := make([]byte, 8)
	if _, err := io.ReadFull(c, common); err != nil {
		return
	}
	version := binary.BigEndian.Uint16(common[0:2])
	code := binary.BigEndian.Uint16(common[2:4])
	if version != 0x0111 && version != 0x0106 && version != 0x0100 {
		version = usbipVersion
	}
	switch code {
	case opReqDevlist:
		b := bytes.NewBuffer(nil)
		_ = binary.Write(b, binary.BigEndian, version)
		_ = binary.Write(b, binary.BigEndian, opRepDevlist)
		_ = binary.Write(b, binary.BigEndian, uint32(0))
		_ = binary.Write(b, binary.BigEndian, uint32(1))
		b.Write(devlistRecord())
		_, _ = c.Write(b.Bytes())
		appendLog("DEVLIST reply: 1-1, FF/00/00, Bulk-OUT 0x01")
	case opReqImport:
		bus := make([]byte, 32)
		if _, err := io.ReadFull(c, bus); err != nil {
			return
		}
		busid := strings.TrimRight(string(bus), "\x00")
		b := bytes.NewBuffer(nil)
		_ = binary.Write(b, binary.BigEndian, version)
		_ = binary.Write(b, binary.BigEndian, opRepImport)
		if busid != "1-1" {
			_ = binary.Write(b, binary.BigEndian, uint32(1))
			_, _ = c.Write(b.Bytes())
			return
		}
		_ = binary.Write(b, binary.BigEndian, uint32(0))
		b.Write(deviceBaseRecord())
		_, _ = c.Write(b.Bytes())
		appendLog("IMPORT accepted: %s", busid)
		_ = c.SetReadDeadline(time.Time{})
		urbLoop(c)
	}
}

func urbLoop(c net.Conn) {
	st := &sessionState{}
	for {
		base := make([]byte, 20)
		if _, err := io.ReadFull(c, base); err != nil {
			return
		}
		cmd := binary.BigEndian.Uint32(base[0:4])
		seq := binary.BigEndian.Uint32(base[4:8])
		devid := binary.BigEndian.Uint32(base[8:12])
		direction := binary.BigEndian.Uint32(base[12:16])
		ep := binary.BigEndian.Uint32(base[16:20])
		if cmd == usbipCmdSubmit {
			body := make([]byte, 28)
			if _, err := io.ReadFull(c, body); err != nil {
				return
			}
			buflen := int(int32(binary.BigEndian.Uint32(body[4:8])))
			setup := body[20:28]
			var out []byte
			if direction == 0 && buflen > 0 {
				out = make([]byte, buflen)
				if _, err := io.ReadFull(c, out); err != nil {
					return
				}
			}
			if ep == 0 {
				status, data := handleControl(setup, out, st)
				sendRetSubmit(c, seq, devid, direction, ep, status, len(data), data)
			} else if ep == 1 && direction == 0 {
				st.bulkPacketCount++
				if st.c005Seen && !st.bulkSeen {
					appendLog("========== FIRST BULK OUT AFTER C0/05: seq=%d bytes=%d ==========", seq, len(out))
					appendLog("DISPLAYLINK BULK DECODE: %s", decodeDisplayLinkBulk(out))
					setStatus("FIRST BULK OUT RECEIVED")
					st.bulkSeen = true
				} else if len(out) <= 256 || st.bulkPacketCount <= 8 || st.bulkPacketCount%64 == 0 {
					appendLog("BULK OUT: seq=%d bytes=%d packet=%d", seq, len(out), st.bulkPacketCount)
					if len(out) <= 256 || st.bulkPacketCount <= 3 {
						appendLog("DISPLAYLINK BULK DECODE: %s", decodeDisplayLinkBulk(out))
					}
				}
				if st.bulkCaptureBytes < 1024*1024 {
					rec := append(u32le(seq), append(u32le(uint32(len(out))), out...)...)
					remain := 1024*1024 - st.bulkCaptureBytes
					if len(rec) > remain {
						rec = rec[:remain]
					}
					saveBinary("bulk-out.bin", rec)
					st.bulkCaptureBytes += len(rec)
				}
				sendRetSubmit(c, seq, devid, direction, ep, 0, len(out), nil)
			} else {
				appendLog("STALL Endpoint dir=%d ep=%d", direction, ep)
				sendRetSubmit(c, seq, devid, direction, ep, -32, 0, nil)
			}
		} else if cmd == usbipCmdUnlink {
			body := make([]byte, 28)
			if _, err := io.ReadFull(c, body); err != nil {
				return
			}
			hdr := make([]byte, 48)
			binary.BigEndian.PutUint32(hdr[0:4], usbipRetUnlink)
			binary.BigEndian.PutUint32(hdr[4:8], seq)
			binary.BigEndian.PutUint32(hdr[8:12], devid)
			binary.BigEndian.PutUint32(hdr[12:16], direction)
			binary.BigEndian.PutUint32(hdr[16:20], ep)
			binary.BigEndian.PutUint32(hdr[20:24], uint32(^uint32(103)))
			_, _ = c.Write(hdr)
		} else {
			return
		}
	}
}

func u32le(v uint32) []byte { b := make([]byte, 4); binary.LittleEndian.PutUint32(b, v); return b }

func handleControl(setup, out []byte, st *sessionState) (int32, []byte) {
	if len(setup) < 8 {
		return -32, nil
	}
	bm := setup[0]
	req := setup[1]
	value := binary.LittleEndian.Uint16(setup[2:4])
	index := binary.LittleEndian.Uint16(setup[4:6])
	length := binary.LittleEndian.Uint16(setup[6:8])
	in := (bm & 0x80) != 0
	typ := bm & 0x60
	appendLog("CTRL bm=%02x req=%02x value=%04x index=%04x len=%d out=%x", bm, req, value, index, length, out)
	if st.c005Seen {
		st.followupCount++
		appendLog("AFTER C0/05 #%d -> bm=%02x req=%02x value=%04x index=%04x len=%d", st.followupCount, bm, req, value, index, length)
	}
	if typ == 0 {
		if in && req == 6 {
			dtype := byte(value >> 8)
			dindex := byte(value)
			var data []byte
			switch dtype {
			case 1:
				data = deviceDesc
			case 2:
				data = configDesc
			case 3:
				data = stringDescs[dindex]
			case 0x5f:
				data = vendorDesc
			}
			return 0, limit(data, int(length))
		}
		if in && req == 0 {
			return 0, limit([]byte{0, 0}, int(length))
		}
		if in && req == 8 {
			return 0, limit([]byte{1}, int(length))
		}
		if in && req == 10 {
			return 0, limit([]byte{0}, int(length))
		}
		if !in && (req == 1 || req == 3 || req == 5 || req == 9 || req == 11) {
			return 0, nil
		}
		return -32, nil
	}
	if typ == 0x40 {
		saveVendor(bm, req, value, index, length, out)
		if in && req == 0x05 && value == 0 && index == 2 && length == 4 {
			st.c005Seen = true
			st.c005Count++
			st.followupCount = 0

			// dlidusb4.dll 11.5.6380.0 computes this checksum over the
			// DisplayLink 0x5F vendor descriptor starting at byte 2 and
			// compares the returned DWORD from C0/05 against it.
			crc := displayLinkDescriptorChecksum(vendorDesc[2:])
			reply := [4]byte{}
			binary.LittleEndian.PutUint32(reply[:], crc)
			appendLog("C0/05 WINDOWS CRC attempt=%d descriptorCRC=%08x reply=%x", st.c005Count, crc, reply)
			return 0, reply[:]
		}
		if in && req == 0x06 && value == 0 && index == 0 && length == 4 {
			_, reply, _ := diagnosticReplies()
			v := binary.LittleEndian.Uint32(reply[:])
			appendLog("C0/06 ACTIVE PROFILE reply=%x value=%08x top=%08x mid=%08x bit0=%d",
				reply, v, v&0xc0000000, v&0x30000000, v&1)
			return 0, reply[:]
		}
		if in && req == 0x13 && value == 0xffff && index == 0xffff && length == 4 {
			_, _, reply := diagnosticReplies()
			phase := "pre-bulk"
			if st.bulkSeen {
				diagMu.Lock()
				reply = [4]byte{0x00, 0x00, 0x00, 0x00}
				diagMu.Unlock()
				phase = "post-bulk"
			}
			appendLog("C0/13 DEEP PROFILE phase=%s reply=%x ackCount=%d epoch=%d",
				phase, reply, st.channelAckCount, st.channelEpoch)
			return 0, reply[:]
		}
		if in && req == 0x02 && (index == 0x00a1 || index == 0x10a1) && length >= 1 {
			base := int(value >> 8)
			bank := 0
			if index == 0x10a1 {
				bank = 1
				if !st.extendedEDIDSeen {
					st.extendedEDIDSeen = true
					appendLog("========== FIRST EXTENDED EDID BANK READ (10A1) ==========")
				}
			}

			// Windows DisplayLink uses the upper byte of wValue as the byte offset.
			// 0x00A1 addresses EDID block 0, 0x10A1 addresses the next 128-byte bank.
			absolute := bank*128 + base

			reply := make([]byte, int(length))
			reply[0] = 0 // DisplayLink status byte
			for i := 1; i < len(reply); i++ {
				edidOff := absolute + (i - 1)
				if edidOff >= 0 && edidOff < len(edid) {
					reply[i] = edid[edidOff]
				} else {
					// Reading beyond our advertised EDID returns zero data with success.
					// This is safer than stalling the vendor request.
					reply[i] = 0
				}
			}

			appendLog("C0/02 EDID bank=%d index=%04x offset=%d absolute=%d len=%d status=00 data=%x",
				bank, index, base, absolute, length, reply)
			return 0, reply
		}
		if !in && req == 0x12 && value == 0 && index == 0 {
			key := strings.ToLower(hex.EncodeToString(out))
			if len(out) == 16 {
				copy(st.channelKey[:], out)
				st.channelKeyValid = true
				st.channelActive = true
				st.channelAckCount = 0
				st.channelEpoch++
			}
			observed := "473d1697c6fe60155e881ca7dcb76ff2"
			linuxKey := "57cddca71c885e1560fec697163d47f2"
			if key == observed {
				appendLog("40/12 WINDOWS DEFAULT CHANNEL KEY accepted: %s epoch=%d", key, st.channelEpoch)
			} else if key == linuxKey {
				appendLog("40/12 LINUX STANDARD CHANNEL KEY accepted: %s epoch=%d", key, st.channelEpoch)
			} else {
				appendLog("40/12 CHANNEL KEY accepted: %s epoch=%d", key, st.channelEpoch)
			}
			return 0, nil
		}
		if !in && req == 0x14 && value == 0 && index == 0 && length == 0 {
			st.channelAckCount++
			appendLog("40/14 CHANNEL ACK #%d active=%v epoch=%d", st.channelAckCount, st.channelActive, st.channelEpoch)
			// Keep the channel active; C0/13 transitions to zero after two ACKs.
			return 0, nil
		}
		if !in {
			return 0, nil
		}
		return -32, nil
	}
	return -32, nil
}

// displayLinkDescriptorChecksum reproduces the exact bit loop used by
// dlidusb4.dll 11.5.6380.0 when validating the 0x5F vendor descriptor.
func displayLinkDescriptorChecksum(b []byte) uint32 {
	var acc uint32
	for _, v := range b {
		for bit := uint(0); bit < 8; bit++ {
			x := (uint32(v) >> bit) ^ acc
			x &= 1
			if x != 0 {
				x = 0x101e
			} else {
				x = 0
			}
			acc ^= x
			acc >>= 1
		}
	}
	return acc
}

func limit(b []byte, n int) []byte {
	if n < 0 {
		return nil
	}
	if len(b) > n {
		return b[:n]
	}
	return b
}
func sendRetSubmit(c net.Conn, seq, devid, direction, ep uint32, status int32, actual int, data []byte) {
	hdr := make([]byte, 48)
	binary.BigEndian.PutUint32(hdr[0:4], usbipRetSubmit)
	binary.BigEndian.PutUint32(hdr[4:8], seq)
	binary.BigEndian.PutUint32(hdr[8:12], devid)
	binary.BigEndian.PutUint32(hdr[12:16], direction)
	binary.BigEndian.PutUint32(hdr[16:20], ep)
	binary.BigEndian.PutUint32(hdr[20:24], uint32(status))
	binary.BigEndian.PutUint32(hdr[24:28], uint32(actual))
	_, _ = c.Write(append(hdr, data...))
}

func decodeDisplayLinkBulk(data []byte) string {
	if len(data) == 0 {
		return "empty"
	}
	max := len(data)
	if max > 96 {
		max = 96
	}
	head := hex.EncodeToString(data[:max])

	var parts []string
	for i := 0; i+1 < len(data) && i < 512; {
		if data[i] != 0xaf {
			i++
			continue
		}
		cmd := data[i+1]
		switch cmd {
		case 0x20:
			if i+3 < len(data) {
				reg := data[i+2]
				val := data[i+3]
				parts = append(parts, fmt.Sprintf("WRREG[%02x]=%02x", reg, val))
				i += 4
				continue
			}
		case 0x60, 0x61, 0x62, 0x63, 0x68, 0x69, 0x6a, 0x6b:
			parts = append(parts, fmt.Sprintf("FB-CMD=%02x@%d", cmd, i))
			// Variable-length framebuffer command. Do not guess its size here.
			i += 2
			continue
		default:
			parts = append(parts, fmt.Sprintf("AF-%02x@%d", cmd, i))
			i += 2
			continue
		}
	}
	if len(parts) > 24 {
		parts = parts[:24]
	}
	if len(parts) == 0 {
		return "head=" + head
	}
	return "head=" + head + " decoded=" + strings.Join(parts, ",")
}

func saveBinary(name string, data []byte) {
	if payloadRoot == "" {
		return
	}
	f, err := os.OpenFile(filepath.Join(payloadRoot, "logs", name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err == nil {
		_, _ = f.Write(data)
		_ = f.Close()
	}
}
func saveVendor(bm, req byte, value, index, length uint16, out []byte) {
	b := bytes.NewBuffer(nil)
	_ = binary.Write(b, binary.LittleEndian, uint64(time.Now().UnixNano()))
	b.WriteByte(bm)
	b.WriteByte(req)
	_ = binary.Write(b, binary.LittleEndian, value)
	_ = binary.Write(b, binary.LittleEndian, index)
	_ = binary.Write(b, binary.LittleEndian, length)
	_ = binary.Write(b, binary.LittleEndian, uint32(len(out)))
	b.Write(out)
	saveBinary("vendor-control.bin", b.Bytes())
}

func applyIconToWindow(hwnd uintptr) {
	if hwnd == 0 || payloadRoot == "" {
		return
	}
	iconPath := filepath.Join(payloadRoot, "VirtualDisplay.ico")
	big, _, _ := procLoadImage.Call(0, uintptr(unsafe.Pointer(utf16Ptr(iconPath))), IMAGE_ICON, 32, 32, LR_LOADFROMFILE)
	small, _, _ := procLoadImage.Call(0, uintptr(unsafe.Pointer(utf16Ptr(iconPath))), IMAGE_ICON, 16, 16, LR_LOADFROMFILE)
	if big != 0 {
		procSendMessage.Call(hwnd, WM_SETICON, ICON_BIG, big)
	}
	if small != 0 {
		procSendMessage.Call(hwnd, WM_SETICON, ICON_SMALL, small)
	}
}

func applyWindowIcon() {
	applyIconToWindow(mainWnd)
	appendLog("Window icon applied from embedded payload.")
}

func fastDetachOnExit() {
	usbip := findUSBIP()
	if usbip == "" {
		return
	}
	cmd := exec.Command(usbip, "attach", "--stop-all")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Start()
}

// ---- Win32 GUI ----

func createControl(class, text string, style uint32, x, y, w, h int32, id int) uintptr {
	hinst, _, _ := procGetModuleHandle.Call(0)
	hwnd, _, _ := procCreateWindowEx.Call(0, uintptr(unsafe.Pointer(utf16Ptr(class))), uintptr(unsafe.Pointer(utf16Ptr(text))), uintptr(style), uintptr(x), uintptr(y), uintptr(w), uintptr(h), mainWnd, uintptr(id), hinst, 0)
	font, _, _ := procGetStockObject.Call(DEFAULT_GUI_FONT)
	procSendMessage.Call(hwnd, WM_SETFONT, font, 1)
	return hwnd
}

func wndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case WM_CREATE:
		mainWnd = hwnd

		createControl("STATIC", "Displays (select one to preview)", WS_CHILD|WS_VISIBLE, 18, 18, 420, 24, 0)
		displayListWnd = createControl("LISTBOX", "", WS_CHILD|WS_VISIBLE|WS_BORDER|WS_VSCROLL|LBS_NOTIFY, 18, 46, 510, 208, idDisplayList)

		createControl("BUTTON", "Add display", WS_CHILD|WS_VISIBLE|BS_PUSHBUTTON, 18, 272, 120, 38, idAdd)
		createControl("BUTTON", "Remove display", WS_CHILD|WS_VISIBLE|BS_PUSHBUTTON, 148, 272, 120, 38, idRemove)
		createControl("BUTTON", "Show virtual display", WS_CHILD|WS_VISIBLE|BS_PUSHBUTTON, 278, 272, 150, 38, idPreview)
		createControl("BUTTON", "Show log", WS_CHILD|WS_VISIBLE|BS_PUSHBUTTON, 438, 272, 90, 38, idShowLog)

		statusWnd = createControl("STATIC", "Initializing...", WS_CHILD|WS_VISIBLE, 18, 326, 510, 24, 0)

		appendLog("GUI started. PC Stable NoFreeze build; async UI, deadlock-free preview selection, stable DisplayLink path.")
		startupTrace("PC Stable Preview GUI created. Admin=%v AutoAction=%s", isAdmin(), autoAction)
		procPostMessage.Call(hwnd, WM_APP_DEFERRED_INIT, 0, 0)
		return 0

	case WM_COMMAND:
		id := loword(wParam)
		code := hiword(wParam)
		if id == idDisplayList && code == LBN_SELCHANGE {
			r, _, _ := procSendMessage.Call(displayListWnd, LB_GETCURSEL, 0, 0)
			uiMu.Lock()
			if r == LB_ERR {
				selectedDisplay = -1
			} else {
				selectedDisplay = int(r)
			}
			uiMu.Unlock()
			return 0
		}
		switch id {
		case idAdd:
			startMonitor()
		case idRemove:
			stopEverything()
			refreshDisplayListAsync()
		case idPreview:
			showVirtualDisplay()
		case idShowLog:
			openLogs()
		}
		return 0

	case WM_APP_DEFERRED_INIT:
		beginDeferredInitialization()
		return 0

	case WM_APP_INIT_DONE:
		workMu.Lock()
		errText := payloadInitErr
		ready := payloadReady
		workMu.Unlock()
		if !ready {
			appendLog("Startup initialization failed: %s", errText)
			setStatus("Initialization failed")
			messageBox("VirtualDisplays", "Startup initialization failed:\r\n\r\n"+errText)
			return 0
		}
		appendLog("Startup initialization completed. Payload: %s", payloadRoot)
		applyWindowIcon()
		refreshDisplayListAsync()
		if autoAction != "" {
			procPostMessage.Call(mainWnd, WM_APP_AUTOSTART, 0, 0)
		} else {
			automaticDriverCheck()
		}
		return 0

	case WM_APP_REFRESH_LIST:
		refreshDisplayListUI()
		return 0

	case WM_APP_DRIVER_CHECK:
		// automaticDriverCheck already performed the potentially slow service
		// queries on a worker. Never run sc.exe synchronously on the UI thread.
		if !isAdmin() {
			setStatus("Driver setup requires administrator approval...")
			appendLog("Automatically requesting UAC for USB/IP driver installation/repair.")
			requestElevationAsync("install")
			return 0
		}
		installDriversFromGUI()
		return 0

	case WM_APP_ELEVATION_DONE:
		uiMu.Lock()
		action := elevationAction
		ok := elevationOK
		elevationAction = ""
		elevationOK = false
		uiMu.Unlock()
		if ok {
			appendLog("Elevated process started for action: %s", action)
			procDestroyWindow.Call(mainWnd)
		} else {
			appendLog("Elevation cancelled or failed for action: %s", action)
			setStatus("Ready")
		}
		return 0

	case WM_APP_UI_FLUSH:
		flushUI()
		return 0

	case WM_APP_WORK_DONE:
		workMu.Lock()
		msg := workResult
		workMu.Unlock()
		if msg != "" {
			appendLog("%s", msg)
		}
		setStatus("Ready")
		refreshDisplayListAsync()
		return 0

	case WM_APP_WORK_ERROR:
		workMu.Lock()
		msg := workError
		workMu.Unlock()
		if msg == "" {
			msg = "Unknown operation error."
		}
		appendLog("ERROR: %s", msg)
		setStatus("Error")
		messageBox("VirtualDisplays", msg)
		return 0

	case WM_APP_AUTOSTART:
		action := autoAction
		autoAction = ""
		if action == "start" {
			setStatus("Elevated - adding display...")
			startMonitor()
		} else if action == "install" {
			setStatus("Elevated - installing drivers...")
			installDriversFromGUI()
		}
		return 0

	case WM_CLOSE:
		if previewWnd != 0 {
			stopPreviewWorker()
			procDestroyWindow.Call(previewWnd)
			previewWnd = 0
		}
		if monitorStop != nil {
			closeSafe(monitorStop)
			monitorStop = nil
		}
		fastDetachOnExit()
		stopServer()
		procDestroyWindow.Call(hwnd)
		return 0

	case WM_DESTROY:
		procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProc.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func runGUI() error {
	hinst, _, _ := procGetModuleHandle.Call(0)
	className := utf16Ptr("VirtualDisplaysWindow")
	cursor, _, _ := procLoadCursor.Call(0, 32512)
	wc := WNDCLASSEX{
		CbSize:        uint32(unsafe.Sizeof(WNDCLASSEX{})),
		LpfnWndProc:   syscall.NewCallback(wndProc),
		HInstance:     hinst,
		HCursor:       cursor,
		HbrBackground: COLOR_WINDOW + 1,
		LpszClassName: className,
	}
	if r, _, e := procRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		return fmt.Errorf("RegisterClassEx: %v", e)
	}
	hwnd, _, e := procCreateWindowEx.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(utf16Ptr(appTitle))),
		WS_OVERLAPPEDWINDOW|WS_VISIBLE,
		CW_USEDEFAULT, CW_USEDEFAULT, 570, 415,
		0, 0, hinst, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowEx: %v", e)
	}
	mainWnd = hwnd
	procShowWindow.Call(hwnd, SW_SHOW)
	procUpdateWindow.Call(hwnd)

	var m MSG
	for {
		r, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
	return nil
}

func main() {
	log.SetFlags(0)
	startupLogPath = filepath.Join(os.TempDir(), "VirtualDisplays-startup.log")
	startupTrace("Process started. PID=%d Args=%q Admin=%v", os.Getpid(), os.Args, isAdmin())
	defer func() {
		if r := recover(); r != nil {
			startupTrace("PANIC: %v\r\n%s", r, debug.Stack())
			messageBox("VirtualDisplays crash", fmt.Sprintf("The application encountered an unexpected error.\r\n\r\n%v\r\n\r\nStartup log:\r\n%s", r, startupLogPath))
		}
		if logFile != nil {
			_ = logFile.Close()
		}
	}()
	for _, arg := range os.Args[1:] {
		switch strings.ToLower(arg) {
		case "--auto-start":
			autoAction = "start"
		case "--auto-install":
			autoAction = "install"
		}
	}
	if err := runGUI(); err != nil {
		startupTrace("runGUI failed: %v", err)
		messageBox("Startup error", fmt.Sprintf("%v\r\n\r\nStartup log:\r\n%s", err, startupLogPath))
	}
	startupTrace("Process exiting normally.")
}
