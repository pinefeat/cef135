package cef

import (
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"go.bug.st/serial"
)

// OpenSerial opens a serial port with the settings in the protocol manual.
func OpenSerial(name string) (Port, error) {
	port, err := serial.Open(name, &serial.Mode{
		BaudRate: 115200,
		DataBits: 8,
		Parity:   serial.NoParity,
		StopBits: serial.OneStopBit,
	})
	if err != nil {
		return nil, fmt.Errorf("cannot open serial port %s: %w", name, err)
	}
	return port, nil
}

// SerialPorts lists the serial ports on this computer.
func SerialPorts() ([]string, error) {
	if runtime.GOOS == "linux" {
		// The library would open each built-in port and change its speed,
		// disturbing any program that uses it. The adapter is always on USB.
		acm, _ := filepath.Glob("/dev/ttyACM*")
		usb, _ := filepath.Glob("/dev/ttyUSB*")
		return append(acm, usb...), nil
	}
	ports, err := serial.GetPortsList()
	if runtime.GOOS == "darwin" {
		// Each device appears twice; opening the tty.* one can block.
		ports = slices.DeleteFunc(ports, func(p string) bool {
			return strings.HasPrefix(p, "/dev/tty.")
		})
	}
	slices.Sort(ports)
	return ports, err
}
