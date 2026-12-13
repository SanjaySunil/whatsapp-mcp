//go:build darwin

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// macOS: a launchd user agent keeps the daemon running and restarts it.

const agentLabel = "com.whatsapp-mcp.daemon"

func plistPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", agentLabel+".plist")
}

func logPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Logs", "whatsapp-mcp.log")
}

func restartAgent() error {
	if !agentInstalled() {
		return errors.New("the background service isn't installed. Run: whatsapp-mcp install")
	}
	out, err := exec.Command("launchctl", "kickstart", "-k", fmt.Sprintf("gui/%d/%s", os.Getuid(), agentLabel)).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl kickstart: %v %s", err, out)
	}
	fmt.Println("Background service restarted. Logs:", logPath())
	return nil
}

func agentInstalled() bool { _, err := os.Stat(plistPath()); return err == nil }

func agentLoaded() bool {
	return exec.Command("launchctl", "print", fmt.Sprintf("gui/%d/%s", os.Getuid(), agentLabel)).Run() == nil
}

func stopAgent() {
	exec.Command("launchctl", "bootout", fmt.Sprintf("gui/%d/%s", os.Getuid(), agentLabel)).Run()
}

func startAgent() error {
	out, err := exec.Command("launchctl", "bootstrap", fmt.Sprintf("gui/%d", os.Getuid()), plistPath()).CombinedOutput()
	if err != nil && !strings.Contains(string(out), "already") {
		return fmt.Errorf("launchctl bootstrap: %v %s", err, out)
	}
	fmt.Println("Background service running. Logs:", logPath())
	return nil
}

func installAgent() error {
	migrateLegacy()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, _ = filepath.EvalSymlinks(exe)
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key><string>%s</string>
	<key>ProgramArguments</key><array><string>%s</string><string>daemon</string></array>
	<key>RunAtLoad</key><true/>
	<key>KeepAlive</key><true/>
	<key>ThrottleInterval</key><integer>30</integer>
	<key>ProcessType</key><string>Background</string>
	<key>StandardOutPath</key><string>%s</string>
	<key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, agentLabel, exe, logPath(), logPath())
	if err := os.MkdirAll(filepath.Dir(plistPath()), 0o755); err != nil {
		return err
	}
	stopAgent()
	if err := os.WriteFile(plistPath(), []byte(plist), 0o644); err != nil {
		return err
	}
	return startAgent()
}

func uninstallAgent() error {
	stopAgent()
	if err := os.Remove(plistPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	fmt.Println("Background service removed. Your session and messages are still in", dataDir())
	return nil
}

// removeLegacyAgent stops and removes the v1.0.0 service (com.wa-mcp.daemon).
func removeLegacyAgent() {
	const old = "com.wa-mcp.daemon"
	home, _ := os.UserHomeDir()
	plist := filepath.Join(home, "Library", "LaunchAgents", old+".plist")
	if !exists(plist) {
		return
	}
	exec.Command("launchctl", "bootout", fmt.Sprintf("gui/%d/%s", os.Getuid(), old)).Run()
	os.Remove(plist)
	fmt.Println("Removed the old wa-mcp background service.")
}
