package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/mdp/qrterminal/v3"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"
)

const usage = `wa-mcp — WhatsApp MCP server

  wa-mcp pair [--phone +15551234567]   link your WhatsApp (QR code, or a pairing code with --phone)
  wa-mcp install                       run the background service at login (launchd)
  wa-mcp uninstall                     stop and remove the background service
  wa-mcp status                        show connection state
  wa-mcp logout                        unlink this device from WhatsApp
  wa-mcp daemon                        run the background service in the foreground
  wa-mcp stdio                         MCP over stdio (what Claude launches)
`

func main() {
	if len(os.Args) < 2 {
		fmt.Print(usage)
		os.Exit(2)
	}
	cfg, err := loadConfig()
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	switch os.Args[1] {
	case "daemon":
		err = runDaemon(ctx, cfg)
	case "stdio":
		err = runStdio(ctx, cfg)
	case "pair":
		fs := flag.NewFlagSet("pair", flag.ExitOnError)
		phone := fs.String("phone", "", "link with an 8-character pairing code instead of a QR code")
		fs.Parse(os.Args[2:])
		err = runPair(ctx, cfg, *phone)
	case "install":
		err = installAgent()
	case "uninstall":
		err = uninstallAgent()
	case "status":
		err = runStatus(ctx, cfg)
	case "logout":
		err = runLogout(ctx, cfg)
	default:
		fmt.Print(usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// lock makes sure only one process ever holds the WhatsApp session.
func lock() (*os.File, error) {
	f, err := os.OpenFile(pathIn("lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("another wa-mcp process already holds the WhatsApp session (the background service?). Run `wa-mcp uninstall` first if you meant to replace it")
	}
	return f, nil
}

func runDaemon(ctx context.Context, cfg Config) error {
	lf, err := lock()
	if err != nil {
		return err
	}
	defer lf.Close()
	tok, err := authToken()
	if err != nil {
		return err
	}
	c, err := newCore(ctx, cfg)
	if err != nil {
		return err
	}
	if c.cli.Store.ID == nil {
		c.setState("logged_out", "not linked yet. Run: wa-mcp pair")
	} else {
		c.setState("connecting", "")
		if err := c.cli.Connect(); err != nil {
			log.Printf("connect: %v (will keep retrying)", err)
			go func() {
				for b := 5 * time.Second; ctx.Err() == nil && !c.cli.IsConnected(); b = min(b*2, 5*time.Minute) {
					time.Sleep(b)
					if c.cli.Store.ID != nil && c.cli.Connect() == nil {
						return
					}
				}
			}()
		}
	}
	go c.maintenance(ctx)

	srv := newServer(c, cfg)
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	host, port, _ := net.SplitHostPort(cfg.Listen)
	mux := http.NewServeMux()
	mux.Handle("/mcp", authMiddleware(tok, port, h))
	httpSrv := &http.Server{Addr: cfg.Listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return fmt.Errorf("refusing to listen on %s: local only. Remote access needs a proper auth layer first", cfg.Listen)
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		httpSrv.Shutdown(sctx)
	}()
	log.Printf("wa-mcp %s listening on http://%s/mcp", version, cfg.Listen)
	err = httpSrv.ListenAndServe()
	c.cli.Disconnect()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func authMiddleware(tok, port string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Block DNS-rebinding: only accept our own loopback host names.
		h := r.Host
		if h != "127.0.0.1:"+port && h != "localhost:"+port && h != "[::1]:"+port {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(got), []byte(tok)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func runPair(ctx context.Context, cfg Config, phone string) (err error) {
	wasRunning := agentLoaded()
	if wasRunning {
		fmt.Println("Stopping the background service while pairing…")
		stopAgent()
		time.Sleep(time.Second)
		// If pairing fails or is cancelled, start the service again so
		// WhatsApp isn't left disconnected.
		defer func() {
			if err != nil {
				startAgent()
			}
		}()
	}
	lf, err := lock()
	if err != nil {
		return err
	}
	defer lf.Close() // runs before the restart above, so the service can take the lock
	c, err := newCore(ctx, cfg)
	if err != nil {
		return err
	}
	defer c.cli.Disconnect()
	if c.cli.Store.ID != nil {
		return fmt.Errorf("already linked as +%s. Run `wa-mcp logout` first to link a different account", c.cli.Store.ID.User)
	}

	paired := make(chan struct{})
	c.cli.AddEventHandler(func(e any) {
		if _, ok := e.(*events.PairSuccess); ok {
			close(paired)
		}
	})
	qrs, _ := c.cli.GetQRChannel(ctx)
	if err := c.cli.Connect(); err != nil {
		return err
	}
	if phone != "" {
		code, err := c.cli.PairPhone(ctx, phone, true, whatsmeow.PairClientChrome, "Chrome (Mac OS)")
		if err != nil {
			return err
		}
		fmt.Printf("\nOn your phone: WhatsApp → Settings → Linked devices → Link a device → Link with phone number instead\nEnter this code: %s\n\n", code)
	} else {
		go func() {
			for item := range qrs {
				if item.Event == "code" {
					fmt.Print("\033[H\033[2J")
					fmt.Println("On your phone: WhatsApp → Settings → Linked devices → Link a device, then scan:")
					qrterminal.GenerateHalfBlock(item.Code, qrterminal.L, os.Stdout)
				} else if item.Event != "success" {
					fmt.Println("Pairing:", item.Event)
				}
			}
		}()
	}

	select {
	case <-paired:
	case <-time.After(5 * time.Minute):
		return errors.New("timed out waiting for you to link the device")
	case <-ctx.Done():
		return ctx.Err()
	}
	fmt.Println("\nLinked. Pulling your chat history from the phone — keep WhatsApp open on your phone for a minute…")
	start := time.Now()
	for {
		time.Sleep(3 * time.Second)
		c.mu.Lock()
		chunks, last := c.historyChunks, c.lastHistory
		c.mu.Unlock()
		fmt.Printf("\r  %d history batches, %d messages stored   ", chunks, c.db.countMessages(""))
		quiet := !last.IsZero() && time.Since(last) > 30*time.Second
		if quiet || time.Since(start) > 8*time.Minute || ctx.Err() != nil {
			break
		}
	}
	fmt.Println("\nInitial sync done. The rest keeps arriving in the background.")
	c.cli.Disconnect()
	lf.Close()

	if wasRunning || agentInstalled() {
		return startAgent()
	}
	fmt.Println("Next: run `wa-mcp install` to keep it connected in the background.")
	return nil
}

func runStatus(ctx context.Context, cfg Config) error {
	cs, err := connectDaemon(ctx, cfg)
	if err != nil {
		fmt.Println("Background service: not reachable —", err)
		fmt.Println("Log file:", logPath())
		return nil
	}
	defer cs.Close()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "whatsapp_status"})
	if err != nil {
		return err
	}
	for _, ct := range res.Content {
		if t, ok := ct.(*mcp.TextContent); ok {
			fmt.Print(t.Text)
		}
	}
	return nil
}

func runLogout(ctx context.Context, cfg Config) error {
	wasRunning := agentLoaded()
	if wasRunning {
		stopAgent()
		time.Sleep(time.Second)
	}
	lf, err := lock()
	if err != nil {
		return err
	}
	defer lf.Close()
	c, err := newCore(ctx, cfg)
	if err != nil {
		return err
	}
	if c.cli.Store.ID == nil {
		fmt.Println("Not linked.")
		return nil
	}
	if err := c.cli.Connect(); err == nil {
		time.Sleep(2 * time.Second)
		if err := c.cli.Logout(ctx); err != nil {
			fmt.Println("Logout request failed, removing local session anyway:", err)
			c.cli.Store.Delete(ctx)
		}
	} else {
		c.cli.Store.Delete(ctx)
	}
	fmt.Println("Unlinked. Your stored messages are kept in", dataDir())
	return nil
}

// ---- launchd ----

const agentLabel = "com.wa-mcp.daemon"

func plistPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", agentLabel+".plist")
}

func logPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Logs", "wa-mcp.log")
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
