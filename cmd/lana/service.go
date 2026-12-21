package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	systemdUnitName = "lana.service"
	launchdLabel    = "dev.lana.daemon"
	launchdPlist    = "dev.lana.daemon.plist"
)

type serviceRunner interface {
	Run(name string, args ...string) ([]byte, error)
}

type execServiceRunner struct{}

func (execServiceRunner) Run(name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return buf.Bytes(), err
}

type serviceEnv struct {
	goos    string
	homeDir string
	exePath string
	pathEnv string
	runner  serviceRunner
	stdout  io.Writer
	stderr  io.Writer
	getUID  func() int
}

func defaultServiceEnv() (serviceEnv, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return serviceEnv{}, err
	}
	exe, err := os.Executable()
	if err != nil {
		return serviceEnv{}, err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	if abs, err := filepath.Abs(exe); err == nil {
		exe = abs
	}
	return serviceEnv{
		goos:    runtime.GOOS,
		homeDir: home,
		exePath: exe,
		pathEnv: os.Getenv("PATH"),
		runner:  execServiceRunner{},
		stdout:  os.Stdout,
		stderr:  os.Stderr,
		getUID:  os.Getuid,
	}, nil
}

func cmdService(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: lana service install|uninstall|status")
		return 2
	}
	env, err := defaultServiceEnv()
	if err != nil {
		fmt.Fprintf(os.Stderr, "lana service: %v\n", err)
		return 1
	}
	return runService(args[0], env)
}

func runService(action string, env serviceEnv) int {
	switch env.goos {
	case "linux", "darwin":
	default:
		_, _ = fmt.Fprintf(env.stderr, "lana service: unsupported OS %q (linux and darwin only)\n", env.goos)
		return 1
	}
	switch action {
	case "install":
		if err := serviceInstall(env); err != nil {
			_, _ = fmt.Fprintf(env.stderr, "lana service install: %v\n", err)
			return 1
		}
		return 0
	case "uninstall":
		if err := serviceUninstall(env); err != nil {
			_, _ = fmt.Fprintf(env.stderr, "lana service uninstall: %v\n", err)
			return 1
		}
		return 0
	case "status":
		if err := serviceStatus(env); err != nil {
			_, _ = fmt.Fprintf(env.stderr, "lana service status: %v\n", err)
			return 1
		}
		return 0
	default:
		_, _ = fmt.Fprintln(env.stderr, "usage: lana service install|uninstall|status")
		return 2
	}
}

func serviceUnitPath(env serviceEnv) string {
	if env.goos == "darwin" {
		return filepath.Join(env.homeDir, "Library", "LaunchAgents", launchdPlist)
	}
	return filepath.Join(env.homeDir, ".config", "systemd", "user", systemdUnitName)
}

func renderSystemdUnit(exePath string) string {
	return fmt.Sprintf(`[Unit]
Description=Lana daemon
After=network-online.target

[Service]
ExecStart=%s daemon
Restart=on-failure
RestartSec=5

[Install]
WantedBy=default.target
`, exePath)
}

func renderLaunchdPlist(exePath, homeDir, pathEnv string) string {
	logPath := filepath.Join(homeDir, "Library", "Logs", "lana", "daemon.log")
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>daemon</string>
  </array>
  <key>WorkingDirectory</key><string>%s</string>
  <key>EnvironmentVariables</key>
  <dict>
    <key>PATH</key><string>%s</string>
  </dict>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key>
  <dict>
    <key>SuccessfulExit</key><false/>
  </dict>
  <key>ThrottleInterval</key><integer>10</integer>
  <key>ProcessType</key><string>Interactive</string>
  <key>StandardOutPath</key><string>%s</string>
  <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, launchdLabel, xmlEscape(exePath), xmlEscape(homeDir), xmlEscape(pathEnv), xmlEscape(logPath), xmlEscape(logPath))
}

func xmlEscape(s string) string {
	r := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&apos;",
	)
	return r.Replace(s)
}

func serviceInstall(env serviceEnv) error {
	unitPath := serviceUnitPath(env)
	if err := os.MkdirAll(filepath.Dir(unitPath), 0o755); err != nil {
		return err
	}
	if env.goos == "darwin" {
		if err := os.MkdirAll(filepath.Join(env.homeDir, "Library", "Logs", "lana"), 0o755); err != nil {
			return err
		}
		content := renderLaunchdPlist(env.exePath, env.homeDir, env.pathEnv)
		if err := os.WriteFile(unitPath, []byte(content), 0o644); err != nil {
			return err
		}
		target := fmt.Sprintf("gui/%d", env.getUID())
		_, _ = env.runner.Run("launchctl", "bootout", target+"/"+launchdLabel)
		if out, err := env.runner.Run("launchctl", "bootstrap", target, unitPath); err != nil {
			return fmt.Errorf("launchctl bootstrap: %v: %s", err, strings.TrimSpace(string(out)))
		}
		_, _ = fmt.Fprintf(env.stdout, "installed %s\n", unitPath)
		return nil
	}
	content := renderSystemdUnit(env.exePath)
	if err := os.WriteFile(unitPath, []byte(content), 0o644); err != nil {
		return err
	}
	if out, err := env.runner.Run("systemctl", "--user", "daemon-reload"); err != nil {
		return fmt.Errorf("systemctl daemon-reload: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if out, err := env.runner.Run("systemctl", "--user", "enable", "--now", systemdUnitName); err != nil {
		return fmt.Errorf("systemctl enable --now: %v: %s", err, strings.TrimSpace(string(out)))
	}
	_, _ = fmt.Fprintf(env.stdout, "installed %s\n", unitPath)
	return nil
}

func serviceUninstall(env serviceEnv) error {
	unitPath := serviceUnitPath(env)
	if env.goos == "darwin" {
		target := fmt.Sprintf("gui/%d/%s", env.getUID(), launchdLabel)
		_, _ = env.runner.Run("launchctl", "bootout", target)
	} else {
		_, _ = env.runner.Run("systemctl", "--user", "disable", "--now", systemdUnitName)
	}
	if err := os.Remove(unitPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	if env.goos == "linux" {
		_, _ = env.runner.Run("systemctl", "--user", "daemon-reload")
	}
	_, _ = fmt.Fprintf(env.stdout, "uninstalled %s\n", unitPath)
	return nil
}

func serviceStatus(env serviceEnv) error {
	unitPath := serviceUnitPath(env)
	installed := "not installed"
	if _, err := os.Stat(unitPath); err == nil {
		installed = "installed"
	}
	running := "stopped"
	if env.goos == "darwin" {
		target := fmt.Sprintf("gui/%d/%s", env.getUID(), launchdLabel)
		if out, err := env.runner.Run("launchctl", "print", target); err == nil && strings.Contains(string(out), "state = running") {
			running = "running"
		}
	} else {
		if out, err := env.runner.Run("systemctl", "--user", "is-active", systemdUnitName); err == nil && strings.TrimSpace(string(out)) == "active" {
			running = "running"
		}
	}
	_, _ = fmt.Fprintf(env.stdout, "%s\n%s\n%s\n", installed, running, unitPath)
	return nil
}
