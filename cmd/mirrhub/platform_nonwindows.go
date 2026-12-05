//go:build !windows

package main

import (
	"io"
	"os"
)

func configurePlatformDefaults() {}

func openBackgroundLog() (io.WriteCloser, error) {
	return os.OpenFile(os.DevNull, os.O_APPEND|os.O_WRONLY, 0)
}
