package focuser

import (
	"errors"
	"fmt"

	"github.com/pinefeat/cef135/Alpaca/cef"
)

// ASCOM error numbers, from section 2.8 of the Alpaca API Reference.
const (
	NotImplemented       = 0x400
	InvalidValue         = 0x401
	NotConnected         = 0x407
	InvalidOperation     = 0x40B
	ActionNotImplemented = 0x40C
	DriverError          = 0x500
)

// Error is an error with an ASCOM error number.
type Error struct {
	Number  int
	Message string
}

func (e *Error) Error() string { return e.Message }

func errorf(number int, format string, args ...any) *Error {
	return &Error{number, fmt.Sprintf(format, args...)}
}

func notImplemented(name string) *Error {
	return errorf(NotImplemented, "%s is not implemented by this driver", name)
}

var (
	errNotConnected  = errorf(NotConnected, "the focuser is not connected")
	errNotCalibrated = errorf(InvalidOperation, "the lens has not been calibrated: "+
		"run the Calibrate action, or use the driver's setup page")
	errCalibrating = errorf(InvalidOperation, "calibration is still running")
)

// Describe converts any error to one with an ASCOM error number.
func Describe(err error) *Error {
	var e *Error
	switch {
	case errors.As(err, &e):
		return e
	case errors.Is(err, cef.ErrPortLost):
		return errorf(NotConnected, "%v", err)
	}
	return errorf(DriverError, "%v", err)
}
