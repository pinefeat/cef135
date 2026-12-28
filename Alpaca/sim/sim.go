// Package sim is a simulated cef135 adapter for use without hardware. It
// answers the documented serial commands byte by byte, so everything above the
// serial port runs as it would with a real adapter.
//
// Nothing outside the tests and the -simulate flag in main.go uses it.
package sim

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Adapter is a simulated adapter with a lens. Set the exported fields before
// use, or through Change while it is in use.
type Adapter struct {
	Firmware   string
	MaxStep    int           // focus range found by calibration
	Calibrated bool          // whether the range is already known
	Speed      float64       // steps per second
	StartDelay time.Duration // from the reply to the motor starting
	CalTime    time.Duration // how long calibration takes
	Overshoot  int           // steps by which moves miss their target
	Widest     float64
	Narrowest  float64

	NoLens    bool          // reply "nc"
	Manual    bool          // lens switched to MF: reject moves
	Silent    bool          // don't reply
	ReplyLag  time.Duration // delay each reply
	Unplugged bool          // fail all reads and writes
	Range     string        // reply to "r", if not empty

	mu          sync.Mutex
	from, to    float64
	start, end  time.Time
	calibrating bool
	secondLeg   bool // calibration has still to run from minimum to infinity
	aperture    float64
	commands    []string
}

// New returns a calibrated adapter with a lens attached.
func New() *Adapter {
	return &Adapter{
		Firmware:   "1.3",
		MaxStep:    1203,
		Calibrated: true,
		Speed:      1500,
		StartDelay: 20 * time.Millisecond,
		CalTime:    time.Second,
		Widest:     3.5,
		Narrowest:  22.6,
	}
}

// Change calls f while no command is being handled.
func (a *Adapter) Change(f func(*Adapter)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f(a)
}

// TurnRing moves the focus as if by hand.
func (a *Adapter) TurnRing(position int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.from, a.to = float64(position), float64(position)
	a.start, a.end = time.Time{}, time.Time{}
}

// Commands returns the commands received so far.
func (a *Adapter) Commands() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.commands...)
}

// Aperture returns the last f-number set, or 0.
func (a *Adapter) Aperture() float64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.aperture
}

// Open connects to the adapter.
func (a *Adapter) Open() (*Port, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.Unplugged {
		return nil, errors.New("simulated adapter is unplugged")
	}
	return &Port{adapter: a}, nil
}

func (a *Adapter) moving(now time.Time) bool {
	return now.After(a.start) && now.Before(a.end)
}

func (a *Adapter) position(now time.Time) int {
	if a.secondLeg && !now.Before(a.end) {
		a.secondLeg = false
		a.from, a.to = 0, float64(a.MaxStep)
		a.start = a.end.Add(a.StartDelay)
		a.end = a.start.Add(a.CalTime / 2)
	}
	switch {
	case !now.Before(a.end):
		if a.calibrating {
			a.calibrating, a.Calibrated = false, true
		}
		return int(math.Round(a.to))
	case !now.After(a.start):
		return int(math.Round(a.from))
	}
	done := float64(now.Sub(a.start)) / float64(a.end.Sub(a.start))
	return int(math.Round(a.from + done*(a.to-a.from)))
}

func (a *Adapter) startMove(now time.Time, to int, takes time.Duration) {
	a.from, a.to = float64(a.position(now)), float64(to)
	a.start = now.Add(a.StartDelay)
	a.end = a.start.Add(takes)
}

func (a *Adapter) moveTo(now time.Time, target int) string {
	if a.Manual || !a.Calibrated {
		return "er"
	}
	at := a.position(now)
	target = min(max(target, 0), a.MaxStep)
	if target != at {
		target = min(max(target+a.Overshoot, 0), a.MaxStep)
	}
	distance := math.Abs(float64(target - at))
	a.startMove(now, target, time.Duration(distance/a.Speed*float64(time.Second)))
	return "ok"
}

