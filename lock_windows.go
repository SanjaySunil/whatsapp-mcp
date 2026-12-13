//go:build windows

package main

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// lock makes sure only one process ever holds the WhatsApp session.
func lock() (*os.File, error) {
	f, err := os.OpenFile(pathIn("lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	ol := new(windows.Overlapped)
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, ol); err != nil {
		f.Close()
		return nil, errLocked
	}
	return f, nil
}

var errLocked = errors.New("another whatsapp-mcp process already holds the WhatsApp session (the background service?). Run `whatsapp-mcp uninstall` first if you meant to replace it")
