package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"sync"
)

// MCPClient is a minimal Model Context Protocol client over stdio transport
// (newline-delimited JSON-RPC 2.0). Phase 5: connect external tools into
// host-go. (No offline-verified official Go MCP SDK; minimal client instead.)
type MCPClient struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	mu     sync.Mutex
	nextID int
}

// MCPTool is an MCP-advertised tool.
type MCPTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// MCPToolResult is an MCP tools/call result.
type MCPToolResult struct {
	Content []MCPContent `json:"content"`
	IsError bool         `json:"isError"`
}

type MCPContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type jsonRPCRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int            `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// StartMCP launches an MCP server process and connects over stdio.
func StartMCP(command string, args ...string) (*MCPClient, error) {
	cmd := exec.Command(command, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &MCPClient{cmd: cmd, stdin: stdin, stdout: bufio.NewReader(stdout), nextID: 1}, nil
}

// Initialize performs the MCP handshake.
func (c *MCPClient) Initialize(ctx context.Context) error {
	params := map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "host-go", "version": "0.2.0"},
	}
	if _, err := c.call(ctx, "initialize", params); err != nil {
		return err
	}
	// notifications/initialized (no id, no response expected)
	c.mu.Lock()
	defer c.mu.Unlock()
	notif, _ := json.Marshal(jsonRPCRequest{JSONRPC: "2.0", Method: "notifications/initialized"})
	_, _ = c.stdin.Write(append(notif, '\n'))
	return nil
}

// ListTools returns tools advertised by the server.
func (c *MCPClient) ListTools(ctx context.Context) ([]MCPTool, error) {
	raw, err := c.call(ctx, "tools/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var res struct {
		Tools []MCPTool `json:"tools"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	return res.Tools, nil
}

// CallTool invokes an MCP tool.
func (c *MCPClient) CallTool(ctx context.Context, name string, arguments map[string]any) (MCPToolResult, error) {
	raw, err := c.call(ctx, "tools/call", map[string]any{"name": name, "arguments": arguments})
	if err != nil {
		return MCPToolResult{}, err
	}
	var res MCPToolResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return MCPToolResult{}, err
	}
	return res, nil
}

func (c *MCPClient) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	id := c.nextID
	c.nextID++
	req, _ := json.Marshal(jsonRPCRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	if _, err := c.stdin.Write(append(req, '\n')); err != nil {
		return nil, err
	}

	// read lines until we get the response with matching id (skip notifications)
	type result struct {
		raw json.RawMessage
		err error
	}
	done := make(chan result, 1)
	go func() {
		for {
			line, err := c.stdout.ReadString('\n')
			if err != nil {
				done <- result{nil, err}
				return
			}
			if len(line) == 0 || line == "\n" {
				continue
			}
			var resp jsonRPCResponse
			if err := json.Unmarshal([]byte(line), &resp); err != nil {
				continue
			}
			if resp.ID == nil || *resp.ID != id {
				continue // notification or unrelated
			}
			if resp.Error != nil {
				done <- result{nil, fmt.Errorf("MCP error %d: %s", resp.Error.Code, resp.Error.Message)}
				return
			}
			done <- result{resp.Result, nil}
			return
		}
	}()

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-done:
		return r.raw, r.err
	}
}

// Close shuts down the server process.
func (c *MCPClient) Close() error {
	if c.stdin != nil {
		_ = c.stdin.Close()
	}
	if c.cmd != nil && c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
		_, _ = c.cmd.Process.Wait()
	}
	return nil
}

// MCPToolToFenC converts an MCP tool into a FenC/OpenAI Tool for the ReAct loop.
func MCPToolToFenC(t MCPTool) Tool {
	params := t.InputSchema
	if params == nil {
		params = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	return Tool{Type: "function", Function: FunctionDefinition{Name: t.Name, Description: t.Description, Parameters: params}}
}
