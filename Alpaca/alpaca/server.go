// Package alpaca serves a focuser over the ASCOM Alpaca protocol: the device
// and management APIs, the setup pages and discovery. See
// https://ascom-standards.org/api/
package alpaca

import (
	"encoding/json"
	"fmt"
	"log"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/pinefeat/cef135/Alpaca/config"
	"github.com/pinefeat/cef135/Alpaca/focuser"
)

const (
	deviceName   = "Pinefeat EF / EF-S Lens Controller"
	manufacturer = "Pinefeat"
	description  = "Pinefeat cef135 EF / EF-S lens controller"

	maxBody = 64 << 10
)

// Server answers HTTP requests for one focuser.
type Server struct {
	Focuser *focuser.Focuser
	Config  *config.File
	Version string // "n.n"
	Verbose bool   // log reads as well as commands
	// Overridden lists settings given on the command line, for the setup page.
	Overridden []string

	transactions atomic.Uint32
	notice       atomic.Pointer[notice] // for the next view of the setup page
}

// Handler returns the handler for all of the server's URLs.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/", s.serveDevice)
	mux.HandleFunc("/management/", s.serveManagement)
	mux.Handle("/setup", s.setupHandler())
	mux.Handle("/setup/", s.setupHandler())
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/setup", http.StatusFound)
			return
		}
		badRequest(w, "unknown URL %s", r.URL.Path)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		mux.ServeHTTP(w, r)
	})
}

func badRequest(w http.ResponseWriter, format string, args ...any) {
	http.Error(w, fmt.Sprintf(format, args...), http.StatusBadRequest)
}

// request holds the parameters of an API request.
type request struct {
	values     url.Values
	ignoreCase bool
	clientID   uint32
	clientTxID uint32
}

// parseRequest reads the parameters: from the query for GET, where names are
// not case sensitive, and from the form body for PUT, where they are.
func parseRequest(r *http.Request) (*request, error) {
	req := &request{}
	switch r.Method {
	case http.MethodGet:
		q, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			return nil, err
		}
		req.values, req.ignoreCase = q, true
	case http.MethodPut:
		if ct := r.Header.Get("Content-Type"); ct != "" {
			mt, _, err := mime.ParseMediaType(ct)
			if err != nil || mt != "application/x-www-form-urlencoded" {
				return nil, fmt.Errorf("unsupported content type %q", ct)
			}
		}
		if err := r.ParseForm(); err != nil {
			return nil, err
		}
		req.values = r.PostForm
	default:
		return nil, fmt.Errorf("unsupported method %s", r.Method)
	}
	var err error
	if req.clientID, err = req.id("ClientID"); err != nil {
		return nil, err
	}
	req.clientTxID, err = req.id("ClientTransactionID")
	return req, err
}

func (r *request) get(name string) (string, bool) {
	for key, v := range r.values {
		if len(v) > 0 && (key == name || r.ignoreCase && strings.EqualFold(key, name)) {
			return v[0], true
		}
	}
	return "", false
}

func (r *request) id(name string) (uint32, error) {
	text, ok := r.get(name)
	if !ok {
		return 0, nil
	}
	n, err := strconv.ParseUint(text, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("%s %q is not an unsigned 32-bit integer", name, text)
	}
	return uint32(n), nil
}

func (r *request) required(name string) (string, error) {
	text, ok := r.get(name)
	if !ok {
		return "", fmt.Errorf("parameter %s is missing", name)
	}
	return text, nil
}

func (r *request) boolean(name string) (bool, error) {
	text, err := r.required(name)
	if err != nil {
		return false, err
	}
	switch strings.ToLower(text) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, fmt.Errorf("parameter %s must be true or false, not %q", name, text)
}

func (r *request) integer(name string) (int, error) {
	text, err := r.required(name)
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(text, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("parameter %s must be a 32-bit integer, not %q", name, text)
	}
	return int(n), nil
}

