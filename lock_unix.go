//go:build !windows

package main

import (
	"errors"
	"os"
	"syscall"
)

// lock makes sure only one process ever holds the WhatsApp session.
func lock() (*os.File, error) {
	f, err := os.OpenFile(pathIn("lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errLocked
	}
	return f, nil
}

var errLocked = errors.New("another whatsapp-mcp process already holds the WhatsApp session (the background service?). Run `whatsapp-mcp uninstall` first if you meant to replace it")

func writePID() {}
