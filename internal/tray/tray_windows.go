//go:build windows

package tray

import (
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmApp            = 0x8000
	wmTrayCallback   = wmApp + 1
	wmTrayUpdate     = wmApp + 2
	wmTrayToast      = wmApp + 3
	wmTrayQuit       = wmApp + 4
	wmDestroy        = 0x0002
	wmCommand        = 0x0111
	wmLButtonDblClk  = 0x0203
	wmRButtonUp      = 0x0205
	ninBalloonClick  = 0x0405 // NIN_BALLOONUSERCLICK (clicked native Win11 toast!)

	nimAdd        = 0x00000000
	nimModify     = 0x00000001
	nimDelete     = 0x00000002
	nimSetVersion = 0x00000004

	nifMessage  = 0x00000001
	nifIcon     = 0x00000002
	nifTip      = 0x00000004
	nifInfo     = 0x00000010
	nifRealtime = 0x00000040

	niifInfo      = 0x00000001
	niifWarning   = 0x00000002
	niifUser      = 0x00000004
	niifLargeIcon = 0x00000020

	mfString    = 0x00000000
	mfChecked   = 0x00000008
	mfSeparator = 0x00000800
	mfByCommand = 0x00000000

	tpmRightButton = 0x0002
	tpmBottomAlign = 0x0020
	tpmReturnCmd   = 0x0100

	cmdOpenTUI         = 1001
	cmdCheckNow        = 1002
	cmdResolveAction   = 1003
	cmdTogglePause     = 1004
	cmdToggleAutostart = 1005
	cmdQuit            = 1006
)

var (
	modShell32              = windows.NewLazySystemDLL("shell32.dll")
	modKernel32             = windows.NewLazySystemDLL("kernel32.dll")
	procShellNotifyIconW    = modShell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandleW    = modKernel32.NewProc("GetModuleHandleW")
	procRegisterClassExW    = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW     = modUser32.NewProc("CreateWindowExW")
	procDestroyWindow       = modUser32.NewProc("DestroyWindow")
	procDefWindowProcW      = modUser32.NewProc("DefWindowProcW")
	procGetMessageW         = modUser32.NewProc("GetMessageW")
	procTranslateMessage    = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW    = modUser32.NewProc("DispatchMessageW")
	procPostMessageW        = modUser32.NewProc("PostMessageW")
	procPostQuitMessage     = modUser32.NewProc("PostQuitMessage")
	procCreatePopupMenu     = modUser32.NewProc("CreatePopupMenu")
	procDestroyMenu         = modUser32.NewProc("DestroyMenu")
	procAppendMenuW         = modUser32.NewProc("AppendMenuW")
	procSetMenuDefaultItem  = modUser32.NewProc("SetMenuDefaultItem")
	procTrackPopupMenu      = modUser32.NewProc("TrackPopupMenu")
	procSetForegroundWindow = modUser32.NewProc("SetForegroundWindow")
	procGetCursorPos        = modUser32.NewProc("GetCursorPos")
)

// Exact 64-bit Windows NOTIFYICONDATAW (976 bytes on amd64).
type notifyIconDataW struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         windows.GUID
	hBalloonIcon     uintptr
}

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type winPoint struct {
	X, Y int32
}

type winMsg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      winPoint
}

// State drives the tray icon tooltip, alert badge, and dynamic popup menu labels.
type State struct {
	Tooltip       string
	Paused        bool
	Autostart     bool
	PendingAction string // non-empty when CAPTCHA or login needs manual user completion
}

// Handlers receives user clicks from the Windows 11 System Tray icon & toasts.
type Handlers struct {
	OnOpenTUI         func()
	OnCheckNow        func()
	OnResolveAction   func()
	OnTogglePause     func()
	OnToggleAutostart func()
	OnToastClick      func()
	OnQuit            func()
}

type pendingToast struct {
	title   string
	body    string
	warning bool
}

// Controller manages a live Windows 11 System Tray icon on a dedicated Win32 message thread.
type Controller struct {
	mu           sync.Mutex
	hwnd         uintptr
	iconNormal   uintptr
	iconAlert    uintptr
	state        State
	handlers     Handlers
	toastQueue   []pendingToast
	readyCh      chan error
	doneCh       chan struct{}
	closed       bool
}

var (
	activeMu   sync.Mutex
	activeCtrl *Controller
)

// Start launches the Win32 System Tray message loop in the background and waits until
// the tray icon is added to the Windows 11 notification area.
func Start(initial State, handlers Handlers) (*Controller, error) {
	c := &Controller{
		state:    initial,
		handlers: handlers,
		readyCh:  make(chan error, 1),
		doneCh:   make(chan struct{}),
	}
	go c.runLoop()
	if err := <-c.readyCh; err != nil {
		return nil, err
	}
	return c, nil
}

