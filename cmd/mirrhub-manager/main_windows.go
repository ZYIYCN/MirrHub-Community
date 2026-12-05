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

	"github.com/jchv/go-webview2"
	"golang.org/x/sys/windows/registry"
)

//go:embed manager.html
var managerHTML string

const startupValueName = "MirrHub"

type managerAPI struct {
	serverPath string
	startMu    sync.Mutex
}

type serviceStatus struct {
	Running bool   `json:"running"`
	URL     string `json:"url"`
}

func main() {
	serverPath, err := findServerExecutable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	api := &managerAPI{serverPath: serverPath}
	if err := api.startService(); err != nil {
		fmt.Fprintln(os.Stderr, "启动 MirrHub 服务失败：", err)
	}
	dataDir := filepath.Join(os.Getenv("LOCALAPPDATA"), "MirrHub", "WebView2")
	_ = os.MkdirAll(dataDir, 0o700)
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		Debug: false, AutoFocus: true, DataPath: dataDir,
		WindowOptions: webview2.WindowOptions{Title: "MirrHub", Width: 1360, Height: 900, Center: true},
	})
	if w == nil {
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
	w.SetSize(1360, 900, webview2.HintNone)
	w.SetHtml(managerHTML)
	w.Run()
}

func findServerExecutable() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	path := filepath.Join(filepath.Dir(executable), "mirrhub.exe")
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
	return err == nil && strings.Contains(strings.ToLower(value), "mirrhub.exe") && strings.Contains(strings.ToLower(value), "background")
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
	command := fmt.Sprintf("\"%s\" background", api.serverPath)
	return key.SetStringValue(startupValueName, command)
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
	if err := command.Process.Release(); err != nil {
		return err
	}
	return nil
}
