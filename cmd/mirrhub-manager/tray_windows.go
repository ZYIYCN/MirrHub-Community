//go:build windows

package main

import (
	_ "embed"
	"fmt"
	"os"
	"sync"
	"unsafe"

	"github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

//go:embed mirrhub.ico
var managerIcon []byte

const (
	wmClose              = 0x0010
	wmNull               = 0x0000
	wmTrayCallback       = 0x8001
	wmRButtonUp          = 0x0205
	wmLButtonUp          = 0x0202
	wmLButtonDoubleClick = 0x0203
	wmNinSelect          = 0x0400
	wmNinKeySelect       = 0x0401

	nimAdd    = 0x00000000
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString         = 0x00000000
	tpmRightButton   = 0x0002
	tpmReturnCommand = 0x0100

	menuOpen = 1001
	menuExit = 1002
)

var (
	user32Tray            = windows.NewLazySystemDLL("user32.dll")
	comctl32Tray          = windows.NewLazySystemDLL("comctl32.dll")
	shell32Tray           = windows.NewLazySystemDLL("shell32.dll")
	procShowWindow        = user32Tray.NewProc("ShowWindow")
	procSendMessage       = user32Tray.NewProc("SendMessageW")
	procSetForeground     = user32Tray.NewProc("SetForegroundWindow")
	procGetCursorPos      = user32Tray.NewProc("GetCursorPos")
	procPostMessage       = user32Tray.NewProc("PostMessageW")
	procCreatePopupMenu   = user32Tray.NewProc("CreatePopupMenu")
	procAppendMenu        = user32Tray.NewProc("AppendMenuW")
	procTrackPopupMenu    = user32Tray.NewProc("TrackPopupMenu")
	procDestroyMenu       = user32Tray.NewProc("DestroyMenu")
	procRegisterMessage   = user32Tray.NewProc("RegisterWindowMessageW")
	procDefSubclass       = comctl32Tray.NewProc("DefSubclassProc")
	procSetWindowSubclass = comctl32Tray.NewProc("SetWindowSubclass")
	procRemoveSubclass    = comctl32Tray.NewProc("RemoveWindowSubclass")
	procLoadImage         = user32Tray.NewProc("LoadImageW")
	procDestroyIcon       = user32Tray.NewProc("DestroyIcon")
	procShellNotifyIcon   = shell32Tray.NewProc("Shell_NotifyIconW")
)

type trayPoint struct {
	X int32
	Y int32
}

type notifyIconData struct {
	Size             uint32
	Window           uintptr
	ID               uint32
	Flags            uint32
	CallbackMessage  uint32
	Icon             uintptr
	Tooltip          [128]uint16
	State            uint32
	StateMask        uint32
	Info             [256]uint16
	TimeoutOrVersion uint32
	InfoTitle        [64]uint16
	InfoFlags        uint32
	GUID             [16]byte
	BalloonIcon      uintptr
}

type trayWindowState struct {
	window         uintptr
	webview        webview2.WebView
	api            *managerAPI
	icon           uintptr
	menu           uintptr
	nid            notifyIconData
	callback       uintptr
	taskbarCreated uint32
	allowClose     bool
	exitOnce       sync.Once
	cleanupOnce    sync.Once
	iconPath       string
}

func installTray(webview webview2.WebView, api *managerAPI) (*trayWindowState, error) {
	window := uintptr(webview.Window())
	if window == 0 {
		return nil, fmt.Errorf("WebView window handle is empty")
	}
	state := &trayWindowState{window: window, webview: webview, api: api}
	if err := state.loadIcon(); err != nil {
		return nil, err
	}
	const (
		wmSetIcon = 0x0080
		iconSmall = 0
		iconBig   = 1
	)
	_, _, _ = procSendMessage.Call(window, wmSetIcon, iconSmall, state.icon)
	_, _, _ = procSendMessage.Call(window, wmSetIcon, iconBig, state.icon)
	state.menu, _, _ = procCreatePopupMenu.Call()
	if state.menu == 0 {
		state.cleanup()
		return nil, fmt.Errorf("CreatePopupMenu failed")
	}
	openLabel, _ := windows.UTF16PtrFromString("打开 MirrHub")
	exitLabel, _ := windows.UTF16PtrFromString("退出 MirrHub")
	if ok, _, err := procAppendMenu.Call(state.menu, mfString, menuOpen, uintptr(unsafe.Pointer(openLabel))); ok == 0 {
		state.cleanup()
		return nil, fmt.Errorf("add tray open menu: %w", err)
	}
	if ok, _, err := procAppendMenu.Call(state.menu, mfString, menuExit, uintptr(unsafe.Pointer(exitLabel))); ok == 0 {
		state.cleanup()
		return nil, fmt.Errorf("add tray exit menu: %w", err)
	}
	state.nid = notifyIconData{
		Size:            uint32(unsafe.Sizeof(notifyIconData{})),
		Window:          window,
		ID:              1,
		Flags:           nifMessage | nifIcon | nifTip,
		CallbackMessage: wmTrayCallback,
		Icon:            state.icon,
	}
	tooltip, _ := windows.UTF16FromString("MirrHub")
	copy(state.nid.Tooltip[:], tooltip)
	if ok, _, err := procShellNotifyIcon.Call(nimAdd, uintptr(unsafe.Pointer(&state.nid))); ok == 0 {
		state.cleanup()
		return nil, fmt.Errorf("Shell_NotifyIcon add failed: %w", err)
	}
	state.callback = windows.NewCallback(state.windowProc)
	taskbarMessage, _ := windows.UTF16PtrFromString("TaskbarCreated")
	registeredMessage, _, _ := procRegisterMessage.Call(uintptr(unsafe.Pointer(taskbarMessage)))
	state.taskbarCreated = uint32(registeredMessage)
	if ok, _, err := procSetWindowSubclass.Call(window, state.callback, 1, 0); ok == 0 {
		state.cleanup()
		return nil, fmt.Errorf("SetWindowSubclass failed: %w", err)
	}
	return state, nil
}

func (state *trayWindowState) loadIcon() error {
	file, err := os.CreateTemp("", "mirrhub-tray-*.ico")
	if err != nil {
		return err
	}
	state.iconPath = file.Name()
	if _, err := file.Write(managerIcon); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	path, err := windows.UTF16PtrFromString(state.iconPath)
	if err != nil {
		return err
	}
	const imageIcon = 1
	const loadFromFileAndDefaultSize = 0x00000010 | 0x00000040
	icon, _, err := procLoadImage.Call(0, uintptr(unsafe.Pointer(path)), imageIcon, 0, 0, loadFromFileAndDefaultSize)
	if icon == 0 {
		return fmt.Errorf("load MirrHub tray icon: %w", err)
	}
	state.icon = icon
	return nil
}

func (state *trayWindowState) windowProc(window uintptr, message uint32, wParam, lParam, subclassID, _ uintptr) uintptr {
	if message == state.taskbarCreated && state.taskbarCreated != 0 {
		_, _, _ = procShellNotifyIcon.Call(nimAdd, uintptr(unsafe.Pointer(&state.nid)))
		return 0
	}
	if message == wmClose && !state.allowClose {
		_, _, _ = procShowWindow.Call(window, windows.SW_HIDE)
		return 0
	}
	if message == wmTrayCallback {
		switch uint32(lParam) {
		case wmRButtonUp:
			state.showMenu()
		case wmLButtonUp, wmLButtonDoubleClick, wmNinSelect, wmNinKeySelect:
			state.showWindow()
		}
		return 0
	}
	result, _, _ := procDefSubclass.Call(window, uintptr(message), wParam, lParam)
	return result
}

func (state *trayWindowState) showWindow() {
	_, _, _ = procShowWindow.Call(state.window, windows.SW_RESTORE)
	_, _, _ = procSetForeground.Call(state.window)
}

func (state *trayWindowState) hideWindow() {
	_, _, _ = procShowWindow.Call(state.window, windows.SW_HIDE)
}

func (state *trayWindowState) showMenu() {
	var point trayPoint
	if ok, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&point))); ok == 0 {
		return
	}
	_, _, _ = procSetForeground.Call(state.window)
	command, _, _ := procTrackPopupMenu.Call(
		state.menu,
		tpmRightButton|tpmReturnCommand,
		uintptr(point.X),
		uintptr(point.Y),
		0,
		state.window,
		0,
	)
	switch command {
	case menuOpen:
		state.showWindow()
	case menuExit:
		state.requestExit()
	}
	_, _, _ = procPostMessage.Call(state.window, wmNull, 0, 0)
}

func (state *trayWindowState) requestExit() {
	state.exitOnce.Do(func() {
		go func() {
			state.api.stopService()
			state.webview.Dispatch(func() {
				state.allowClose = true
				state.cleanup()
				state.webview.Destroy()
			})
		}()
	})
}

func (state *trayWindowState) cleanup() {
	state.cleanupOnce.Do(func() {
		if state.window != 0 && state.callback != 0 {
			_, _, _ = procRemoveSubclass.Call(state.window, state.callback, 1)
		}
		if state.nid.Size != 0 {
			_, _, _ = procShellNotifyIcon.Call(nimDelete, uintptr(unsafe.Pointer(&state.nid)))
		}
		if state.menu != 0 {
			_, _, _ = procDestroyMenu.Call(state.menu)
		}
		if state.icon != 0 {
			_, _, _ = procDestroyIcon.Call(state.icon)
		}
		if state.iconPath != "" {
			_ = os.Remove(state.iconPath)
		}
	})
}
