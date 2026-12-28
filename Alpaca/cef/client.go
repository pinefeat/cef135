// Package cef speaks the serial protocol of the Pinefeat cef135 lens
// controller, as described in
// https://github.com/pinefeat/cef135/wiki/Serial-Interface-Protocol-Manual
package cef

import (
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Port is a byte stream to an adapter. A Read that times out returns 0, nil.
type Port interface {
	io.ReadWriteCloser
	SetReadTimeout(time.Duration) error
	ResetInputBuffer() error
}

var (
	// ErrRejected is the adapter's "er" reply.
	ErrRejected = errors.New("the adapter rejected the command")
	// ErrNoLens is the adapter's "nc" reply.
	ErrNoLens = errors.New("no lens is attached to the adapter")
	// ErrTimeout means that no complete reply arrived in time.
	ErrTimeout = errors.New("the adapter did not reply in time")
	// ErrPortLost means the port failed, e.g. because it was unplugged.
	// The client can't be used any more.
	ErrPortLost = errors.New("lost the connection to the adapter")
)

// DefaultTimeout is how long to wait for a reply. The adapter replies before
// it starts to move, so no command takes long.
const DefaultTimeout = 3 * time.Second

const maxReply = 1024

var firmwarePattern = regexp.MustCompile(`^\d+(\.\d+)+$`)

// Client sends commands to one adapter. It is safe for concurrent use.
type Client struct {
	mu       sync.Mutex
	port     Port
	timeout  time.Duration
	buf      []byte
	firmware string
	desynced bool // a reply may still be on its way from an earlier command
	lost     bool
}

// Connect checks that an adapter answers on the port and takes ownership of
// the port. The port is closed if this fails.
func Connect(port Port, timeout time.Duration) (*Client, error) {
	c := &Client{port: port, timeout: timeout}
	if err := port.ResetInputBuffer(); err != nil {
		port.Close()
		return nil, fmt.Errorf("%w: %v", ErrPortLost, err)
	}
	if err := c.readFirmware(); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// readFirmware asks for the firmware version. It skips other lines, which may
// be late replies to whoever used the port before.
func (c *Client) readFirmware() error {
	if err := c.write("v"); err != nil {
		return err
	}
	deadline := time.Now().Add(c.timeout)
	other := ""
	for {
		line, err := c.readLine(deadline)
		if errors.Is(err, ErrTimeout) && other != "" {
			return fmt.Errorf("unexpected firmware version %q: is this a cef135 adapter?", other)
		}
		if err != nil {
			return err
		}
		if firmwarePattern.MatchString(line) {
			c.firmware = line
			return nil
		}
		other = line
	}
}

// Firmware returns the version the adapter reported on connection.
func (c *Client) Firmware() string { return c.firmware }

// Close closes the port.
func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lost {
		return nil
	}
	c.lost = true
	return c.port.Close()
}

// command sends one command and returns its reply. "er" and "nc" replies
// become errors.
func (c *Client) command(cmd string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lost {
		return "", ErrPortLost
	}
	if c.desynced {
		if err := c.resync(); err != nil {
			return "", err
		}
	}
	return c.exchange(cmd)
}

// resync discards late replies. Replies carry nothing that links them to a
// command, but they arrive in order and none looks like the firmware version,
// so everything up to the reply to "v" is old.
func (c *Client) resync() error {
	if err := c.write("v"); err != nil {
		return err
	}
	deadline := time.Now().Add(c.timeout)
	for {
		line, err := c.readLine(deadline)
		if err != nil {
			return err
		}
		if line == c.firmware {
			c.desynced = false
			return nil
		}
	}
}

func (c *Client) exchange(cmd string) (string, error) {
	if err := c.write(cmd); err != nil {
		return "", err
	}
	deadline := time.Now().Add(c.timeout)
	reply, err := c.readLine(deadline)
	for err == nil && reply == c.firmware {
		// A late reply to an earlier "v". No other command is answered so.
		reply, err = c.readLine(deadline)
	}
	if err != nil {
		return "", err
	}
	switch strings.ToLower(reply) {
	case "er":
		return "", ErrRejected
	case "nc":
		return "", ErrNoLens
	}
	return reply, nil
}

func (c *Client) write(cmd string) error {
	done := make(chan error, 1)
	go func() {
		_, err := c.port.Write([]byte(cmd + "\n"))
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			return c.fail(err)
		}
		return nil
	case <-time.After(c.timeout):
		// The serial library can't time out a write, so give up on the port.
		return c.fail(errors.New("the adapter stopped accepting commands"))
	}
}

