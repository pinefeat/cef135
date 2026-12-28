package cef_test

import (
	"errors"
	"testing"
	"time"

	"github.com/pinefeat/cef135/Alpaca/cef"
	"github.com/pinefeat/cef135/Alpaca/sim"
)

const timeout = 100 * time.Millisecond

func connect(t *testing.T, a *sim.Adapter) *cef.Client {
	t.Helper()
	port, err := a.Open()
	if err != nil {
		t.Fatal(err)
	}
	c, err := cef.Connect(port, timeout)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func TestQueries(t *testing.T) {
	c := connect(t, sim.New())
	if c.Firmware() != "1.3" {
		t.Errorf("firmware = %q", c.Firmware())
	}
	if lo, hi, err := c.PositionRange(); lo != 0 || hi != 1203 || err != nil {
		t.Errorf("PositionRange = %d, %d, %v", lo, hi, err)
	}
	if w, n, err := c.ApertureRange(); w != 3.5 || n != 22.6 || err != nil {
		t.Errorf("ApertureRange = %g, %g, %v", w, n, err)
	}
	if p, err := c.Position(); p != 0 || err != nil {
		t.Errorf("Position = %d, %v", p, err)
	}
	if m, err := c.MotorActive(); m || err != nil {
		t.Errorf("MotorActive = %v, %v", m, err)
	}
}

func TestStatusReplies(t *testing.T) {
	a := sim.New()
	c := connect(t, a)
	a.Change(func(a *sim.Adapter) { a.Manual = true })
	if err := c.MoveTo(10); !errors.Is(err, cef.ErrRejected) {
		t.Errorf("manual focus: %v", err)
	}
	a.Change(func(a *sim.Adapter) { a.NoLens = true })
	if _, err := c.Position(); !errors.Is(err, cef.ErrNoLens) {
		t.Errorf("no lens: %v", err)
	}
}

// A reply that arrives after its command timed out must not be taken as the
// reply to a later command.
func TestLateReplyIsDiscarded(t *testing.T) {
	a := sim.New()
	c := connect(t, a)
	a.TurnRing(500)
	a.Change(func(a *sim.Adapter) { a.ReplyLag = timeout + 50*time.Millisecond })
	if _, err := c.Position(); !errors.Is(err, cef.ErrTimeout) {
		t.Fatalf("slow reply: %v", err)
	}
	a.Change(func(a *sim.Adapter) { a.ReplyLag = 0 })
	a.TurnRing(700)
	if p, err := c.Position(); p != 700 || err != nil {
		t.Errorf("Position after a late reply = %d, %v; want 700", p, err)
	}
}

func TestSilenceThenRecovery(t *testing.T) {
	a := sim.New()
	c := connect(t, a)
	a.Change(func(a *sim.Adapter) { a.Silent = true })
	for range 2 {
		if _, err := c.Position(); !errors.Is(err, cef.ErrTimeout) {
			t.Fatalf("silent adapter: %v", err)
		}
	}
	a.Change(func(a *sim.Adapter) { a.Silent = false })
	if _, err := c.Position(); err != nil {
		t.Errorf("after recovery: %v", err)
	}
}

func TestRecoveryAfterTwoTimeouts(t *testing.T) {
	a := sim.New()
	c := connect(t, a)
	a.Change(func(a *sim.Adapter) { a.ReplyLag = 5 * timeout / 2 })
	c.Position()
	c.Position()
	a.Change(func(a *sim.Adapter) { a.ReplyLag = 0 })
	time.Sleep(2 * timeout) // now the old replies are waiting
	if err := c.MoveTo(5); err != nil {
		t.Errorf("MoveTo: %v", err)
	}
}

// brokenPort is a port with late replies, or that never finishes a write.
type brokenPort struct {
	cef.Port
	late  string
	stuck bool
}

func (p *brokenPort) Read(b []byte) (int, error) {
	if p.late != "" {
		n := copy(b, p.late)
		p.late = p.late[n:]
		return n, nil
	}
	return p.Port.Read(b)
}

func (p *brokenPort) Write(b []byte) (int, error) {
	if p.stuck {
		select {}
	}
	return p.Port.Write(b)
}

func TestLateRepliesOnConnect(t *testing.T) {
	port, _ := sim.New().Open()
	c, err := cef.Connect(&brokenPort{Port: port, late: "500\r\n1.3\r\n"}, timeout)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := c.Position(); c.Firmware() != "1.3" || p != 0 || err != nil {
		t.Errorf("firmware %s, Position = %d, %v", c.Firmware(), p, err)
	}
}

func TestStuckWrite(t *testing.T) {
	port, _ := sim.New().Open()
	broken := &brokenPort{Port: port}
	c, err := cef.Connect(broken, timeout)
	if err != nil {
		t.Fatal(err)
	}
	broken.stuck = true
	if _, err := c.Position(); !errors.Is(err, cef.ErrPortLost) {
		t.Errorf("stuck write: %v", err)
	}
	c.Close()
}

func TestUnplug(t *testing.T) {
	a := sim.New()
	c := connect(t, a)
	a.Change(func(a *sim.Adapter) { a.Unplugged = true })
	for range 2 {
		if _, err := c.Position(); !errors.Is(err, cef.ErrPortLost) {
			t.Errorf("unplugged: %v", err)
		}
	}
}

func TestConnectRejectsOtherDevices(t *testing.T) {
	a := sim.New()
	a.Firmware = "hello"
	port, _ := a.Open()
	if _, err := cef.Connect(port, timeout); err == nil {
		t.Error("connected to something that isn't an adapter")
	}
}

func TestFormatFStop(t *testing.T) {
	for f, want := range map[float64]string{4: "4.0", 5.6: "5.6", 22: "22.0", 3.55: "3.55"} {
		if got := cef.FormatFStop(f); got != want {
			t.Errorf("FormatFStop(%g) = %q, want %q", f, got, want)
		}
	}
}