// UpdateState updates the tooltip, badge icon, and menu checkmarks safely from any goroutine.
func (c *Controller) UpdateState(st State) {
	c.mu.Lock()
	c.state = st
	hwnd := c.hwnd
	closed := c.closed
	c.mu.Unlock()
	if !closed && hwnd != 0 {
		_, _, _ = procPostMessageW.Call(hwnd, wmTrayUpdate, 0, 0)
	}
}

// Notify displays a native Windows 11 Toast notification tied to the tray icon.
// Clicking the toast invokes Handlers.OnToastClick (or OnResolveAction / OnOpenTUI).
func (c *Controller) Notify(title, body string, warning bool) {
	c.mu.Lock()
	c.toastQueue = append(c.toastQueue, pendingToast{title: title, body: body, warning: warning})
	hwnd := c.hwnd
	closed := c.closed
	c.mu.Unlock()
	if !closed && hwnd != 0 {
		_, _, _ = procPostMessageW.Call(hwnd, wmTrayToast, 0, 0)
	}
}

// Stop removes the tray icon and terminates the Win32 message loop cleanly.
func (c *Controller) Stop() {
	c.mu.Lock()
	hwnd := c.hwnd
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.mu.Unlock()
	if hwnd != 0 {
		_, _, _ = procPostMessageW.Call(hwnd, wmTrayQuit, 0, 0)
	}
	<-c.doneCh
}

// Wait blocks until the tray message loop exits.
func (c *Controller) Wait() {
	<-c.doneCh
}

func (c *Controller) runLoop() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(c.doneCh)

	hInst, _, _ := procGetModuleHandleW.Call(0)
	iconNorm, err := createHICON(false)
	if err != nil {
		c.readyCh <- err
		return
	}
	iconAlert, err := createHICON(true)
	if err != nil {
		destroyHICON(iconNorm)
		c.readyCh <- err
		return
	}
	defer destroyHICON(iconNorm)
	defer destroyHICON(iconAlert)

	c.iconNormal = iconNorm
	c.iconAlert = iconAlert

	activeMu.Lock()
	activeCtrl = c
	activeMu.Unlock()
	defer func() {
		activeMu.Lock()
		if activeCtrl == c {
			activeCtrl = nil
		}
		activeMu.Unlock()
	}()

	className, _ := windows.UTF16PtrFromString("ggClaimTrayWindowClass")
	winTitle, _ := windows.UTF16PtrFromString("ggClaim Tray")

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   syscall.NewCallback(trayWndProc),
		hInstance:     hInst,
		hIcon:         iconNorm,
		hIconSm:       iconNorm,
		lpszClassName: className,
	}
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, createErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(winTitle)),
		0,
		0, 0, 0, 0,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		c.readyCh <- fmt.Errorf("CreateWindowExW: %w", createErr)
		return
	}

	c.mu.Lock()
	c.hwnd = hwnd
	c.mu.Unlock()

	if err := c.addIcon(); err != nil {
		_, _, _ = procDestroyWindow.Call(hwnd)
		c.readyCh <- err
		return
	}
	defer c.deleteIcon()

	c.readyCh <- nil

	var msg winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func (c *Controller) addIcon() error {
	c.mu.Lock()
	st := c.state
	hwnd := c.hwnd
	icon := c.iconNormal
	if st.PendingAction != "" {
		icon = c.iconAlert
	}
	c.mu.Unlock()

	nid := notifyIconDataW{
		cbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:             hwnd,
		uID:              1,
		uFlags:           nifMessage | nifIcon | nifTip,
		uCallbackMessage: wmTrayCallback,
		hIcon:            icon,
	}
	copyUTF16(nid.szTip[:], defaultTip(st.Tooltip))
	r, _, err := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	if r == 0 {
		return fmt.Errorf("Shell_NotifyIconW(NIM_ADD): %w", err)
	}
	return nil
}

