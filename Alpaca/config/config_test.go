package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSettingsSurviveReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "config.json")
	f, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	id := f.Settings().UniqueID
	if len(id) != 36 {
		t.Errorf("unique ID = %q", id)
	}
	err = f.Update(func(s *Settings) { s.SerialPort, s.UniqueID = "COM3", "changed" })
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Update(func(s *Settings) { s.HTTPPort = 0 }); err == nil {
		t.Error("accepted HTTP port 0")
	}
	f, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	want := Settings{SerialPort: "COM3", HTTPPort: 11111, DiscoveryPort: 32227, UniqueID: id}
	if f.Settings() != want {
		t.Errorf("settings = %+v, want %+v", f.Settings(), want)
	}
}

func TestLoadRejectsBadFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	for _, text := range []string{"{", `{"httpPort": 70000}`, `{"bindAddress": "here"}`} {
		os.WriteFile(path, []byte(text), 0o644)
		if _, err := Load(path); err == nil {
			t.Errorf("accepted %s", text)
		}
	}
}