func (c *Client) readLine(deadline time.Time) (string, error) {
	chunk := make([]byte, 128)
	for {
		if i := strings.IndexByte(string(c.buf), '\n'); i >= 0 {
			line := strings.TrimSpace(string(c.buf[:i]))
			c.buf = c.buf[i+1:]
			return line, nil
		}
		if len(c.buf) > maxReply {
			c.buf = nil
			c.desynced = true
			return "", errors.New("the adapter sent an overlong reply")
		}
		left := time.Until(deadline)
		if left <= 0 {
			c.desynced = true
			return "", ErrTimeout
		}
		if err := c.port.SetReadTimeout(max(left, time.Millisecond)); err != nil {
			return "", c.fail(err)
		}
		n, err := c.port.Read(chunk)
		c.buf = append(c.buf, chunk[:n]...)
		if err != nil {
			return "", c.fail(err)
		}
	}
}

func (c *Client) fail(err error) error {
	c.lost = true
	go c.port.Close() // this may block if a write is stuck
	return fmt.Errorf("%w: %v", ErrPortLost, err)
}

// unexpected reports a reply of the wrong form, and has the next command
// check that replies and commands are still in step.
func (c *Client) unexpected(cmd, reply string) error {
	c.mu.Lock()
	c.desynced = true
	c.mu.Unlock()
	return fmt.Errorf("unexpected reply %q to command %q", reply, cmd)
}

func (c *Client) commandOK(cmd string) error {
	reply, err := c.command(cmd)
	if err != nil {
		return err
	}
	if !strings.EqualFold(reply, "ok") {
		return c.unexpected(cmd, reply)
	}
	return nil
}

// Position returns the focus position in steps.
func (c *Client) Position() (int, error) {
	reply, err := c.command("f")
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(reply)
	if err != nil {
		return 0, c.unexpected("f", reply)
	}
	return n, nil
}

// PositionRange returns the lowest and highest focus positions.
func (c *Client) PositionRange() (lo, hi int, err error) {
	reply, err := c.command("r")
	if err != nil {
		return 0, 0, err
	}
	a, b, found := strings.Cut(reply, "-")
	lo, errLo := strconv.Atoi(a)
	hi, errHi := strconv.Atoi(b)
	if !found || errLo != nil || errHi != nil {
		return 0, 0, c.unexpected("r", reply)
	}
	return lo, hi, nil
}

// MoveTo starts a move to an absolute position.
func (c *Client) MoveTo(position int) error {
	return c.commandOK("f" + strconv.Itoa(position))
}

// Calibrate starts a calibration run over the whole focus range.
func (c *Client) Calibrate() error { return c.commandOK("c") }

// MotorActive reports whether the lens motor is running.
func (c *Client) MotorActive() (bool, error) {
	reply, err := c.command("e")
	if err != nil {
		return false, err
	}
	switch strings.ToLower(reply) {
	case "y":
		return true, nil
	case "n":
		return false, nil
	}
	return false, c.unexpected("e", reply)
}

// ApertureRange returns the f-numbers of the widest and narrowest apertures.
func (c *Client) ApertureRange() (widest, narrowest float64, err error) {
	reply, err := c.command("a")
	if err != nil {
		return 0, 0, err
	}
	a, b, found := strings.Cut(reply, "-")
	widest, errA := strconv.ParseFloat(a, 64)
	narrowest, errB := strconv.ParseFloat(b, 64)
	if !found || errA != nil || errB != nil {
		return 0, 0, c.unexpected("a", reply)
	}
	return widest, narrowest, nil
}

// SetAperture sets the aperture to an f-number.
func (c *Client) SetAperture(f float64) error {
	return c.commandOK("a" + FormatFStop(f))
}

// FormatFStop formats an f-number as in the protocol manual, e.g. "4.0".
func FormatFStop(f float64) string {
	s := strconv.FormatFloat(f, 'f', -1, 64)
	if f == math.Trunc(f) {
		s += ".0"
	}
	return s
}
