// Package focuser implements an ASCOM IFocuserV4 device on top of a cef135
// adapter.
package focuser

import (
	"errors"
	"log"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pinefeat/cef135/Alpaca/cef"
)

const (
	// The adapter replies to a move just before the motor starts. For this
	// long after a move, an idle motor may mean that it hasn't started yet.
	// Measured on a real lens: about 40 ms.
	startGrace = 500 * time.Millisecond

	// Calibration goes to minimum, stops, then goes to infinity. It is over
	// only when the motor has been idle for this long. Measured on a real
	// lens: it stops for about 30 ms.
	calibrationIdle = 300 * time.Millisecond

	// The lens settles at most this many steps from its target.
	tolerance = 1
)

// notARange lists maximum positions that mean the lens is not calibrated: 0 is
// usual, and 32767 is reported until a calibration run is complete.
var notARange = []int{0, 32767, 65535}

// Names of the custom actions.
const (
	ActionCalibrate        = "Calibrate"
	ActionSetAperture      = "SetAperture"
	ActionGetApertureRange = "GetApertureRange"
)

// Actions lists the custom actions.
var Actions = []string{ActionCalibrate, ActionSetAperture, ActionGetApertureRange}

// Focuser is one adapter, shared by any number of clients. It is safe for
// concurrent use.
type Focuser struct {
	open    func() (cef.Port, error)
	timeout time.Duration

	mu      sync.Mutex    // guards the fields below
	queued  int           // connects and disconnects waiting or under way
	last    chan struct{} // closed when the last of them is done
	client  *cef.Client
	users   map[string]bool // clients that are connected
	connErr error           // why the last asynchronous connect failed
	motion  *motion         // the last movement, until it is known to be over
	target  *int            // where the last move was going
}

type motion struct {
	started     time.Time
	target      int
	calibrating bool
	seen        bool      // the motor has been seen running
	idleSince   time.Time // when it was first seen idle after that
}

// New returns a focuser that uses open to reach the adapter.
func New(open func() (cef.Port, error), timeout time.Duration) *Focuser {
	return &Focuser{open: open, timeout: timeout, users: map[string]bool{}}
}

// Connects and disconnects are done one at a time, in the order of the requests.
// queue joins the queue. The caller holds f.mu, and calls run once, without it.
func (f *Focuser) queue(work func()) (run func()) {
	previous, done := f.last, make(chan struct{})
	f.last = done
	f.queued++
	return func() {
		if previous != nil {
			<-previous
		}
		work()
		f.mu.Lock()
		f.queued--
		f.mu.Unlock()
		close(done)
	}
}

// Connect connects a client, opening the port if it is the first.
func (f *Focuser) Connect(user string) (err error) {
	f.mu.Lock()
	run := f.queue(func() { err = f.connect(user) })
	f.mu.Unlock()
	run()
	return err
}

// Disconnect disconnects a client, closing the port if it was the last.
func (f *Focuser) Disconnect(user string) {
	f.mu.Lock()
	run := f.queue(func() { f.disconnect(user, false) })
	f.mu.Unlock()
	run()
}

// DisconnectAll disconnects every client.
func (f *Focuser) DisconnectAll() {
	f.mu.Lock()
	run := f.queue(func() { f.disconnect("", true) })
	f.mu.Unlock()
	run()
}

// StartConnect connects a client in the background. Connecting reports
// progress.
func (f *Focuser) StartConnect(user string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connErr = nil
	if f.client != nil && f.queued == 0 {
		f.users[user] = true
		return
	}
	go f.queue(func() {
		if err := f.connect(user); err != nil {
			log.Printf("cannot connect: %v", err)
			f.mu.Lock()
			f.connErr = err
			f.mu.Unlock()
		}
	})()
}

// StartDisconnect disconnects a client in the background.
func (f *Focuser) StartDisconnect(user string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connErr = nil
	if f.client == nil && f.queued == 0 {
		return
	}
	go f.queue(func() { f.disconnect(user, false) })()
}

// connect and disconnect run only from the queue.

func (f *Focuser) connect(user string) error {
	f.mu.Lock()
	f.connErr = nil
	if f.client != nil {
		f.users[user] = true
		f.mu.Unlock()
		return nil
	}
	f.mu.Unlock()
	port, err := f.open()
	if err != nil {
		return err
	}
	client, err := cef.Connect(port, f.timeout)
	if err != nil {
		return err
	}
	log.Printf("connected to the adapter, firmware %s", client.Firmware())
	f.mu.Lock()
	defer f.mu.Unlock()
	f.client = client
	f.users[user] = true
	return nil
}

