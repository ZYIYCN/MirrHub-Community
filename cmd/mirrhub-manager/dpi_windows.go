//go:build windows

package main

import "golang.org/x/sys/windows"

var (
	dpiUser32                         = windows.NewLazySystemDLL("user32.dll")
	dpiShcore                         = windows.NewLazySystemDLL("shcore.dll")
	procSetProcessDpiAwarenessContext = dpiUser32.NewProc("SetProcessDpiAwarenessContext")
	procSetProcessDpiAwareness        = dpiShcore.NewProc("SetProcessDpiAwareness")
	procSetProcessDPIAware            = dpiUser32.NewProc("SetProcessDPIAware")
)

// enableHighDPI must run before WebView2 creates its first window. Per-monitor
// V2 makes Chromium render at the monitor's native pixel density instead of
// letting Windows bitmap-scale a DPI-unaware process. Older Windows releases
// fall back to per-monitor V1 and finally system-DPI awareness.
func enableHighDPI() {
	const processPerMonitorDPIAware = 2
	perMonitorAwareV2 := ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 (-4)
	if procSetProcessDpiAwarenessContext.Find() == nil {
		if result, _, _ := procSetProcessDpiAwarenessContext.Call(perMonitorAwareV2); result != 0 {
			return
		}
	}
	if procSetProcessDpiAwareness.Find() == nil {
		if result, _, _ := procSetProcessDpiAwareness.Call(processPerMonitorDPIAware); result == 0 {
			return
		}
	}
	if procSetProcessDPIAware.Find() == nil {
		_, _, _ = procSetProcessDPIAware.Call()
	}
}
