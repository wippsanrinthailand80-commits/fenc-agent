package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

// runServer feeds newline-delimited requests to srv and returns the decoded
// responses, in order.
func runServer(t *testing.T, srv *MCPServer, requests ...string) []map[string]any {
	t.Helper()
	var out bytes.Buffer
	in := strings.NewReader(strings.Join(requests, "\n") + "\n")
	if err := srv.Serve(context.Background(), in, &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	var resps []map[string]any
	sc := bufio.NewScanner(&out)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("bad JSON line %q: %v", sc.Text(), err)
		}
		resps = append(resps, m)
	}
	return resps
}

func toolNames(t *testing.T, resp map[string]any) []string {
	t.Helper()
	res := resp["result"].(map[string]any)
	var names []string
	for _, x := range res["tools"].([]any) {
		names = append(names, x.(map[string]any)["name"].(string))
	}
	return names
}

func TestMCPServerInitialize(t *testing.T) {
	srv := &MCPServer{Version: "9.9.9"}
	resps := runServer(t, srv,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
	)
	if len(resps) != 1 {
		t.Fatalf("want 1 response (notification gets none), got %d", len(resps))
	}
	res := resps[0]["result"].(map[string]any)
	if res["protocolVersion"] != "2025-03-26" {
		t.Errorf("protocolVersion = %v", res["protocolVersion"])
	}
	info := res["serverInfo"].(map[string]any)
	if info["name"] != "fenc" || info["version"] != "9.9.9" {
		t.Errorf("serverInfo = %v", info)
	}
	if _, ok := res["capabilities"].(map[string]any)["tools"]; !ok {
		t.Errorf("tools capability missing")
	}
}

