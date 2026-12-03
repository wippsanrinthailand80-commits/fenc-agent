package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
)

// MCPServer exposes the FenC tools (search_symbol, apply_patch, exec_cmd) to
// any MCP client (Claude Desktop, Cursor, ...) over stdio, using
// newline-delimited JSON-RPC 2.0. It is the server-side counterpart of
// MCPClient in mcp.go. Run it with `fenc mcp`.
//
// Safety: stdin/stdout carry the protocol, so there is no way to prompt the
// user from here. The risky tools (apply_patch, exec_cmd) are therefore only
// offered when AllowRisky is true (set by FENC_YES=1), mirroring the
// confirmation gate of the ReAct loop.
type MCPServer struct {
	Root       string // workspace root (CodeEngine + SandboxRunner)
	WorkDir    string // sandbox working dir for exec_cmd (defaults to Root)
	CmdTimeout uint64 // exec_cmd default timeout in ms (default 30s)
	AllowRisky bool   // offer apply_patch / exec_cmd
	Version    string // reported in serverInfo

	// Call runs one tool and returns its text output. Output starting with
	// "error:" is reported as an MCP tool error. Defaults to the same
	// dispatcher the ReAct loop uses; tests replace it.
	Call func(ctx context.Context, name, argsJSON string) string

	mu sync.Mutex // serialises writes to the output stream
}

const mcpDefaultProtocol = "2024-11-05"

var mcpSupportedProtocols = map[string]bool{
	"2024-11-05": true,
	"2025-03-26": true,
	"2025-06-18": true,
}

type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"` // absent => notification
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type mcpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpRPCError    `json:"error,omitempty"`
}

// tools returns the tools offered to clients, in stable order.
func (s *MCPServer) tools() []map[string]any {
	var out []map[string]any
	for _, t := range fencTools() {
		if isRisky(t.Function.Name) && !s.AllowRisky {
			continue
		}
		out = append(out, map[string]any{
			"name":        t.Function.Name,
			"description": t.Function.Description,
			"inputSchema": t.Function.Parameters,
		})
	}
	return out
}

func (s *MCPServer) offers(name string) bool {
	for _, t := range s.tools() {
		if t["name"] == name {
			return true
		}
	}
	return false
}

func (s *MCPServer) call(ctx context.Context, name, argsJSON string) string {
	if s.Call != nil {
		return s.Call(ctx, name, argsJSON)
	}
	ag := &Agent{Root: s.Root, WorkDir: s.WorkDir}
	timeout := s.CmdTimeout
	if timeout == 0 {
		timeout = 30_000
	}
	workDir := s.WorkDir
	if workDir == "" {
		workDir = s.Root
	}
	return ag.dispatchTool(ctx,
		ToolCall{Type: "function", Function: FunctionCall{Name: name, Arguments: argsJSON}},
		workDir, timeout,
		func(string, string) bool { return s.AllowRisky },
	)
}

// Serve reads requests from in and writes responses to out until in reaches
// EOF or ctx is cancelled. Requests are handled one at a time.
func (s *MCPServer) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	r := bufio.NewReader(in)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, err := r.ReadString('\n')
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			s.handleLine(ctx, []byte(trimmed), out)
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

func (s *MCPServer) handleLine(ctx context.Context, line []byte, out io.Writer) {
	var req mcpRequest
	if err := json.Unmarshal(line, &req); err != nil {
		s.write(out, mcpResponse{JSONRPC: "2.0", ID: json.RawMessage("null"),
			Error: &mcpRPCError{Code: -32700, Message: "parse error"}})
		return
	}
	isNotification := len(req.ID) == 0
	reply := func(result any) {
		if !isNotification {
			s.write(out, mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: result})
		}
	}
	fail := func(code int, msg string) {
		if !isNotification {
			s.write(out, mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpRPCError{Code: code, Message: msg}})
		}
	}

	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		proto := mcpDefaultProtocol
		if mcpSupportedProtocols[p.ProtocolVersion] {
			proto = p.ProtocolVersion
		}
		version := s.Version
		if version == "" {
			version = "dev"
		}
		reply(map[string]any{
			"protocolVersion": proto,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "fenc", "version": version},
		})

	case "notifications/initialized", "notifications/cancelled":
		// no response expected

	case "ping":
		reply(map[string]any{})

	case "tools/list":
		reply(map[string]any{"tools": s.tools()})

	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
			fail(-32602, "invalid params: expected {name, arguments}")
			return
		}
		if !s.offers(p.Name) {
			if isRisky(p.Name) {
				fail(-32602, fmt.Sprintf("tool %q is disabled; start the server with FENC_YES=1 to enable it", p.Name))
			} else {
				fail(-32602, fmt.Sprintf("unknown tool: %s", p.Name))
			}
			return
		}
		args := string(p.Arguments)
		if args == "" || args == "null" {
			args = "{}"
		}
		text := s.call(ctx, p.Name, args)
		reply(map[string]any{
			"content": []map[string]any{{"type": "text", "text": text}},
			"isError": strings.HasPrefix(text, "error:"),
		})

	default:
		fail(-32601, "method not found: "+req.Method)
	}
}

func (s *MCPServer) write(out io.Writer, resp mcpResponse) {
	b, err := json.Marshal(resp)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = out.Write(append(b, '\n'))
}