func (f *Focuser) disconnect(user string, all bool) {
	f.mu.Lock()
	f.connErr = nil
	delete(f.users, user)
	client := f.client
	if client == nil || len(f.users) > 0 && !all {
		f.mu.Unlock()
		return
	}
	f.forget()
	f.mu.Unlock()
	client.Close()
	log.Print("disconnected from the adapter")
}

// forget clears everything about the current connection. The caller holds f.mu.
func (f *Focuser) forget() {
	f.client, f.motion, f.target = nil, nil, nil
	clear(f.users)
}

// drop forgets a client whose port is lost.
func (f *Focuser) drop(client *cef.Client) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.client == client {
		f.forget()
	}
}

// Connecting reports whether a connect or disconnect is under way.
// If the last background connect failed, it returns the reason.
func (f *Focuser) Connecting() (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.queued > 0 {
		return true, nil
	}
	return false, f.connErr
}

// Connected reports whether the port is open.
func (f *Focuser) Connected() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.client != nil
}

// Users returns how many clients are connected.
func (f *Focuser) Users() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.users)
}

// OnlyUser reports whether a client is connected and no other is.
func (f *Focuser) OnlyUser(user string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.users) == 1 && f.users[user]
}

// Firmware returns the adapter's firmware version, or "" if not connected.
func (f *Focuser) Firmware() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.client == nil {
		return ""
	}
	return f.client.Firmware()
}

// CheckConnected returns an error unless the port is open.
func (f *Focuser) CheckConnected() error {
	if !f.Connected() {
		return errNotConnected
	}
	return nil
}

// do runs commands on the adapter, and disconnects if the port is lost.
func (f *Focuser) do(work func(*cef.Client) error) error {
	f.mu.Lock()
	client := f.client
	f.mu.Unlock()
	if client == nil {
		return errNotConnected
	}
	err := work(client)
	if errors.Is(err, cef.ErrPortLost) {
		log.Print(err)
		f.drop(client)
	}
	return err
}

// MaxStep returns the highest position of the lens.
func (f *Focuser) MaxStep() (hi int, err error) {
	err = f.do(func(c *cef.Client) error {
		_, hi, err = f.focusRange(c)
		return err
	})
	return hi, err
}

func (f *Focuser) focusRange(c *cef.Client) (lo, hi int, err error) {
	f.mu.Lock()
	calibrating := f.motion != nil && f.motion.calibrating
	f.mu.Unlock()
	if calibrating {
		moving, err := f.isMoving(c)
		if err != nil {
			return 0, 0, err
		}
		if moving {
			return 0, 0, errCalibrating
		}
	}
	lo, hi, err = c.PositionRange()
	if err == nil && slices.Contains(notARange, hi) {
		err = errNotCalibrated
	}
	return lo, hi, err
}

// Position returns the current position in steps. If the lens settled within
// tolerance of the last target, that is the target itself.
func (f *Focuser) Position() (position int, err error) {
	err = f.do(func(c *cef.Client) error {
		if _, _, err := f.focusRange(c); err != nil {
			return err
		}
		position, err = c.Position()
		return err
	})
	if err != nil {
		return 0, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.target != nil && abs(position-*f.target) <= tolerance {
		position = *f.target
	}
	return position, nil
}

// Move starts a move. Positions out of range move to the nearest limit.
func (f *Focuser) Move(position int) error {
	return f.do(func(c *cef.Client) error {
		lo, hi, err := f.focusRange(c)
		if err != nil {
			return err
		}
		position = min(max(position, lo), hi)
		if err := c.MoveTo(position); err != nil {
			f.setTarget(nil, nil)
			if errors.Is(err, cef.ErrRejected) {
				return errorf(DriverError,
					"%v: check that the lens is switched to AF, not MF", err)
			}
			return err
		}
		f.setTarget(&position, &motion{started: time.Now(), target: position})
		return nil
	})
}

func (f *Focuser) setTarget(target *int, m *motion) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.target, f.motion = target, m
}

// IsMoving reports whether the lens is moving or about to move.
func (f *Focuser) IsMoving() (moving bool, err error) {
	err = f.do(func(c *cef.Client) error {
		moving, err = f.isMoving(c)
		return err
	})
	return moving, err
}

