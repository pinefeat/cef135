package focuser_test

import (
	"slices"
	"testing"
	"time"

	"github.com/pinefeat/cef135/Alpaca/cef"
	"github.com/pinefeat/cef135/Alpaca/focuser"
	"github.com/pinefeat/cef135/Alpaca/sim"
)

func setup(t *testing.T) (*sim.Adapter, *focuser.Focuser) {
	t.Helper()
	a := sim.New()
	a.Speed = 10000
	a.CalTime = 100 * time.Millisecond
	f := focuser.New(func() (cef.Port, error) {
		p, err := a.Open()
		if err != nil {
			return nil, err
		}
		return p, nil
	}, 100*time.Millisecond)
	t.Cleanup(f.DisconnectAll)
	return a, f
}

func connected(t *testing.T) (*sim.Adapter, *focuser.Focuser) {
	t.Helper()
	a, f := setup(t)
	if err := f.Connect("test"); err != nil {
		t.Fatal(err)
	}
	return a, f
}

func number(err error) int {
	if err == nil {
		return 0
	}
	return focuser.Describe(err).Number
}

func wait(t *testing.T, f *focuser.Focuser) {
	t.Helper()
	for range 500 {
		moving, err := f.IsMoving()
		if err != nil {
			t.Fatal(err)
		}
		if !moving {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("still moving")
}

func expectPosition(t *testing.T, f *focuser.Focuser, want int) {
	t.Helper()
	if p, err := f.Position(); p != want || err != nil {
		t.Errorf("Position = %d, %v; want %d", p, err, want)
	}
}

func TestMove(t *testing.T) {
	a, f := connected(t)
	for _, tc := range []struct{ to, want int }{{500, 500}, {-10, 0}, {99999, 1203}, {1202, 1202}} {
		if err := f.Move(tc.to); err != nil {
			t.Fatal(err)
		}
		// The motor starts after the reply, but IsMoving must be true already.
		if moving, err := f.IsMoving(); !moving || err != nil {
			t.Errorf("after Move(%d): IsMoving = %v, %v", tc.to, moving, err)
		}
		wait(t, f)
		expectPosition(t, f, tc.want)
	}
	if !slices.Contains(a.Commands(), "f1203") {
		t.Error("the target was not clamped before it was sent")
	}
}

func TestMoveToCurrentPosition(t *testing.T) {
	a, f := connected(t)
	a.TurnRing(300)
	if err := f.Move(300); err != nil {
		t.Fatal(err)
	}
	if moving, _ := f.IsMoving(); moving {
		t.Error("IsMoving is true, but there is nowhere to go")
	}
}

func TestPositionTolerance(t *testing.T) {
	a, f := connected(t)
	a.Change(func(a *sim.Adapter) { a.Overshoot = 1 })
	if err := f.Move(400); err != nil {
		t.Fatal(err)
	}
	wait(t, f)
	expectPosition(t, f, 400) // the adapter says 401
	a.TurnRing(402)
	expectPosition(t, f, 402)
}

func TestCalibrate(t *testing.T) {
	a, f := connected(t)
	a.TurnRing(900)
	a.Change(func(a *sim.Adapter) { a.Calibrated = false })
	if err := f.Move(10); number(err) != focuser.InvalidOperation {
		t.Errorf("Move before calibration: %v", err)
	}
	if _, err := f.Position(); number(err) != focuser.InvalidOperation {
		t.Errorf("Position before calibration: %v", err)
	}
	if r, err := f.Action("calibrate", ""); r != "ok" || err != nil {
		t.Fatalf("Calibrate = %q, %v", r, err)
	}
	if moving, _ := f.IsMoving(); !moving {
		t.Error("IsMoving is false right after Calibrate")
	}
	if _, err := f.MaxStep(); number(err) != focuser.InvalidOperation {
		t.Errorf("MaxStep during calibration: %v", err)
	}
	wait(t, f)
	// The motor also stops for a moment halfway, which must not count as the end.
	if m, err := f.MaxStep(); m != 1203 || err != nil {
		t.Errorf("MaxStep = %d, %v", m, err)
	}
	expectPosition(t, f, 1203)
}

func TestCalibrationEndsWithoutPolling(t *testing.T) {
	_, f := connected(t)
	if err := f.Calibrate(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	expectPosition(t, f, 1203)
}

func TestUncalibratedRanges(t *testing.T) {
	a, f := connected(t)
	for _, r := range []string{"0-0", "0-32767", "0-65535"} {
		a.Change(func(a *sim.Adapter) { a.Range = r })
		if _, err := f.MaxStep(); number(err) != focuser.InvalidOperation {
			t.Errorf("range %s: %v", r, err)
		}
	}
}

func TestAperture(t *testing.T) {
	a, f := connected(t)
	if r, err := f.Action("GetApertureRange", ""); r != "3.5-22.6" || err != nil {
		t.Errorf("GetApertureRange = %q, %v", r, err)
	}
	for _, v := range []string{"3.5", "5.6", "8", "22.6"} {
		if _, err := f.Action("SETAPERTURE", v); err != nil {
			t.Errorf("SetAperture(%q): %v", v, err)
		}
	}
	if a.Aperture() != 22.6 {
		t.Errorf("aperture = %g", a.Aperture())
	}
	for _, v := range []string{"", "x", "5,6", "NaN", "Inf", "0x5", "1e1", "+5", "-5", "3.4", "22.7"} {
		if _, err := f.Action("SetAperture", v); number(err) != focuser.InvalidValue {
			t.Errorf("SetAperture(%q): %v", v, err)
		}
	}
	if _, err := f.Action("Explode", ""); number(err) != focuser.ActionNotImplemented {
		t.Errorf("unknown action: %v", err)
	}
}

func TestSharedConnection(t *testing.T) {
	_, f := setup(t)
	if _, err := f.Position(); number(err) != focuser.NotConnected {
		t.Errorf("Position before connecting: %v", err)
	}
	for _, user := range []string{"a", "b", "a"} {
		if err := f.Connect(user); err != nil {
			t.Fatal(err)
		}
	}
	f.Disconnect("a")
	f.Disconnect("a")
	if !f.Connected() {
		t.Error("closed while a client was still connected")
	}
	f.Disconnect("b")
	if f.Connected() {
		t.Error("still open after the last client left")
	}
}

func TestBackgroundConnect(t *testing.T) {
	a, f := setup(t)
	finish := func() error {
		t.Helper()
		if c, _ := f.Connecting(); !c {
			t.Error("Connecting is false right after the request")
		}
		for range 500 {
			c, err := f.Connecting()
			if !c {
				return err
			}
			time.Sleep(2 * time.Millisecond)
		}
		t.Fatal("still connecting")
		return nil
	}
	a.Change(func(a *sim.Adapter) { a.ReplyLag = 20 * time.Millisecond })
	f.StartConnect("a")
	if err := finish(); err != nil || !f.Connected() {
		t.Errorf("connect: %v", err)
	}
	f.Disconnect("a")
	a.Change(func(a *sim.Adapter) { a.Silent = true })
	f.StartConnect("a")
	if err := finish(); err == nil || f.Connected() {
		t.Error("connected to a silent adapter")
	}
}

func TestConnectionRequestsRunInOrder(t *testing.T) {
	a, f := setup(t)
	a.Change(func(a *sim.Adapter) { a.ReplyLag = 20 * time.Millisecond })
	settle := func() {
		t.Helper()
		for range 500 {
			if c, _ := f.Connecting(); !c {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("still connecting")
	}

	f.StartConnect("a")
	f.StartDisconnect("a")
	settle()
	if f.Connected() {
		t.Error("a disconnect during a connect was ignored")
	}

	if err := f.Connect("a"); err != nil {
		t.Fatal(err)
	}
	f.StartDisconnect("a")
	f.StartConnect("b")
	settle()
	if !f.Connected() || !f.OnlyUser("b") {
		t.Error("a disconnect undid a later connect")
	}
	f.DisconnectAll()

	f.StartConnect("a")
	f.DisconnectAll()
	if f.Connected() {
		t.Error("DisconnectAll left the port open")
	}
}

func TestLensRemovedDuringCalibration(t *testing.T) {
	a, f := connected(t)
	if err := f.Calibrate(); err != nil {
		t.Fatal(err)
	}
	a.Change(func(a *sim.Adapter) { a.NoLens = true })
	time.Sleep(600 * time.Millisecond)
	before := len(a.Commands())
	time.Sleep(300 * time.Millisecond)
	if n := len(a.Commands()) - before; n != 0 {
		t.Errorf("still polling: %d commands", n)
	}
}

func TestUnplugAndReconnect(t *testing.T) {
	a, f := connected(t)
	a.Change(func(a *sim.Adapter) { a.Unplugged = true })
	if _, err := f.Position(); number(err) != focuser.NotConnected {
		t.Errorf("unplugged: %v", err)
	}
	if f.Connected() {
		t.Error("still connected after unplugging")
	}
	a.Change(func(a *sim.Adapter) { a.Unplugged = false })
	if err := f.Connect("test"); err != nil {
		t.Fatal(err)
	}
	expectPosition(t, f, 0)
}

func TestLensErrors(t *testing.T) {
	a, f := connected(t)
	a.Change(func(a *sim.Adapter) { a.Manual = true })
	if err := f.Move(10); number(err) != focuser.DriverError {
		t.Errorf("manual focus: %v", err)
	}
	a.Change(func(a *sim.Adapter) { a.NoLens = true })
	if err := f.Move(10); number(err) != focuser.DriverError {
		t.Errorf("no lens: %v", err)
	}
	if !f.Connected() {
		t.Error("a missing lens closed the port")
	}
}