func (c *Controller) applyStateUpdate() {
	c.mu.Lock()
	st := c.state
	hwnd := c.hwnd
	icon := c.iconNormal
	if st.PendingAction != "" {
		icon = c.iconAlert
	}
	c.mu.Unlock()

	nid := notifyIconDataW{
		cbSize: uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:   hwnd,
		uID:    1,
		uFlags: nifIcon | nifTip,
		hIcon:  icon,
	}
	copyUTF16(nid.szTip[:], defaultTip(st.Tooltip))
	_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func (c *Controller) flushToasts() {
	c.mu.Lock()
	queue := c.toastQueue
	c.toastQueue = nil
	hwnd := c.hwnd
	icon := c.iconNormal
	alertIcon := c.iconAlert
	c.mu.Unlock()

	for _, t := range queue {
		infoFlags := uint32(niifUser | niifLargeIcon)
		balloonIcon := icon
		if t.warning {
			balloonIcon = alertIcon
		}
		nid := notifyIconDataW{
			cbSize:       uint32(unsafe.Sizeof(notifyIconDataW{})),
			hWnd:         hwnd,
			uID:          1,
			uFlags:       nifInfo | nifRealtime,
			dwInfoFlags:  infoFlags,
			hBalloonIcon: balloonIcon,
		}
		copyUTF16(nid.szInfoTitle[:], t.title)
		copyUTF16(nid.szInfo[:], t.body)
		_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
	}
}

func (c *Controller) deleteIcon() {
	c.mu.Lock()
	hwnd := c.hwnd
	c.mu.Unlock()
	if hwnd == 0 {
		return
	}
	nid := notifyIconDataW{
		cbSize: uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:   hwnd,
		uID:    1,
	}
	_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
}

func (c *Controller) showContextMenu() {
	c.mu.Lock()
	st := c.state
	hwnd := c.hwnd
	c.mu.Unlock()

	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hMenu)

	appendItem := func(flags uint32, id uintptr, text string) {
		var ptr uintptr
		if text != "" {
			u16, _ := windows.UTF16PtrFromString(text)
			ptr = uintptr(unsafe.Pointer(u16))
		}
		_, _, _ = procAppendMenuW.Call(hMenu, uintptr(flags), id, ptr)
	}

	appendItem(mfString, cmdOpenTUI, "Open ggClaim TUI")
	appendItem(mfString, cmdCheckNow, "Check && Claim Now")
	if st.PendingAction != "" {
		appendItem(mfString, cmdResolveAction, "Resolve Action Needed (Open Launcher / Browser)")
	}
	appendItem(mfSeparator, 0, "")
	if st.Paused {
		appendItem(mfString, cmdTogglePause, "Resume Scheduler")
	} else {
		appendItem(mfString, cmdTogglePause, "Pause Scheduler")
	}
	autoFlags := uint32(mfString)
	if st.Autostart {
		autoFlags |= mfChecked
	}
	appendItem(autoFlags, cmdToggleAutostart, "Start with Windows 11")
	appendItem(mfSeparator, 0, "")
	appendItem(mfString, cmdQuit, "Quit ggClaim")

	// Bold default menu item (Open ggClaim TUI).
	_, _, _ = procSetMenuDefaultItem.Call(hMenu, cmdOpenTUI, mfByCommand)

	var pt winPoint
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWindow.Call(hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(
		hMenu,
		tpmRightButton|tpmBottomAlign|tpmReturnCmd,
		uintptr(pt.X),
		uintptr(pt.Y),
		0,
		hwnd,
		0,
	)
	if cmd != 0 {
		c.dispatchMenuCommand(uint32(cmd))
	}
}

func (c *Controller) dispatchMenuCommand(id uint32) {
	switch id {
	case cmdOpenTUI:
		if c.handlers.OnOpenTUI != nil {
			go c.handlers.OnOpenTUI()
		}
	case cmdCheckNow:
		if c.handlers.OnCheckNow != nil {
			go c.handlers.OnCheckNow()
		}
	case cmdResolveAction:
		if c.handlers.OnResolveAction != nil {
			go c.handlers.OnResolveAction()
		}
	case cmdTogglePause:
		if c.handlers.OnTogglePause != nil {
			go c.handlers.OnTogglePause()
		}
	case cmdToggleAutostart:
		if c.handlers.OnToggleAutostart != nil {
			go c.handlers.OnToggleAutostart()
		}
	case cmdQuit:
		if c.handlers.OnQuit != nil {
			go c.handlers.OnQuit()
		} else {
			_, _, _ = procPostQuitMessage.Call(0)
		}
	}
}

func trayWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	activeMu.Lock()
	c := activeCtrl
	activeMu.Unlock()

	if c != nil {
		switch msg {
		case wmTrayCallback:
			switch uint32(lParam & 0xFFFF) {
			case wmRButtonUp:
				c.showContextMenu()
				return 0
			case wmLButtonDblClk:
				if c.handlers.OnOpenTUI != nil {
					go c.handlers.OnOpenTUI()
				}
				return 0
			case ninBalloonClick:
				if c.handlers.OnToastClick != nil {
					go c.handlers.OnToastClick()
				}
				return 0
			}
		case wmTrayUpdate:
			c.applyStateUpdate()
			return 0
		case wmTrayToast:
			c.flushToasts()
			return 0
		case wmTrayQuit:
			_, _, _ = procDestroyWindow.Call(hwnd)
			return 0
		case wmDestroy:
			_, _, _ = procPostQuitMessage.Call(0)
			return 0
		}
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

func copyUTF16(dst []uint16, s string) {
	if len(dst) == 0 {
		return
	}
	u16, err := windows.UTF16FromString(s)
	if err != nil {
		dst[0] = 0
		return
	}
	if len(u16) > len(dst) {
		copy(dst, u16[:len(dst)-1])
		dst[len(dst)-1] = 0
		return
	}
	copy(dst, u16)
}

func defaultTip(tip string) string {
	if tip == "" {
		return "ggClaim — Epic Games & GOG Freebie Claimer"
	}
	return tip
}