func (f *Focuser) isMoving(c *cef.Client) (bool, error) {
	f.mu.Lock()
	m := f.motion
	f.mu.Unlock()
	active, err := c.MotorActive()
	if err != nil {
		return false, err
	}
	if m == nil {
		return active, nil
	}
	if active {
		f.mu.Lock()
		m.seen, m.idleSince = true, time.Time{}
		f.mu.Unlock()
		return true, nil
	}
	f.mu.Lock()
	over := m.seen || time.Since(m.started) >= startGrace
	if over && m.calibrating {
		if m.idleSince.IsZero() {
			m.idleSince = time.Now()
		}
		over = time.Since(m.idleSince) >= calibrationIdle
	}
	f.mu.Unlock()
	if !over && !m.calibrating {
		position, err := c.Position()
		if err != nil {
			return false, err
		}
		over = position == m.target
	}
	if over {
		f.mu.Lock()
		if f.motion == m {
			f.motion = nil
		}
		f.mu.Unlock()
	}
	return !over, nil
}

// Halt always fails: the adapter has no command to stop a move.
func (f *Focuser) Halt() error {
	if err := f.CheckConnected(); err != nil {
		return err
	}
	return notImplemented("Halt")
}

// Action runs a custom action.
func (f *Focuser) Action(name, parameters string) (string, error) {
	i := slices.IndexFunc(Actions, func(a string) bool { return strings.EqualFold(a, name) })
	if i < 0 {
		return "", errorf(ActionNotImplemented, "action %q is not implemented by this driver", name)
	}
	switch Actions[i] {
	case ActionCalibrate:
		return "ok", f.Calibrate()
	case ActionSetAperture:
		return "ok", f.SetAperture(parameters)
	default:
		return f.ApertureRange()
	}
}

// Calibrate starts a calibration run, which moves the lens over its whole
// range. IsMoving reports when it is over.
func (f *Focuser) Calibrate() error {
	return f.do(func(c *cef.Client) error {
		err := c.Calibrate()
		if errors.Is(err, cef.ErrRejected) {
			return errorf(DriverError, "%v: check that the lens is switched to AF, not MF", err)
		}
		if err == nil {
			m := &motion{started: time.Now(), calibrating: true}
			f.setTarget(nil, m)
			go f.watchCalibration(m)
		}
		return err
	})
}

// watchCalibration notices the end of a calibration run even if no client asks
// whether the lens is moving. It gives up if the adapter keeps failing, e.g.
// because the lens was removed.
func (f *Focuser) watchCalibration(m *motion) {
	const maxFailures = 3
	for failures := 0; failures < maxFailures; {
		time.Sleep(100 * time.Millisecond)
		f.mu.Lock()
		over := f.motion != m
		f.mu.Unlock()
		if over {
			return
		}
		if _, err := f.IsMoving(); err == nil {
			failures = 0
		} else if failures++; failures == maxFailures {
			log.Printf("gave up waiting for calibration to end: %v", err)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.motion == m {
		f.motion = nil
	}
}

// ApertureRange returns the widest and narrowest f-numbers, e.g. "3.5-22.6".
func (f *Focuser) ApertureRange() (r string, err error) {
	err = f.do(func(c *cef.Client) error {
		widest, narrowest, err := c.ApertureRange()
		r = cef.FormatFStop(widest) + "-" + cef.FormatFStop(narrowest)
		return err
	})
	if err != nil {
		return "", err
	}
	return r, nil
}

// Alpaca numbers always use a decimal point, whatever the locale.
var fStopPattern = regexp.MustCompile(`^\d+(\.\d+)?$`)

// SetAperture sets the aperture to an f-number such as "5.6".
func (f *Focuser) SetAperture(value string) error {
	value = strings.TrimSpace(value)
	aperture, err := strconv.ParseFloat(value, 64)
	if err != nil || !fStopPattern.MatchString(value) {
		return errorf(InvalidValue, "%q is not a valid aperture: use an f-number such as 5.6", value)
	}
	return f.do(func(c *cef.Client) error {
		widest, narrowest, err := c.ApertureRange()
		if err != nil {
			return err
		}
		if aperture < widest || aperture > narrowest {
			return errorf(InvalidValue, "aperture %s is out of range: this lens accepts %s to %s",
				value, cef.FormatFStop(widest), cef.FormatFStop(narrowest))
		}
		return c.SetAperture(aperture)
	})
}

// NotSupported returns the error for a property this focuser doesn't have.
func (f *Focuser) NotSupported(name string) error {
	if err := f.CheckConnected(); err != nil {
		return err
	}
	return notImplemented(name)
}

func abs(n int) int { return int(math.Abs(float64(n))) }
