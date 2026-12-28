// Command cef135-alpaca is an ASCOM Alpaca focuser driver for the Pinefeat
// cef135 EF / EF-S lens controller.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/pinefeat/cef135/Alpaca/alpaca"
	"github.com/pinefeat/cef135/Alpaca/cef"
	"github.com/pinefeat/cef135/Alpaca/config"
	"github.com/pinefeat/cef135/Alpaca/focuser"
	"github.com/pinefeat/cef135/Alpaca/sim"
)

const version = "1.0"

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	var given config.Settings
	configPath := flag.String("config", "", "settings `file` (default: in your configuration folder)")
	flag.StringVar(&given.SerialPort, "serial-port", "", "the adapter's serial `port`, e.g. COM3 or /dev/ttyACM0")
	flag.IntVar(&given.HTTPPort, "http-port", 0, "HTTP `port` for Alpaca clients and the setup page")
	flag.IntVar(&given.DiscoveryPort, "discovery-port", 0, "UDP `port` for Alpaca discovery; 0 turns it off")
	flag.StringVar(&given.BindAddress, "bind", "", "IP `address` to listen on; 127.0.0.1 allows only this computer")
	simulate := flag.Bool("simulate", false, "use a simulated adapter instead of a serial port")
	verbose := flag.Bool("verbose", false, "log every request, not only commands")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if flag.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flag.Arg(0))
	}
	if *showVersion {
		fmt.Println("cef135-alpaca", version)
		return nil
	}

	if *configPath == "" {
		path, err := config.DefaultPath()
		if err != nil {
			return fmt.Errorf("%w: use -config to name a settings file", err)
		}
		*configPath = path
	}
	file, err := config.Load(*configPath)
	if err != nil {
		return fmt.Errorf("cannot load the settings: %w", err)
	}
	settings := file.Settings()
	var overridden []string
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "serial-port":
			settings.SerialPort = given.SerialPort
		case "http-port":
			settings.HTTPPort = given.HTTPPort
		case "discovery-port":
			settings.DiscoveryPort = given.DiscoveryPort
		case "bind":
			settings.BindAddress = given.BindAddress
		default:
			return
		}
		overridden = append(overridden, "-"+f.Name)
	})
	if err := settings.Validate(); err != nil {
		return err
	}

	open := func() (cef.Port, error) {
		name := given.SerialPort
		if name == "" {
			name = file.Settings().SerialPort // may have changed on the setup page
		}
		if name == "" {
			return nil, errors.New("no serial port is set: choose one on the driver's setup page")
		}
		return cef.OpenSerial(name)
	}
	if *simulate {
		log.Print("using a simulated adapter")
		adapter := sim.New()
		open = func() (cef.Port, error) { return adapter.Open() }
	}

	device := focuser.New(open, cef.DefaultTimeout)
	defer device.DisconnectAll()
	server := &alpaca.Server{
		Focuser: device, Config: file, Version: version,
		Verbose: *verbose, Overridden: overridden,
	}

	listener, err := net.Listen("tcp", net.JoinHostPort(settings.BindAddress, strconv.Itoa(settings.HTTPPort)))
	if err != nil {
		return fmt.Errorf("cannot start the HTTP server: %w", err)
	}
	host := settings.BindAddress
	if ip := net.ParseIP(host); ip == nil || ip.IsUnspecified() {
		host = "localhost"
	}
	log.Printf("setup page: http://%s/setup", net.JoinHostPort(host, strconv.Itoa(settings.HTTPPort)))

	if settings.DiscoveryPort != 0 {
		local := net.ParseIP(settings.BindAddress).IsLoopback()
		d, err := alpaca.StartDiscovery(settings.DiscoveryPort, settings.HTTPPort, local)
		if err != nil {
			log.Printf("clients will have to be given this address, as discovery failed: %v", err)
		} else {
			defer d.Close()
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	web := &http.Server{Handler: server.Handler(), ReadHeaderTimeout: 10 * time.Second}
	failed := make(chan error, 1)
	go func() { failed <- web.Serve(listener) }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	log.Print("stopping")
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return web.Shutdown(shutdown)
}
