//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Windows: a per-user "Run" entry starts the daemon at login, with no
// admin rights needed. The daemon runs hidden, with output in a log file.

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`
const runValue = "whatsapp-mcp"

func logPath() string { return pathIn("whatsapp-mcp.log") }
func pidPath() string { return pathIn("daemon.pid") }

func agentInstalled() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue(runValue)
	return err == nil
}

// daemonPID returns the running daemon's process id, or 0.
func daemonPID() int {
	b, err := os.ReadFile(pidPath())
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return 0
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var code uint32
	if windows.GetExitCodeProcess(h, &code) != nil || code != 259 { // 259 = STILL_ACTIVE
		return 0
	}
	return pid
}

func agentLoaded() bool { return daemonPID() != 0 }

func stopAgent() {
	if pid := daemonPID(); pid != 0 {
		if p, err := os.FindProcess(pid); err == nil {
			p.Kill()
			p.Wait()
		}
		os.Remove(pidPath())
	}
}

// startAgent launches the daemon detached and without a console window.
func startAgent() error {
	if agentLoaded() {
		fmt.Println("Background service already running. Logs:", logPath())
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	lf, err := os.OpenFile(logPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer lf.Close()
	cmd := exec.Command(exe, "daemon")
	cmd.Stdout, cmd.Stderr = lf, lf
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS,
		HideWindow:    true,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	cmd.Process.Release()
	fmt.Println("Background service running. Logs:", logPath())
	return nil
}

func restartAgent() error {
	if !agentInstalled() && !agentLoaded() {
		return errors.New("the background service isn't installed. Run: whatsapp-mcp install")
	}
	stopAgent()
	time.Sleep(time.Second)
	return startAgent()
}

func installAgent() error {
	migrateLegacy()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, _ = filepath.EvalSymlinks(exe)
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	// `start` spawns the hidden daemon and exits, so at login there's at
	// most a brief flash instead of a console window that stays open.
	if err := k.SetStringValue(runValue, fmt.Sprintf(`"%s" start`, exe)); err != nil {
		return err
	}
	stopAgent()
	return startAgent()
}

func uninstallAgent() error {
	stopAgent()
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err == nil {
		k.DeleteValue(runValue)
		k.Close()
	}
	fmt.Println("Background service removed. Your session and messages are still in", dataDir())
	return nil
}

// writePID records the daemon's process id so stop/restart can find it.
func writePID() { os.WriteFile(pidPath(), []byte(strconv.Itoa(os.Getpid())), 0o600) }

// removeLegacyAgent stops and removes the v1.0.0 login entry ("wa-mcp").
func removeLegacyAgent() {
	if b, err := os.ReadFile(filepath.Join(legacyDataDir(), "daemon.pid")); err == nil {
		if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
			if p, err := os.FindProcess(pid); err == nil {
				p.Kill()
				p.Wait()
			}
		}
		os.Remove(filepath.Join(legacyDataDir(), "daemon.pid"))
	}
	if k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE); err == nil {
		if k.DeleteValue("wa-mcp") == nil {
			fmt.Println("Removed the old wa-mcp login entry.")
		}
		k.Close()
	}
}
