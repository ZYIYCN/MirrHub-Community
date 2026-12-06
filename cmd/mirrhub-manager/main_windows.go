//go:build windows

package main

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

//go:embed manager.html
var managerHTML string

const (
	startupValueName    = "MirrHub"
	defaultWindowWidth  = 1900
	defaultWindowHeight = 1400
)

type managerAPI struct {
	serverPath  string
	managerPath string
	startMu     sync.Mutex
}

type serviceStatus struct {
	Running bool   `json:"running"`
	URL     string `json:"url"`
}

func main() {
	enableHighDPI()
	startInTray := len(os.Args) > 1 && os.Args[1] == "--tray"
	serverPath, err := findServerExecutable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	managerPath, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	api := &managerAPI{serverPath: serverPath, managerPath: managerPath}
	if err := api.startService(); err != nil {
		fmt.Fprintln(os.Stderr, "启动 MirrHub 服务失败：", err)
	}
	defer api.stopService()
	dataDir := filepath.Join(os.Getenv("LOCALAPPDATA"), "MirrHub", "WebView2")
	_ = os.MkdirAll(dataDir, 0o700)
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		Debug: false, AutoFocus: true, DataPath: dataDir,
		WindowOptions: webview2.WindowOptions{Title: "MirrHub", Width: defaultWindowWidth, Height: defaultWindowHeight, Center: true},
	})
	if w == nil {
		api.stopService()
		fmt.Fprintln(os.Stderr, "无法创建 MirrHub 窗口。请安装 Microsoft Edge WebView2 Runtime 后重试。")
		os.Exit(1)
	}
	defer w.Destroy()
	if err := w.Bind("getServiceStatus", api.getServiceStatus); err != nil {
		panic(err)
	}
	if err := w.Bind("getAutostart", api.getAutostart); err != nil {
		panic(err)
	}
	if err := w.Bind("setAutostart", api.setAutostart); err != nil {
		panic(err)
	}
	tray, err := installTray(w, api)
	if err != nil {
		api.stopService()
		fmt.Fprintln(os.Stderr, "无法创建 MirrHub 系统托盘图标：", err)
		os.Exit(1)
	}
	defer tray.cleanup()
	w.SetSize(defaultWindowWidth, defaultWindowHeight, webview2.HintNone)
	w.SetHtml(managerHTML)
	if startInTray {
		tray.hideWindow()
	}
	w.Run()
}

func findServerExecutable() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	path := filepath.Join(filepath.Dir(executable), "mirrhub-server.exe")
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("找不到 MirrHub 服务程序：%s", path)
	}
	return path, nil
}

func (api *managerAPI) getServiceStatus() serviceStatus {
	client := http.Client{Timeout: 500 * time.Millisecond}
	response, err := client.Get("http://127.0.0.1:17890/")
	if err == nil {
		defer response.Body.Close()
		if response.StatusCode == http.StatusUnauthorized && strings.Contains(response.Header.Get("WWW-Authenticate"), "MirrHub") {
			return serviceStatus{Running: true, URL: "http://localhost:17890/"}
		}
		if response.StatusCode == http.StatusOK {
			body, _ := io.ReadAll(io.LimitReader(response.Body, 64*1024))
			if bytes.Contains(body, []byte("MirrHub")) {
				return serviceStatus{Running: true, URL: "http://localhost:17890/"}
			}
		}
	}
	return serviceStatus{Running: false, URL: "http://localhost:17890/"}
}

func (api *managerAPI) getAutostart() bool {
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Run`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer key.Close()
	value, _, err := key.GetStringValue(startupValueName)
	if err != nil {
		return false
	}
	lowerValue := strings.ToLower(value)
	if strings.Contains(lowerValue, strings.ToLower(api.managerPath)) && strings.Contains(lowerValue, "--tray") {
		return true
	}
	if strings.Contains(lowerValue, strings.ToLower(api.serverPath)) && strings.Contains(lowerValue, "background") {
		return api.setAutostart(true) == nil
	}
	return false
}

func (api *managerAPI) setAutostart(enabled bool) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Run`, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	if !enabled {
		if err := key.DeleteValue(startupValueName); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return err
		}
		return nil
	}
	command := fmt.Sprintf("\"%s\" --tray", api.managerPath)
	return key.SetStringValue(startupValueName, command)
}

func (api *managerAPI) stopService() {
	stopProcessesByImage(api.serverPath)
}

func (api *managerAPI) startService() error {
	api.startMu.Lock()
	defer api.startMu.Unlock()
	if api.getServiceStatus().Running {
		return nil
	}
	command := exec.Command(api.serverPath, "background")
	command.Dir = filepath.Dir(api.serverPath)
	command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	if err := command.Start(); err != nil {
		return err
	}
	return command.Process.Release()
}

func stopProcessesByImage(expectedPath string) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(snapshot)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snapshot, &entry); err != nil {
		return
	}
	for {
		if strings.EqualFold(filepath.Base(windows.UTF16ToString(entry.ExeFile[:])), filepath.Base(expectedPath)) {
			stopProcessIfImageMatches(entry.ProcessID, expectedPath)
		}
		if err := windows.Process32Next(snapshot, &entry); err != nil {
			return
		}
	}
}

func stopProcessIfImageMatches(processID uint32, expectedPath string) {
	process, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, processID)
	if err != nil {
		return
	}
	defer windows.CloseHandle(process)

	imagePath := make([]uint16, windows.MAX_PATH*4)
	imagePathLength := uint32(len(imagePath))
	if err := windows.QueryFullProcessImageName(process, 0, &imagePath[0], &imagePathLength); err != nil {
		return
	}
	if !strings.EqualFold(filepath.Clean(windows.UTF16ToString(imagePath[:imagePathLength])), filepath.Clean(expectedPath)) {
		return
	}
	if err := windows.TerminateProcess(process, 0); err == nil {
		_, _ = windows.WaitForSingleObject(process, 5000)
	}
}
