package main

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The stdio launcher is what Claude Desktop / Claude Code start. It holds
// no WhatsApp connection itself; it relays tool calls to the background
// daemon, so any number of Claude windows share one stable connection.

type bearer struct {
	tok  string
	base http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.tok)
	return b.base.RoundTrip(r)
}

func connectDaemon(ctx context.Context, cfg Config) (*mcp.ClientSession, error) {
	tok, err := authToken()
	if err != nil {
		return nil, err
	}
	cl := mcp.NewClient(&mcp.Implementation{Name: "whatsapp-mcp-stdio", Version: version}, nil)
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return cl.Connect(cctx, &mcp.StreamableClientTransport{
		Endpoint:   "http://" + cfg.Listen + "/mcp",
		HTTPClient: &http.Client{Transport: bearer{tok, http.DefaultTransport}},
		MaxRetries: 2,
	}, nil)
}

func runStdio(ctx context.Context, cfg Config) error {
	// Read the tool list from a local, unconnected copy of the server so
	// Claude sees every tool even if the daemon is down right now.
	local := newServer(nil, cfg)
	ct, st := mcp.NewInMemoryTransports()
	if _, err := local.Connect(ctx, st, nil); err != nil {
		return err
	}
	lc, err := mcp.NewClient(&mcp.Implementation{Name: "lister"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		return err
	}
	tools, err := lc.ListTools(ctx, nil)
	if err != nil {
		return err
	}
	lc.Close()

	var mu sync.Mutex
	var sess *mcp.ClientSession
	call := func(ctx context.Context, name string, args any) (*mcp.CallToolResult, error) {
		mu.Lock()
		s := sess
		mu.Unlock()
		for attempt := 0; attempt < 2; attempt++ {
			if s == nil {
				ns, err := connectDaemon(ctx, cfg)
				if err != nil {
					return nil, err
				}
				mu.Lock()
				sess, s = ns, ns
				mu.Unlock()
			}
			res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
			if err == nil {
				return res, nil
			}
			// The daemon may have restarted; reconnect once.
			s.Close()
			mu.Lock()
			if sess == s {
				sess = nil
			}
			mu.Unlock()
			s = nil
			if attempt == 1 {
				return nil, err
			}
		}
		return nil, fmt.Errorf("unreachable")
	}

	instructions := instructionsFor(cfg)
	proxy := mcp.NewServer(&mcp.Implementation{Name: "whatsapp", Title: "WhatsApp", Version: version},
		&mcp.ServerOptions{Instructions: instructions})
	for _, t := range tools.Tools {
		name := t.Name
		proxy.AddTool(t, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			res, err := call(ctx, name, req.Params.Arguments)
			if err != nil {
				r := text(fmt.Sprintf("Error: the WhatsApp background service isn't reachable (%v). Ask the user to run `whatsapp-mcp status` / `whatsapp-mcp install` in a terminal.", err))
				r.IsError = true
				return r, nil
			}
			return res, nil
		})
	}
	return proxy.Run(ctx, &mcp.StdioTransport{})
}
