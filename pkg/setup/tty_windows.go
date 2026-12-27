//go:build windows

package setup

import (
	"io"
	"os"

	"golang.org/x/sys/windows"
)

func inputReader() (io.Reader, io.Closer, error) {
	if isTTY(os.Stdin) {
		return os.Stdin, nil, nil
	}
	f, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		return os.Stdin, nil, nil //nolint:nilerr // no terminal to open: read stdin instead
	}
	return f, f, nil
}

// isTTY asks the system: a character device can also be NUL, which is what a
// service has for input. Only a console has a console mode.
func isTTY(f *os.File) bool {
	if f == nil {
		return false
	}
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(f.Fd()), &mode) == nil
}

func termWidth(f *os.File) int {
	if f == nil {
		return 0
	}
	var info windows.ConsoleScreenBufferInfo
	if err := windows.GetConsoleScreenBufferInfo(windows.Handle(f.Fd()), &info); err != nil {
		return 0
	}
	w := int(info.Window.Right - info.Window.Left + 1)
	if w <= 0 {
		return 0
	}
	return w
}
