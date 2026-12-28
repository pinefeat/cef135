package alpaca

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pinefeat/cef135/Alpaca/cef"
	"github.com/pinefeat/cef135/Alpaca/config"
	"github.com/pinefeat/cef135/Alpaca/focuser"
	"github.com/pinefeat/cef135/Alpaca/sim"
)

const base = "/api/v1/focuser/0/"

func start(t *testing.T) (*Server, string) {
	t.Helper()
	file, err := config.Load(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	a := sim.New()
	f := focuser.New(func() (cef.Port, error) { return a.Open() }, 100*time.Millisecond)
	s := &Server{Focuser: f, Config: file, Version: "1.0"}
	web := httptest.NewServer(s.Handler())
	t.Cleanup(web.Close)
	t.Cleanup(f.DisconnectAll)
	return s, web.URL
}

func send(t *testing.T, method, address string, form string, header ...string) (int, string) {
	t.Helper()
	r, err := http.NewRequest(method, address, strings.NewReader(form))
	if err != nil {
		t.Fatal(err)
	}
	if method != http.MethodGet {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for i := 0; i < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(body)
}

func call(t *testing.T, method, address, form string) map[string]any {
	t.Helper()
	status, body := send(t, method, address, form)
	if status != 200 {
		t.Fatalf("%s %s %s: %d %s", method, address, form, status, body)
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("%s: %v", body, err)
	}
	return v
}

func TestDeviceAPI(t *testing.T) {
	_, host := start(t)
	api := host + base
	if v := call(t, "GET", api+"position", ""); v["ErrorNumber"] != 1031.0 || v["Value"] != nil {
		t.Errorf("position while disconnected: %v", v)
	}
	v := call(t, "PUT", api+"connected", "Connected=TRUE&ClientID=5&ClientTransactionID=77")
	if v["ErrorNumber"] != 0.0 || v["ClientTransactionID"] != 77.0 || v["ServerTransactionID"] != 2.0 {
		t.Errorf("connect: %v", v)
	}
	// False and zero values must not be left out of the reply.
	for name, want := range map[string]any{
		"connected": true, "absolute": true, "tempcomp": false, "position": 0.0,
		"maxstep": 1203.0, "interfaceversion": 4.0, "ismoving": false, "connecting": false,
	} {
		if v := call(t, "GET", api+name+"?clientTRANSACTIONid=8", ""); v["Value"] != want || v["ClientTransactionID"] != 8.0 {
			t.Errorf("%s: %v, want %v", name, v, want)
		}
	}
	for form, name := range map[string]string{"": "halt", "TempComp=true": "tempcomp", "Command=a&Raw=false": "commandbool"} {
		if v := call(t, "PUT", api+name, form); v["ErrorNumber"] != 1024.0 {
			t.Errorf("%s: %v", name, v)
		}
	}
	if v := call(t, "PUT", api+"action", "Action=SetAperture&Parameters=5,6"); v["ErrorNumber"] != 1025.0 {
		t.Errorf("SetAperture 5,6: %v", v)
	}
	if v := call(t, "PUT", api+"action", "Action=getaperturerange&Parameters="); v["Value"] != "3.5-22.6" {
		t.Errorf("GetApertureRange: %v", v)
	}
	if v := call(t, "GET", api+"devicestate", ""); len(v["Value"].([]any)) != 3 {
		t.Errorf("devicestate: %v", v)
	}
}

func TestMalformedRequests(t *testing.T) {
	_, host := start(t)
	for _, tc := range [][3]string{
		{"GET", "/api/v1/focuser/0/Position", ""},
		{"GET", "/api/v1/focuser/1/position", ""},
		{"GET", "/api/v2/focuser/0/position", ""},
		{"GET", "/api/v1/camera/0/position", ""},
		{"GET", "/api/v1/focuser/0/position/", ""},
		{"GET", "/api/v1/focuser/0/move", ""},
		{"POST", base + "move", "Position=1"},
		{"GET", base + "name?ClientID=-1", ""},
		{"GET", base + "name?ClientTransactionID=x", ""},
		{"PUT", base + "move", ""},
		{"PUT", base + "move", "position=1"},
		{"PUT", base + "move", "Position=1.5"},
		{"PUT", base + "move", "Position=3000000000"},
		{"PUT", base + "move?Position=1", ""},
		{"PUT", base + "connected", "Connected=1"},
		{"PUT", base + "action", "Action=Calibrate"},
		{"GET", "/management/v2/description", ""},
		{"PUT", "/management/apiversions", ""},
	} {
		if status, body := send(t, tc[0], host+tc[1], tc[2]); status != 400 {
			t.Errorf("%v: %d %s", tc, status, body)
		}
	}
}

func TestManagement(t *testing.T) {
	s, host := start(t)
	v := call(t, "GET", host+"/management/v1/configureddevices", "")
	d := v["Value"].([]any)[0].(map[string]any)
	if d["UniqueID"] != s.Config.Settings().UniqueID || d["DeviceType"] != "Focuser" || d["DeviceNumber"] != 0.0 {
		t.Errorf("configureddevices: %v", v)
	}
	if v := call(t, "GET", host+"/management/apiversions", ""); v["Value"].([]any)[0] != 1.0 {
		t.Errorf("apiversions: %v", v)
	}
}

func TestSetupPage(t *testing.T) {
	s, host := start(t)
	for _, path := range []string{mainSetup, deviceSetup} {
		if status, body := send(t, "GET", host+path, ""); status != 200 || !strings.Contains(body, manufacturer) {
			t.Errorf("%s: %d", path, status)
		}
	}
	if status, _ := send(t, "GET", host+"/setup/v1/focuser/1/setup", ""); status != 403 {
		t.Errorf("setup page of a missing device: %d", status)
	}
	post := func(form url.Values) string {
		t.Helper()
		status, body := send(t, "POST", host+deviceSetup, form.Encode())
		if status != 200 {
			t.Fatalf("%v: %d %s", form, status, body)
		}
		return body
	}
	if body := post(url.Values{"command": {"connect"}}); !strings.Contains(body, "<dd>1203</dd>") {
		t.Error("the page doesn't show the focus range")
	}
	if _, body := send(t, "GET", host+mainSetup, ""); !strings.Contains(body, ">Disconnect</button>") {
		t.Error("no plain Disconnect button when only the page is connected")
	}
	call(t, "PUT", host+base+"connected", "Connected=true&ClientID=5")
	if _, body := send(t, "GET", host+mainSetup, ""); !strings.Contains(body, ">Disconnect all (2 clients)</button>") {
		t.Error("the button doesn't say that it disconnects others")
	}
	if body := post(url.Values{"command": {"aperture"}, "aperture": {"99"}}); !strings.Contains(body, "out of range") {
		t.Error("no error for a bad aperture")
	}
	if body := post(url.Values{"command": {"calibrate"}}); !strings.Contains(body, "Calibration started") {
		t.Error("no message after calibrating")
	}
	// Status updates must leave the notice alone; showing it must use it up.
	s.notice.Store(&notice{message: "a notice"})
	for _, want := range []struct {
		query string
		shown bool
	}{{"?update", false}, {"", true}, {"", false}} {
		_, body := send(t, "GET", host+deviceSetup+want.query, "")
		if strings.Contains(body, "a notice") != want.shown {
			t.Errorf("%q: notice shown = %v", want.query, !want.shown)
		}
	}
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := noRedirect.PostForm(host+deviceSetup, url.Values{"command": {"connect"}})
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != deviceSetup {
		t.Errorf("a refresh would repeat the command: %d", res.StatusCode)
	}
	post(url.Values{"command": {"save"}, "serialPort": {"<COM3>"}, "httpPort": {"8080"}, "discoveryPort": {"32227"}})
	if c := s.Config.Settings(); c.SerialPort != "<COM3>" || c.HTTPPort != 8080 {
		t.Errorf("settings = %+v", c)
	}
	if _, body := send(t, "GET", host+mainSetup, ""); strings.Contains(body, "<COM3>") {
		t.Error("settings are not escaped in the page")
	}
	status, _ := send(t, "POST", host+mainSetup, "command=disconnect", "Origin", "http://elsewhere.example")
	if status != 403 || !s.Focuser.Connected() {
		t.Errorf("another web site could submit the form: %d", status)
	}
}

func TestDiscovery(t *testing.T) {
	free, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := free.LocalAddr().(*net.UDPAddr).Port
	free.Close()
	d, err := StartDiscovery(port, 4567, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	other, err := StartDiscovery(port, 4568, true)
	if err != nil {
		t.Fatalf("the port can't be shared: %v", err)
	}
	other.Close()

	c, err := net.Dial("udp4", (&net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	c.Write([]byte("something else"))
	c.Write([]byte(discoveryMessage))
	buf := make([]byte, 100)
	n, err := c.Read(buf)
	if string(buf[:n]) != `{"AlpacaPort":4567}` {
		t.Errorf("answer = %q, %v", buf[:n], err)
	}
}

func TestConnectSavesChosenPort(t *testing.T) {
	s, host := start(t)
	const port = "/dev/cu.usbmodem2101"
	_, body := send(t, "POST", host+mainSetup, url.Values{"command": {"connect"}, "serialPort": {port}}.Encode())
	if !strings.Contains(body, "<option selected>"+port+"</option>") {
		t.Errorf("the chosen port is not selected: %s", body)
	}
	if got := s.Config.Settings().SerialPort; got != port {
		t.Errorf("saved port %q, want %q", got, port)
	}
	// Without a port in the request, the saved one is kept.
	send(t, "POST", host+mainSetup, "command=connect")
	if got := s.Config.Settings().SerialPort; got != port {
		t.Errorf("saved port %q, want %q", got, port)
	}
}
