package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeServiceRunner struct {
	calls []string
	fn    func(name string, args ...string) ([]byte, error)
}

func (f *fakeServiceRunner) Run(name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	if f.fn != nil {
		return f.fn(name, args...)
	}
	return nil, nil
}

func TestServiceLinuxInstallStatusUninstall(t *testing.T) {
	home := t.TempDir()
	var out, errBuf bytes.Buffer
	r := &fakeServiceRunner{fn: func(name string, args ...string) ([]byte, error) {
		if name == "systemctl" && len(args) >= 2 && args[1] == "is-active" {
			return []byte("active\n"), nil
		}
		return nil, nil
	}}
	env := serviceEnv{
		goos:    "linux",
		homeDir: home,
		exePath: "/usr/local/bin/lana",
		pathEnv: "/usr/bin:/bin",
		runner:  r,
		stdout:  &out,
		stderr:  &errBuf,
		getUID:  func() int { return 1000 },
	}
	if code := runService("install", env); code != 0 {
		t.Fatalf("install code=%d stderr=%s", code, errBuf.String())
	}
	unit := filepath.Join(home, ".config", "systemd", "user", "lana.service")
	data, err := os.ReadFile(unit)
	if err != nil {
		t.Fatalf("read unit: %v", err)
	}
	if !strings.Contains(string(data), "ExecStart=/usr/local/bin/lana daemon") || !strings.Contains(string(data), "Restart=on-failure") {
		t.Fatalf("unexpected unit:\n%s", data)
	}
	out.Reset()
	if code := runService("status", env); code != 0 {
		t.Fatalf("status code=%d", code)
	}
	if got := out.String(); !strings.Contains(got, "installed\nrunning\n"+unit) {
		t.Fatalf("unexpected status:\n%s", got)
	}
	if code := runService("uninstall", env); code != 0 {
		t.Fatalf("uninstall code=%d", code)
	}
	if _, err := os.Stat(unit); !os.IsNotExist(err) {
		t.Fatalf("unit should be removed")
	}
}

func TestServiceDarwinInstallStatusUninstall(t *testing.T) {
	home := t.TempDir()
	var out, errBuf bytes.Buffer
	r := &fakeServiceRunner{fn: func(name string, args ...string) ([]byte, error) {
		if name == "launchctl" && len(args) >= 1 && args[0] == "print" {
			return []byte("state = running\n"), nil
		}
		return nil, nil
	}}
	env := serviceEnv{
		goos:    "darwin",
		homeDir: home,
		exePath: "/Applications/Lana.app/Contents/MacOS/lana",
		pathEnv: "/opt/homebrew/bin:/usr/bin",
		runner:  r,
		stdout:  &out,
		stderr:  &errBuf,
		getUID:  func() int { return 501 },
	}
	if code := runService("install", env); code != 0 {
		t.Fatalf("install code=%d stderr=%s", code, errBuf.String())
	}
	plist := filepath.Join(home, "Library", "LaunchAgents", "dev.lana.daemon.plist")
	data, err := os.ReadFile(plist)
	if err != nil {
		t.Fatalf("read plist: %v", err)
	}
	if !strings.Contains(string(data), "<string>dev.lana.daemon</string>") || !strings.Contains(string(data), env.exePath) {
		t.Fatalf("unexpected plist:\n%s", data)
	}
	out.Reset()
	if code := runService("status", env); code != 0 {
		t.Fatalf("status code=%d", code)
	}
	if got := out.String(); !strings.Contains(got, "installed\nrunning\n"+plist) {
		t.Fatalf("unexpected status:\n%s", got)
	}
	if code := runService("bad", env); code != 2 {
		t.Fatalf("bad action code=%d, want 2", code)
	}
	if code := runService("uninstall", env); code != 0 {
		t.Fatalf("uninstall code=%d", code)
	}
	if _, err := os.Stat(plist); !os.IsNotExist(err) {
		t.Fatalf("plist should be removed")
	}
}
