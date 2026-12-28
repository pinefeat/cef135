package alpaca

import (
	_ "embed"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/pinefeat/cef135/Alpaca/cef"
	"github.com/pinefeat/cef135/Alpaca/config"
	"github.com/pinefeat/cef135/Alpaca/focuser"
)

const (
	mainSetup   = "/setup"
	deviceSetup = "/setup/v1/focuser/0/setup"

	setupUser = "setup page"
)

//go:embed setup.html
var setupHTML string

var setupPage = template.Must(template.New("setup").Parse(setupHTML))

// notice is the outcome of a command given on the setup page.
type notice struct{ message, err string }

type setupData struct {
	Name, Manufacturer, Version string
	Settings                    config.Settings
	ConfigPath                  string
	Overridden                  string
	Ports                       []string
	Message, Error              string

	Connected bool
	Users     int
	OnlyUser  bool // only the setup page is connected
	Firmware  string
	Position  string
	MaxStep   string
	Aperture  string
	Moving    bool
}

// setupHandler serves the main and device setup pages. There is only one
// device, so both URLs show the same page.
func (s *Server) setupHandler() http.Handler {
	// Alpaca has no login, but at least other web sites open in the user's
	// browser can't submit these forms.
	return http.NewCrossOriginProtection().Handler(http.HandlerFunc(s.serveSetup))
}

func (s *Server) serveSetup(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != mainSetup && r.URL.Path != deviceSetup {
		http.Error(w, "there is no setup page for this device", http.StatusForbidden)
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
	case http.MethodPost:
		var n notice
		err := r.ParseForm()
		if err == nil {
			n.message, err = s.setupCommand(r)
		}
		if err != nil {
			log.Printf("%s setup page: %v", r.RemoteAddr, err)
			n.err = err.Error()
		}
		s.notice.Store(&n)
		// Redirect, so that refreshing the page doesn't repeat the command.
		http.Redirect(w, r, r.URL.Path, http.StatusSeeOther)
		return
	default:
		http.Error(w, "unsupported method", http.StatusForbidden)
		return
	}
	update := r.URL.Query().Has("update")
	data := s.setupData(!update)
	// The page's own status updates must not use up the notice.
	if !update {
		if n := s.notice.Swap(nil); n != nil {
			data.Message, data.Error = n.message, n.err
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := setupPage.Execute(w, data); err != nil {
		log.Printf("setup page: %v", err)
	}
}

func (s *Server) setupCommand(r *http.Request) (string, error) {
	switch command := r.PostForm.Get("command"); command {
	case "connect":
		// Use the port chosen on the page, even if it wasn't saved first.
		if port := strings.TrimSpace(r.PostForm.Get("serialPort")); r.PostForm.Has("serialPort") &&
			port != s.Config.Settings().SerialPort {
			err := s.Config.Update(func(c *config.Settings) { c.SerialPort = port })
			if err != nil {
				return "", err
			}
		}
		return "Connected.", s.Focuser.Connect(setupUser)
	case "disconnect":
		s.Focuser.DisconnectAll()
		return "Disconnected.", nil
	case "calibrate":
		return "Calibration started.",
			s.Focuser.Calibrate()
	case "aperture":
		f := strings.TrimSpace(r.PostForm.Get("aperture"))
		return "Aperture set to f/" + f + ".", s.Focuser.SetAperture(f)
	case "save":
		return s.saveSettings(r)
	default:
		return "", fmt.Errorf("unknown command %q", command)
	}
}

func (s *Server) saveSettings(r *http.Request) (string, error) {
	httpPort, err := strconv.Atoi(strings.TrimSpace(r.PostForm.Get("httpPort")))
	if err != nil {
		return "", fmt.Errorf("the HTTP port must be a number")
	}
	discoveryPort, err := strconv.Atoi(strings.TrimSpace(r.PostForm.Get("discoveryPort")))
	if err != nil {
		return "", fmt.Errorf("the discovery port must be a number")
	}
	old := s.Config.Settings()
	err = s.Config.Update(func(c *config.Settings) {
		c.SerialPort = strings.TrimSpace(r.PostForm.Get("serialPort"))
		c.BindAddress = strings.TrimSpace(r.PostForm.Get("bindAddress"))
		c.HTTPPort = httpPort
		c.DiscoveryPort = discoveryPort
	})
	if err != nil {
		return "", err
	}
	message := "Settings saved."
	now := s.Config.Settings()
	if now.SerialPort != old.SerialPort && s.Focuser.Connected() {
		message += " Disconnect and connect again to use the new serial port."
	}
	now.SerialPort = old.SerialPort
	if now != old {
		message += " Restart the driver to apply the network settings."
	}
	return message, nil
}

func (s *Server) setupData(listPorts bool) setupData {
	var ports []string
	if listPorts {
		var err error
		if ports, err = cef.SerialPorts(); err != nil {
			log.Printf("cannot list serial ports: %v", err)
		}
	}
	settings := s.Config.Settings()
	if settings.SerialPort != "" && !slices.Contains(ports, settings.SerialPort) {
		ports = append(ports, settings.SerialPort)
	}
	data := setupData{
		Name: deviceName, Manufacturer: manufacturer, Version: s.Version,
		Settings: settings, ConfigPath: s.Config.Path(),
		Overridden: strings.Join(s.Overridden, ", "), Ports: ports,
		Connected: s.Focuser.Connected(),
	}
	if !data.Connected {
		return data
	}
	show := func(n int, err error) string {
		if err != nil {
			return focuser.Describe(err).Message
		}
		return strconv.Itoa(n)
	}
	data.Users = s.Focuser.Users()
	data.OnlyUser = s.Focuser.OnlyUser(setupUser)
	data.Firmware = s.Focuser.Firmware()
	var err error
	if data.Moving, err = s.Focuser.IsMoving(); err != nil {
		// Don't hold up other clients by waiting for more replies.
		message := focuser.Describe(err).Message
		data.Position, data.MaxStep, data.Aperture = message, message, message
		return data
	}
	data.Position = show(s.Focuser.Position())
	data.MaxStep = show(s.Focuser.MaxStep())
	if data.Aperture, err = s.Focuser.ApertureRange(); err != nil {
		data.Aperture = focuser.Describe(err).Message
	}
	return data
}