func TestMCPServerUnknownProtocolFallsBack(t *testing.T) {
	resps := runServer(t, &MCPServer{},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`)
	got := resps[0]["result"].(map[string]any)["protocolVersion"]
	if got != mcpDefaultProtocol {
		t.Errorf("protocolVersion = %v, want %s", got, mcpDefaultProtocol)
	}
}

func TestMCPServerPingAndIDTypes(t *testing.T) {
	resps := runServer(t, &MCPServer{},
		`{"jsonrpc":"2.0","id":"abc","method":"ping"}`,
		`{"jsonrpc":"2.0","id":7,"method":"ping"}`)
	if len(resps) != 2 {
		t.Fatalf("got %d responses", len(resps))
	}
	if resps[0]["id"] != "abc" || resps[1]["id"] != float64(7) {
		t.Errorf("ids not echoed: %v %v", resps[0]["id"], resps[1]["id"])
	}
	if _, ok := resps[0]["result"].(map[string]any); !ok {
		t.Errorf("ping result must be an object, got %v", resps[0]["result"])
	}
}

func TestMCPServerToolsListGatesRiskyTools(t *testing.T) {
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`

	safe := toolNames(t, runServer(t, &MCPServer{AllowRisky: false}, list)[0])
	if len(safe) != 1 || safe[0] != "search_symbol" {
		t.Errorf("safe mode tools = %v, want [search_symbol]", safe)
	}

	all := toolNames(t, runServer(t, &MCPServer{AllowRisky: true}, list)[0])
	want := map[string]bool{"search_symbol": true, "apply_patch": true, "exec_cmd": true}
	if len(all) != 3 {
		t.Fatalf("risky mode tools = %v", all)
	}
	for _, n := range all {
		if !want[n] {
			t.Errorf("unexpected tool %q", n)
		}
	}
}

func TestMCPServerToolsListHasInputSchema(t *testing.T) {
	resp := runServer(t, &MCPServer{}, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)[0]
	tool := resp["result"].(map[string]any)["tools"].([]any)[0].(map[string]any)
	schema := tool["inputSchema"].(map[string]any)
	if schema["type"] != "object" {
		t.Errorf("inputSchema = %v", schema)
	}
}

func TestMCPServerToolsCallOK(t *testing.T) {
	var gotName, gotArgs string
	srv := &MCPServer{Call: func(_ context.Context, name, args string) string {
		gotName, gotArgs = name, args
		return "src/a.go:1:1:match"
	}}
	resp := runServer(t, srv,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_symbol","arguments":{"query":"foo"}}}`)[0]
	if gotName != "search_symbol" || gotArgs != `{"query":"foo"}` {
		t.Errorf("Call got %q %q", gotName, gotArgs)
	}
	res := resp["result"].(map[string]any)
	if res["isError"] != false {
		t.Errorf("isError = %v", res["isError"])
	}
	text := res["content"].([]any)[0].(map[string]any)["text"]
	if text != "src/a.go:1:1:match" {
		t.Errorf("text = %v", text)
	}
}

func TestMCPServerToolsCallErrorOutputIsToolError(t *testing.T) {
	srv := &MCPServer{Call: func(context.Context, string, string) string { return "error: boom" }}
	resp := runServer(t, srv,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_symbol","arguments":{}}}`)[0]
	if resp["result"].(map[string]any)["isError"] != true {
		t.Errorf("expected isError=true, got %v", resp)
	}
}

func TestMCPServerMissingArgumentsBecomeEmptyObject(t *testing.T) {
	var gotArgs string
	srv := &MCPServer{Call: func(_ context.Context, _, args string) string { gotArgs = args; return "ok" }}
	runServer(t, srv, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_symbol"}}`)
	if gotArgs != "{}" {
		t.Errorf("args = %q, want {}", gotArgs)
	}
}

func TestMCPServerRiskyToolRefusedWithoutOptIn(t *testing.T) {
	called := false
	srv := &MCPServer{AllowRisky: false, Call: func(context.Context, string, string) string {
		called = true
		return "should not run"
	}}
	for _, tool := range []string{"exec_cmd", "apply_patch"} {
		resp := runServer(t, srv,
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+tool+`","arguments":{}}}`)[0]
		e, ok := resp["error"].(map[string]any)
		if !ok {
			t.Fatalf("%s: expected JSON-RPC error, got %v", tool, resp)
		}
		if !strings.Contains(e["message"].(string), "FENC_YES=1") {
			t.Errorf("%s: message should mention FENC_YES=1: %v", tool, e["message"])
		}
	}
	if called {
		t.Fatal("risky tool was executed without opt-in")
	}
}

func TestMCPServerRiskyToolRunsWithOptIn(t *testing.T) {
	srv := &MCPServer{AllowRisky: true, Call: func(_ context.Context, name, _ string) string { return "ran " + name }}
	resp := runServer(t, srv,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"exec_cmd","arguments":{"cmd":"true"}}}`)[0]
	text := resp["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"]
	if text != "ran exec_cmd" {
		t.Errorf("text = %v", text)
	}
}

func TestMCPServerUnknownToolAndMethod(t *testing.T) {
	resps := runServer(t, &MCPServer{},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"nope","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"does/not/exist"}`,
		`{"jsonrpc":"2.0","method":"does/not/exist"}`, // notification: silently ignored
	)
	if len(resps) != 2 {
		t.Fatalf("got %d responses, want 2", len(resps))
	}
	if resps[0]["error"].(map[string]any)["code"] != float64(-32602) {
		t.Errorf("unknown tool: %v", resps[0])
	}
	if resps[1]["error"].(map[string]any)["code"] != float64(-32601) {
		t.Errorf("unknown method: %v", resps[1])
	}
}

func TestMCPServerParseErrorKeepsServing(t *testing.T) {
	resps := runServer(t, &MCPServer{}, `{not json`, `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	if len(resps) != 2 {
		t.Fatalf("got %d responses", len(resps))
	}
	if resps[0]["error"].(map[string]any)["code"] != float64(-32700) || resps[0]["id"] != nil {
		t.Errorf("parse error response: %v", resps[0])
	}
	if _, ok := resps[1]["result"]; !ok {
		t.Errorf("server should continue after a parse error: %v", resps[1])
	}
}

func TestMCPServerStopsOnContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := (&MCPServer{}).Serve(ctx, strings.NewReader(""), io.Discard)
	if err == nil {
		t.Fatal("expected context error")
	}
}

// Round trip: our own MCPClient (mcp.go) protocol shape against this server is
// exercised end-to-end in the manual smoke test (`fenc mcp` over a pipe).