func (a *Adapter) handle(cmd string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	at := a.position(now) // also completes a finished calibration
	cmd = strings.ToLower(strings.TrimSpace(cmd))
	a.commands = append(a.commands, cmd)
	if len(a.commands) > 1000 {
		a.commands = a.commands[500:]
	}
	if cmd == "" {
		return "er"
	}
	name, arg := cmd[0], cmd[1:]

	if arg == "" {
		switch name {
		case 'v':
			return a.Firmware
		case 'n':
			return "PINEFEAT CEF1680000000"
		}
	}
	if a.NoLens {
		return "nc"
	}
	if arg == "" {
		switch name {
		case 'h':
			return fmt.Sprintf("Lens ID: 0xEB\r\nFocal length: 10-22 mm\r\nZoom: 1x\r\n"+
				"Aperture: f/%g-%g\r\nFocus distance: 0.23-0.23 m", a.Widest, a.Narrowest)
		case 'c':
			if a.Manual {
				return "er"
			}
			// Like the real adapter, go to minimum first, and stop there briefly.
			a.startMove(now, 0, a.CalTime/2)
			a.Calibrated, a.calibrating, a.secondLeg = false, true, true
			return "ok"
		case 'r':
			if a.Range != "" {
				return a.Range
			}
			if a.calibrating {
				return "0-32767" // seen on a real adapter
			}
			if !a.Calibrated {
				return "0-0"
			}
			return fmt.Sprintf("0-%d", a.MaxStep)
		case 'f', 'p':
			return strconv.Itoa(at)
		case 'e':
			if a.moving(now) {
				return "y"
			}
			return "n"
		case 'a':
			return fmt.Sprintf("%.1f-%.1f", a.Widest, a.Narrowest)
		}
		return "er"
	}

	switch name {
	case 'f', 'm':
		n, err := strconv.Atoi(arg)
		if err != nil {
			return "er"
		}
		if arg[0] == '+' || arg[0] == '-' {
			n += at
		}
		return a.moveTo(now, n)
	case 'a':
		f, err := strconv.ParseFloat(arg, 64)
		if err != nil || f < a.Widest || f > a.Narrowest {
			return "er"
		}
		a.aperture = f
		return "ok"
	}
	return "er"
}

// Port is an open connection to a simulated adapter.
type Port struct {
	adapter *Adapter

	mu      sync.Mutex
	in      []byte
	out     []reply
	closed  bool
	timeout time.Duration
}

type reply struct {
	at   time.Time
	data []byte
}

var errClosed = errors.New("simulated port is closed")

func (p *Port) check() error {
	p.adapter.mu.Lock()
	defer p.adapter.mu.Unlock()
	if p.adapter.Unplugged {
		return errors.New("simulated adapter was unplugged")
	}
	if p.closed {
		return errClosed
	}
	return nil
}

// Write sends command bytes to the adapter.
func (p *Port) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.check(); err != nil {
		return 0, err
	}
	for _, c := range b {
		if c != '\r' && c != '\n' {
			p.in = append(p.in, c)
			continue
		}
		if len(p.in) == 0 {
			continue // second half of \r\n
		}
		answer := p.adapter.handle(string(p.in))
		p.in = nil
		p.adapter.mu.Lock()
		silent, lag := p.adapter.Silent, p.adapter.ReplyLag
		p.adapter.mu.Unlock()
		if !silent {
			p.out = append(p.out, reply{time.Now().Add(lag), []byte(answer + "\r\n")})
		}
	}
	return len(b), nil
}

// Read returns reply bytes, or 0, nil after the read timeout.
func (p *Port) Read(b []byte) (int, error) {
	p.mu.Lock()
	deadline := time.Now().Add(p.timeout)
	p.mu.Unlock()
	for {
		p.mu.Lock()
		if err := p.check(); err != nil {
			p.mu.Unlock()
			return 0, err
		}
		if len(p.out) > 0 && !time.Now().Before(p.out[0].at) {
			n := copy(b, p.out[0].data)
			if p.out[0].data = p.out[0].data[n:]; len(p.out[0].data) == 0 {
				p.out = p.out[1:]
			}
			p.mu.Unlock()
			return n, nil
		}
		p.mu.Unlock()
		if !time.Now().Before(deadline) {
			return 0, nil
		}
		time.Sleep(time.Millisecond)
	}
}

// SetReadTimeout sets how long Read waits for data.
func (p *Port) SetReadTimeout(d time.Duration) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.timeout = d
	return nil
}

// ResetInputBuffer discards replies that have already arrived.
func (p *Port) ResetInputBuffer() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for len(p.out) > 0 && !time.Now().Before(p.out[0].at) {
		p.out = p.out[1:]
	}
	return nil
}

// Close closes the port. The simulated adapter keeps its state.
func (p *Port) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	return nil
}
