package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

var extByMime = map[string]string{
	"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp", "image/gif": ".gif",
	"video/mp4": ".mp4", "audio/ogg": ".ogg", "audio/mpeg": ".mp3", "audio/mp4": ".m4a",
	"application/pdf": ".pdf",
}

// downloadMedia fetches and decrypts a message's attachment into
// the media folder inside the data folder and returns the file path.
func (c *Core) downloadMedia(ctx context.Context, chat, id string) (string, *MsgRow, error) {
	row, raw, err := c.db.getMessage(chat, id)
	if err != nil {
		return "", nil, err
	}
	if row.Mime == "" && row.Kind != "sticker" {
		return "", row, fmt.Errorf("message %s has no attachment", id)
	}
	dir := filepath.Join(dataDir(), "media", safeName(chat))
	ext := filepath.Ext(row.FileName)
	if ext == "" {
		base := strings.TrimSpace(strings.SplitN(row.Mime, ";", 2)[0])
		ext = extByMime[base]
	}
	path := filepath.Join(dir, safeName(id)+ext)
	if _, err := os.Stat(path); err == nil {
		return path, row, nil
	}
	m := &waE2E.Message{}
	if err := proto.Unmarshal(raw, m); err != nil {
		return "", row, err
	}
	dm := downloadable(m)
	if dm == nil {
		return "", row, fmt.Errorf("message %s has no downloadable attachment", id)
	}
	data, err := c.cli.Download(ctx, dm)
	if err != nil {
		return "", row, fmt.Errorf("download failed (WhatsApp deletes media from its servers after a while; if it's old, open it on your phone first): %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", row, err
	}
	return path, row, os.WriteFile(path, data, 0o600)
}

// downloadable picks the attachment out of a message.
func downloadable(m *waE2E.Message) whatsmeow.DownloadableMessage {
	switch {
	case m.GetImageMessage() != nil:
		return m.GetImageMessage()
	case m.GetVideoMessage() != nil:
		return m.GetVideoMessage()
	case m.GetAudioMessage() != nil:
		return m.GetAudioMessage()
	case m.GetDocumentMessage() != nil:
		return m.GetDocumentMessage()
	case m.GetStickerMessage() != nil:
		return m.GetStickerMessage()
	}
	return nil
}

func safeName(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == ':' || r == '@' {
			return '_'
		}
		return r
	}, s)
}

func (c *Core) whisperModel() string {
	if c.cfg.WhisperModel != "" {
		return c.cfg.WhisperModel
	}
	home, _ := os.UserHomeDir()
	for _, p := range []string{
		filepath.Join(dataDir(), "whisper-model.bin"),
		"/opt/homebrew/share/whisper-cpp/ggml-base.bin",
		"/opt/homebrew/share/whisper-cpp/ggml-small.bin",
		filepath.Join(home, ".cache", "whisper", "ggml-base.bin"),
	} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// transcribe runs whisper.cpp locally, so voice notes never leave the computer.
func (c *Core) transcribe(ctx context.Context, audioPath string) (string, error) {
	model := c.whisperModel()
	if model == "" {
		return "", fmt.Errorf("no whisper model installed. Put a ggml model at %s (see README)", filepath.Join(dataDir(), "whisper-model.bin"))
	}
	whisper := findTool("whisper-cli", "whisper-cpp")
	if whisper == "" {
		return "", fmt.Errorf("whisper-cli not found. Install whisper.cpp (macOS: brew install whisper-cpp) and make sure whisper-cli is on your PATH")
	}
	ffmpeg := findTool("ffmpeg")
	if ffmpeg == "" {
		return "", fmt.Errorf("ffmpeg not found. Install it (macOS: brew install ffmpeg; Linux: your package manager; Windows: winget install ffmpeg)")
	}
	wav := audioPath + ".wav"
	if out, err := exec.CommandContext(ctx, ffmpeg, "-y", "-loglevel", "error", "-i", audioPath, "-ar", "16000", "-ac", "1", wav).CombinedOutput(); err != nil {
		return "", fmt.Errorf("ffmpeg: %v %s", err, out)
	}
	defer os.Remove(wav)
	out, err := exec.CommandContext(ctx, whisper, "-m", model, "-f", wav, "-nt", "-np", "-l", "auto",
		// No carried-over context and no non-speech tokens: this stops the
		// "I can't. I can't. I can't…" loops whisper falls into on long notes.
		"-mc", "0", "-sns").Output()
	if err != nil {
		return "", fmt.Errorf("whisper: %v", err)
	}
	return collapseRepeats(strings.TrimSpace(string(out))), nil
}

// collapseRepeats removes a sentence repeated back to back, a safety net
// for any loop whisper still produces.
func collapseRepeats(t string) string {
	parts := strings.SplitAfter(t, ".")
	var out []string
	prev := ""
	for _, p := range parts {
		k := strings.ToLower(strings.TrimSpace(p))
		if k != "" && k == prev {
			continue
		}
		prev = k
		out = append(out, p)
	}
	return strings.TrimSpace(strings.Join(out, ""))
}

// findTool looks for a program on PATH, then in Homebrew's folders, which
// aren't on PATH for background services started at login on macOS.
func findTool(names ...string) string {
	for _, n := range names {
		if p, err := exec.LookPath(n); err == nil {
			return p
		}
	}
	for _, n := range names {
		for _, dir := range []string{"/opt/homebrew/bin", "/usr/local/bin", "/home/linuxbrew/.linuxbrew/bin"} {
			p := filepath.Join(dir, n)
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	return ""
}
