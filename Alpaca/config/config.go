// Package config stores the driver's settings in a JSON file.
package config

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sync"
)

// Settings are the user's settings.
type Settings struct {
	// SerialPort is the adapter's port, e.g. "COM3" or "/dev/ttyACM0".
	SerialPort string `json:"serialPort"`
	// BindAddress is the IP address to listen on; "" means all of them.
	BindAddress string `json:"bindAddress"`
	HTTPPort    int    `json:"httpPort"`
	// DiscoveryPort is the UDP port for Alpaca discovery; 0 turns it off.
	DiscoveryPort int `json:"discoveryPort"`
	// UniqueID identifies this device to clients and must never change.
	UniqueID string `json:"uniqueId"`
}

// Validate reports the first setting that can't be used.
func (s Settings) Validate() error {
	if s.HTTPPort < 1 || s.HTTPPort > 65535 {
		return fmt.Errorf("the HTTP port must be from 1 to 65535, not %d", s.HTTPPort)
	}
	if s.DiscoveryPort < 0 || s.DiscoveryPort > 65535 {
		return fmt.Errorf("the discovery port must be from 0 to 65535, not %d", s.DiscoveryPort)
	}
	if s.BindAddress != "" && net.ParseIP(s.BindAddress) == nil {
		return fmt.Errorf("the bind address must be an IP address, not %q", s.BindAddress)
	}
	return nil
}

// File is a settings file. It is safe for concurrent use.
type File struct {
	path     string
	mu       sync.Mutex
	settings Settings
}

// DefaultPath returns the settings file in the user's configuration folder.
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "pinefeat-cef135", "config.json"), nil
}

// Load reads a settings file, creating it if it doesn't exist.
func Load(path string) (*File, error) {
	f := &File{path: path, settings: Settings{HTTPPort: 11111, DiscoveryPort: 32227}}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		if err := json.Unmarshal(data, &f.settings); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	if err := f.settings.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if f.settings.UniqueID == "" {
		f.settings.UniqueID = newUUID()
		if err := f.save(f.settings); err != nil {
			return nil, err
		}
	}
	return f, nil
}

// Path returns the name of the settings file.
func (f *File) Path() string { return f.path }

// Settings returns the saved settings.
func (f *File) Settings() Settings {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.settings
}

// Update changes the settings and saves them. The unique ID is kept.
func (f *File) Update(change func(*Settings)) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.settings
	change(&s)
	s.UniqueID = f.settings.UniqueID
	if err := s.Validate(); err != nil {
		return err
	}
	if err := f.save(s); err != nil {
		return err
	}
	f.settings = s
	return nil
}

// save writes a new file and then renames it, so that a crash can't leave
// half a file behind.
func (f *File) save(s Settings) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f.path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(f.path), ".config-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(append(data, '\n'))
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), f.path)
}

func newUUID() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6] = b[6]&0x0f | 0x40 // version 4
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