// user names the client in the focuser's list of connected clients.
func (r *request) user() string { return "client " + strconv.FormatUint(uint64(r.clientID), 10) }

type response struct {
	Value               any `json:",omitempty"`
	ClientTransactionID uint32
	ServerTransactionID uint32
	ErrorNumber         int
	ErrorMessage        string
}

func (s *Server) reply(w http.ResponseWriter, req *request, value any, err error) {
	res := response{
		Value:               value,
		ClientTransactionID: req.clientTxID,
		ServerTransactionID: s.transactions.Add(1),
	}
	if err != nil {
		e := focuser.Describe(err)
		res.Value, res.ErrorNumber, res.ErrorMessage = nil, e.Number, e.Message
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(res)
}

// badParameter marks errors that mean the request itself was malformed.
type badParameter struct{ error }

// parameter returns f(name), with any error marked as a badParameter.
func parameter[T any](f func(string) (T, error), name string) (T, error) {
	v, err := f(name)
	if err != nil {
		err = badParameter{err}
	}
	return v, err
}

type method func(*Server, *request) (any, error)

func (s *Server) serveDevice(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if len(parts) != 5 || parts[0] != "api" || parts[1] != "v1" ||
		parts[2] != "focuser" || parts[3] != "0" {
		badRequest(w, "unknown URL %s: this device is at /api/v1/focuser/0/", r.URL.Path)
		return
	}
	call, ok := methods[r.Method+" "+parts[4]]
	if !ok {
		badRequest(w, "focusers have no %s method %q", r.Method, parts[4])
		return
	}
	req, err := parseRequest(r)
	if err != nil {
		badRequest(w, "%v", err)
		return
	}
	value, err := call(s, req)
	if bad, ok := err.(badParameter); ok {
		badRequest(w, "%v", bad.error)
		return
	}
	if s.Verbose || r.Method == http.MethodPut {
		outcome := "ok"
		if err != nil {
			outcome = err.Error()
		}
		log.Printf("%s client %d transaction %d: %s %s: %s",
			r.RemoteAddr, req.clientID, req.clientTxID, r.Method, parts[4], outcome)
	}
	s.reply(w, req, value, err)
}

// always is a property that can be read while disconnected.
func always(value func(*Server) any) method {
	return func(s *Server, _ *request) (any, error) { return value(s), nil }
}

// fixed is a property that needs a connection but not the adapter.
func fixed(value any) method {
	return func(s *Server, _ *request) (any, error) { return value, s.Focuser.CheckConnected() }
}

func unsupported(name string) method {
	return func(s *Server, _ *request) (any, error) { return nil, s.Focuser.NotSupported(name) }
}

// passthrough is a deprecated CommandXXX method: not supported, but its
// parameters are still checked.
func passthrough(name string) method {
	return func(s *Server, r *request) (any, error) {
		if _, err := parameter(r.required, "Command"); err != nil {
			return nil, err
		}
		if _, err := parameter(r.boolean, "Raw"); err != nil {
			return nil, err
		}
		return nil, s.Focuser.NotSupported(name)
	}
}

var methods = map[string]method{
	"GET absolute":          fixed(true),
	"GET tempcomp":          fixed(false),
	"GET tempcompavailable": fixed(false),
	"GET stepsize":          unsupported("StepSize"),
	"GET temperature":       unsupported("Temperature"),
	"GET ismoving":          func(s *Server, _ *request) (any, error) { return s.Focuser.IsMoving() },
	"GET position":          func(s *Server, _ *request) (any, error) { return s.Focuser.Position() },
	"GET maxstep":           func(s *Server, _ *request) (any, error) { return s.Focuser.MaxStep() },
	"GET maxincrement":      func(s *Server, _ *request) (any, error) { return s.Focuser.MaxStep() },
	"PUT halt":              func(s *Server, _ *request) (any, error) { return nil, s.Focuser.Halt() },
	"PUT move": func(s *Server, r *request) (any, error) {
		position, err := parameter(r.integer, "Position")
		if err != nil {
			return nil, err
		}
		return nil, s.Focuser.Move(position)
	},
	"PUT tempcomp": func(s *Server, r *request) (any, error) {
		if _, err := parameter(r.boolean, "TempComp"); err != nil {
			return nil, err
		}
		return nil, s.Focuser.NotSupported("TempComp")
	},

	"GET name":             always(func(*Server) any { return deviceName }),
	"GET description":      always(func(*Server) any { return description }),
	"GET driverversion":    always(func(s *Server) any { return s.Version }),
	"GET driverinfo":       always(func(s *Server) any { return "Alpaca driver for the " + description + ", version " + s.Version }),
	"GET interfaceversion": always(func(*Server) any { return 4 }),
	"GET supportedactions": always(func(*Server) any { return focuser.Actions }),
	"GET connected":        always(func(s *Server) any { return s.Focuser.Connected() }),
	"GET connecting":       func(s *Server, _ *request) (any, error) { return s.Focuser.Connecting() },
	"GET devicestate":      deviceState,

	"PUT connect": func(s *Server, r *request) (any, error) {
		s.Focuser.StartConnect(r.user())
		return nil, nil
	},
	"PUT disconnect": func(s *Server, r *request) (any, error) {
		s.Focuser.StartDisconnect(r.user())
		return nil, nil
	},
	"PUT connected": func(s *Server, r *request) (any, error) {
		connect, err := parameter(r.boolean, "Connected")
		if err != nil {
			return nil, err
		}
		if connect {
			return nil, s.Focuser.Connect(r.user())
		}
		s.Focuser.Disconnect(r.user())
		return nil, nil
	},
	"PUT action": func(s *Server, r *request) (any, error) {
		name, err := parameter(r.required, "Action")
		if err != nil {
			return nil, err
		}
		parameters, err := parameter(r.required, "Parameters")
		if err != nil {
			return nil, err
		}
		return s.Focuser.Action(name, parameters)
	},
	"PUT commandblind":  passthrough("CommandBlind"),
	"PUT commandbool":   passthrough("CommandBool"),
	"PUT commandstring": passthrough("CommandString"),
}

type stateValue struct {
	Name  string
	Value any
}

// deviceState returns the operational values that can be read now. ASCOM asks
// for values that fail to be left out.
func deviceState(s *Server, _ *request) (any, error) {
	if err := s.Focuser.CheckConnected(); err != nil {
		return nil, err
	}
	state := []stateValue{}
	if moving, err := s.Focuser.IsMoving(); err == nil {
		state = append(state, stateValue{"IsMoving", moving})
	}
	if position, err := s.Focuser.Position(); err == nil {
		state = append(state, stateValue{"Position", position})
	}
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	return append(state, stateValue{"TimeStamp", now}), nil
}

func (s *Server) serveManagement(w http.ResponseWriter, r *http.Request) {
	var value any
	switch r.URL.Path {
	case "/management/apiversions":
		value = []int{1}
	case "/management/v1/description":
		value = map[string]string{
			"ServerName":          "Pinefeat cef135 Alpaca driver",
			"Manufacturer":        manufacturer,
			"ManufacturerVersion": s.Version,
			"Location":            "",
		}
	case "/management/v1/configureddevices":
		value = []map[string]any{{
			"DeviceName":   deviceName,
			"DeviceType":   "Focuser",
			"DeviceNumber": 0,
			"UniqueID":     s.Config.Settings().UniqueID,
		}}
	default:
		badRequest(w, "unknown URL %s", r.URL.Path)
		return
	}
	if r.Method != http.MethodGet {
		badRequest(w, "unsupported method %s", r.Method)
		return
	}
	req, err := parseRequest(r)
	if err != nil {
		badRequest(w, "%v", err)
		return
	}
	s.reply(w, req, value, nil)
}
