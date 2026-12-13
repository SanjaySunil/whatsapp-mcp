package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Config holds the safety limits and local settings. It lives in
// config.json in the data folder (see dataDir) and is created with these
// defaults on first run.
type Config struct {
	Listen string `json:"listen"`

	// ReadOnly turns off everything that reaches another person: drafts,
	// sending, reactions, edits, deletes and read receipts. On by default.
	ReadOnly bool `json:"read_only"`

	// Pacing and volume limits for anything that reaches another person.
	MinSecondsBetweenSends       int  `json:"min_seconds_between_sends"`
	MaxSendsPerHour              int  `json:"max_sends_per_hour"`
	MaxSendsPerDay               int  `json:"max_sends_per_day"`
	MaxNewChatsPerDay            int  `json:"max_new_chats_per_day"`
	MaxSameTextRecipientsPerHour int  `json:"max_same_text_recipients_per_hour"`
	DraftTTLMinutes              int  `json:"draft_ttl_minutes"`
	TypingSimulation             bool `json:"typing_simulation"`

	// Voice note transcription (whisper.cpp). Empty means auto-detect.
	WhisperModel string `json:"whisper_model"`
}

func defaultConfig() Config {
	return Config{
		Listen:                       "127.0.0.1:47823",
		ReadOnly:                     true,
		MinSecondsBetweenSends:       8,
		MaxSendsPerHour:              30,
		MaxSendsPerDay:               120,
		MaxNewChatsPerDay:            5,
		MaxSameTextRecipientsPerHour: 3,
		DraftTTLMinutes:              30,
		TypingSimulation:             true,
	}
}

func dataDir() string {
	if d := os.Getenv("WA_MCP_DIR"); d != "" {
		return d
	}
	// macOS: ~/Library/Application Support/wa-mcp
	// Linux: ~/.config/wa-mcp (or $XDG_CONFIG_HOME/wa-mcp)
	// Windows: %AppData%\wa-mcp
	base, err := os.UserConfigDir()
	if err != nil {
		home, _ := os.UserHomeDir()
		base = home
	}
	return filepath.Join(base, "wa-mcp")
}

func osName() string {
	switch runtime.GOOS {
	case "darwin":
		return "Mac OS"
	case "windows":
		return "Windows"
	default:
		return "Linux"
	}
}

func pathIn(name string) string { return filepath.Join(dataDir(), name) }

func loadConfig() (Config, error) {
	if err := os.MkdirAll(dataDir(), 0o700); err != nil {
		return Config{}, err
	}
	cfg := defaultConfig()
	b, err := os.ReadFile(pathIn("config.json"))
	if errors.Is(err, os.ErrNotExist) {
		out, _ := json.MarshalIndent(cfg, "", "  ")
		return cfg, os.WriteFile(pathIn("config.json"), out, 0o600)
	} else if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// authToken is the shared secret between the background daemon and the
// stdio launcher, so other local programs can't drive your WhatsApp.
func authToken() (string, error) {
	p := pathIn("token")
	if b, err := os.ReadFile(p); err == nil && len(strings.TrimSpace(string(b))) >= 32 {
		return strings.TrimSpace(string(b)), nil
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	tok := hex.EncodeToString(buf)
	if err := os.MkdirAll(dataDir(), 0o700); err != nil {
		return "", err
	}
	return tok, os.WriteFile(p, []byte(tok), 0o600)
}
