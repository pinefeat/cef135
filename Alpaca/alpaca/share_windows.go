package alpaca

import (
	"errors"
	"syscall"

	"golang.org/x/sys/windows"
)

// sharePort lets several Alpaca devices on one computer use the discovery port.
func sharePort(_, _ string, c syscall.RawConn) error {
	var err error
	controlErr := c.Control(func(fd uintptr) {
		err = windows.SetsockoptInt(windows.Handle(fd), windows.SOL_SOCKET, windows.SO_REUSEADDR, 1)
	})
	return errors.Join(controlErr, err)
}
