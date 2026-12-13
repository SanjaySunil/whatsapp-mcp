//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Linux: a systemd user service keeps the daemon running and restarts it.

const unitName = "whatsapp-mcp.service"

func unitPath() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "systemd", "user", unitName)
}

func logPath() string { return pathIn("whatsapp-mcp.log") }

func systemctl(args ...string) ([]byte, error) {
	return exec.Command("systemctl", append([]string{"--user"}, args...)...).CombinedOutput()
}

func agentInstalled() bool { _, err := os.Stat(unitPath()); return err == nil }

func agentLoaded() bool {
	_, err := systemctl("is-active", "--quiet", unitName)
	return err == nil
}

func stopAgent() { systemctl("stop", unitName) }

func startAgent() error {
	if out, err := systemctl("start", unitName); err != nil {
		return fmt.Errorf("systemctl --user start: %v %s", err, out)
	}
	fmt.Println("Background service running. Logs:", logPath())
	return nil
}

func restartAgent() error {
	if !agentInstalled() {
		return errors.New("the background service isn't installed. Run: whatsapp-mcp install")
	}
	if out, err := systemctl("restart", unitName); err != nil {
		return fmt.Errorf("systemctl --user restart: %v %s", err, out)
	}
	fmt.Println("Background service restarted. Logs:", logPath())
	return nil
}

func installAgent() error {
	migrateLegacy()
	if _, err := exec.LookPath("systemctl"); err != nil {
		return errors.New("systemd isn't available here. Run `whatsapp-mcp daemon` yourself (for example under your own process manager)")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, _ = filepath.EvalSymlinks(exe)
	q := func(s string) string { return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"` }
	unit := fmt.Sprintf(`[Unit]
Description=whatsapp-mcp WhatsApp MCP server
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=%s daemon
Restart=always
RestartSec=30
StandardOutput=append:%s
StandardError=append:%s

[Install]
WantedBy=default.target
`, q(exe), logPath(), logPath())
	if err := os.MkdirAll(filepath.Dir(unitPath()), 0o755); err != nil {
		return err
	}
	stopAgent()
	if err := os.WriteFile(unitPath(), []byte(unit), 0o644); err != nil {
		return err
	}
	if out, err := systemctl("daemon-reload"); err != nil {
		return fmt.Errorf("systemctl --user daemon-reload: %v %s", err, out)
	}
	if out, err := systemctl("enable", unitName); err != nil {
		return fmt.Errorf("systemctl --user enable: %v %s", err, out)
	}
	if err := startAgent(); err != nil {
		return err
	}
	fmt.Println("Tip: on a server you don't stay logged in to, run `loginctl enable-linger $USER` so it keeps running after you log out.")
	return nil
}

func uninstallAgent() error {
	systemctl("disable", "--now", unitName)
	if err := os.Remove(unitPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	systemctl("daemon-reload")
	fmt.Println("Background service removed. Your session and messages are still in", dataDir())
	return nil
}

// removeLegacyAgent stops and removes the v1.0.0 service (wa-mcp.service).
func removeLegacyAgent() {
	old := filepath.Join(filepath.Dir(unitPath()), "wa-mcp.service")
	if !exists(old) {
		return
	}
	systemctl("disable", "--now", "wa-mcp.service")
	os.Remove(old)
	systemctl("daemon-reload")
	fmt.Println("Removed the old wa-mcp background service.")
}
