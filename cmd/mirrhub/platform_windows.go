//go:build windows

package main

import (
	"io"
	"os"
	"path/filepath"
)

func configurePlatformDefaults() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	installDir := filepath.Dir(exe)
	if os.Getenv("MIRRHUB_ADB") == "" {
		if _, err := os.Stat(filepath.Join(installDir, "adb.exe")); err == nil {
			_ = os.Setenv("MIRRHUB_ADB", filepath.Join(installDir, "adb.exe"))
		}
	}
	if os.Getenv("MIRRHUB_CAPTURE_HELPER") == "" {
		if _, err := os.Stat(filepath.Join(installDir, "capture.jar")); err == nil {
			_ = os.Setenv("MIRRHUB_CAPTURE_HELPER", filepath.Join(installDir, "capture.jar"))
		}
	}
	dataDir := os.Getenv("MIRRHUB_DATA_DIR")
	if dataDir == "" {
		dataDir = filepath.Join(os.Getenv("LOCALAPPDATA"), "MirrHub")
		if os.Getenv("LOCALAPPDATA") == "" {
			if configDir, err := os.UserConfigDir(); err == nil {
				dataDir = filepath.Join(configDir, "MirrHub")
			}
		}
		_ = os.Setenv("MIRRHUB_DATA_DIR", dataDir)
	}
	_ = os.MkdirAll(filepath.Join(dataDir, "artifacts"), 0o700)
	_ = os.MkdirAll(filepath.Join(dataDir, "android"), 0o700)
	setDefaultEnv("ANDROID_USER_HOME", filepath.Join(dataDir, "android"))
	setDefaultEnv("MIRRHUB_HTTP_ADDR", "127.0.0.1:17890")
	setDefaultEnv("MIRRHUB_SETTINGS_PATH", filepath.Join(dataDir, "settings.json"))
	setDefaultEnv("MIRRHUB_PAIRED_PATH", filepath.Join(dataDir, "paired.json"))
	setDefaultEnv("MIRRHUB_EMAIL_PATH", filepath.Join(dataDir, "email.json"))
	setDefaultEnv("MIRRHUB_ARTIFACT_PATH", filepath.Join(dataDir, "artifacts"))
}

func openBackgroundLog() (io.WriteCloser, error) {
	dataDir := os.Getenv("MIRRHUB_DATA_DIR")
	if dataDir == "" {
		return os.OpenFile(os.DevNull, os.O_APPEND|os.O_WRONLY, 0)
	}
	return os.OpenFile(filepath.Join(dataDir, "mirrhub.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
}

func setDefaultEnv(key, value string) {
	if os.Getenv(key) == "" {
		_ = os.Setenv(key, value)
	}
}
