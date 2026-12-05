package agentcli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"famo/internal/tasks"
)

type mcpHarness struct {
	t      *testing.T
	db     *tasks.Store
	server *mcpServer
	nextID int
}

func newMCPHarness(t *testing.T) *mcpHarness {
	t.Helper()
	db, err := tasks.Open(filepath.Join(t.TempDir(), "famo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	api := newTestAPI(t, db)
	s := newMCPServer(func(ctx context.Context, name string, fn func(*client) (any, error)) (any, error) {
		return session{directURL: api.url, clientName: name, store: api.store, pair: true}.withClient(ctx, fn)
	})
	return &mcpHarness{t: t, db: db, server: s}
}

func modernMeta() map[string]any {
	return map[string]any{
		metaProtocolVersion: modernProtocolVersion,
		metaClientInfo:      map[string]string{"name": "test-client", "version": "1"},
		metaClientCaps:      map[string]any{},
	}
}

// exchange sends raw lines and returns responses keyed by their JSON-encoded ID.
func (h *mcpHarness) exchange(lines ...string) map[string]map[string]any {
	h.t.Helper()
	var out bytes.Buffer
	if err := h.server.serve(context.Background(), strings.NewReader(strings.Join(lines, "\n")+"\n"), &out); err != nil {
		h.t.Fatal(err)
	}
	responses := map[string]map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var resp map[string]any
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			h.t.Fatalf("invalid response line %q: %v", line, err)
		}
		if resp["jsonrpc"] != "2.0" {
			h.t.Fatalf("missing jsonrpc version: %s", line)
		}
		id, _ := json.Marshal(resp["id"])
		responses[string(id)] = resp
	}
	return responses
}

func (h *mcpHarness) request(method string, params map[string]any) map[string]any {
	h.t.Helper()
	h.nextID++
	if params == nil {
		params = map[string]any{}
	}
	if _, ok := params["_meta"]; !ok {
		params["_meta"] = modernMeta()
	}
	line, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": h.nextID, "method": method, "params": params})
	if err != nil {
		h.t.Fatal(err)
	}
	resp, ok := h.exchange(string(line))[fmt.Sprint(h.nextID)]
	if !ok {
		h.t.Fatalf("no response to %s", method)
	}
	return resp
}

// callTool returns the result object and whether it is a tool error.
func (h *mcpHarness) callTool(name string, args map[string]any) (map[string]any, bool) {
	h.t.Helper()
	resp := h.request("tools/call", map[string]any{"name": name, "arguments": args})
	result, ok := resp["result"].(map[string]any)
	if !ok {
		h.t.Fatalf("tools/call %s returned a protocol error: %v", name, resp["error"])
	}
	if result["resultType"] != "complete" {
		h.t.Fatalf("missing resultType: %v", result)
	}
	content := result["content"].([]any)
	text := content[0].(map[string]any)["text"].(string)
	if result["isError"] == true {
		return map[string]any{"text": text, "details": result["structuredContent"]}, true
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(text), &decoded); err != nil {
		h.t.Fatalf("text content is not the JSON result: %v", err)
	}
	return result["structuredContent"].(map[string]any), false
}

func TestMCPDiscoveryAndToolList(t *testing.T) {
	h := newMCPHarness(t)
	discover := h.request("server/discover", nil)["result"].(map[string]any)
	if versions := discover["supportedVersions"].([]any); len(versions) != 1 || versions[0] != modernProtocolVersion {
		t.Fatalf("unexpected versions: %v", versions)
	}
	if discover["resultType"] != "complete" || discover["cacheScope"] != "public" || discover["ttlMs"] == nil {
		t.Fatalf("missing discovery fields: %v", discover)
	}
	meta := discover["_meta"].(map[string]any)
	if meta[metaServerInfo].(map[string]any)["name"] != "famo-agent" {
		t.Fatalf("missing serverInfo: %v", meta)
	}

	list := h.request("tools/list", nil)["result"].(map[string]any)
	tools := map[string]map[string]any{}
	for _, raw := range list["tools"].([]any) {
		tool := raw.(map[string]any)
		tools[tool["name"].(string)] = tool
		schema := tool["inputSchema"].(map[string]any)
		if schema["type"] != "object" || schema["additionalProperties"] != false {
			t.Fatalf("%s has an open input schema: %v", tool["name"], schema)
		}
	}
	for name, readOnly := range map[string]bool{
		"list_today_tasks": true, "get_task_context": true, "list_projects": true,
		"add_task": false, "update_task": false, "complete_task": false,
	} {
		tool, ok := tools[name]
		if !ok {
			t.Fatalf("missing tool %s", name)
		}
		annotations := tool["annotations"].(map[string]any)
		if annotations["readOnlyHint"] != readOnly {
			t.Fatalf("%s readOnlyHint = %v", name, annotations["readOnlyHint"])
		}
	}
	if tools["update_task"]["annotations"].(map[string]any)["destructiveHint"] != true {
		t.Fatal("update_task replaces notes and should be marked destructive")
	}
	required := tools["update_task"]["inputSchema"].(map[string]any)["required"].([]any)
	if len(required) != 2 || required[0] != "task_id" || required[1] != "version" {
		t.Fatalf("update_task must require task_id and version: %v", required)
	}
}

func TestMCPVersionAndMetadataErrors(t *testing.T) {
	h := newMCPHarness(t)
	meta := modernMeta()
	meta[metaProtocolVersion] = "1900-01-01"
	resp := h.request("tools/list", map[string]any{"_meta": meta})
	rpcErr := resp["error"].(map[string]any)
	if rpcErr["code"].(float64) != codeUnsupportedProtocol {
		t.Fatalf("unexpected error: %v", rpcErr)
	}
	if data := rpcErr["data"].(map[string]any); data["requested"] != "1900-01-01" || len(data["supported"].([]any)) == 0 {
		t.Fatalf("unexpected error data: %v", data)
	}

	meta = modernMeta()
	delete(meta, metaClientCaps)
	if code := h.request("tools/list", map[string]any{"_meta": meta})["error"].(map[string]any)["code"].(float64); code != codeInvalidParams {
		t.Fatalf("missing capabilities returned %v", code)
	}

	responses := h.exchange(
		`{"jsonrpc":"2.0","id":"a","method":"tools/list"}`,
		`not json`,
		`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":"b","method":"nope","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`,
		`{"jsonrpc":"2.0","id":"c","method":"tools/call","params":{"name":"missing","arguments":{},"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`,
	)
	if code := responses[`"a"`]["error"].(map[string]any)["code"].(float64); code != codeInvalidParams {
		t.Fatalf("request without metadata or handshake returned %v", code)
	}
	if code := responses[`null`]["error"].(map[string]any)["code"].(float64); code != codeParseError && code != codeInvalidRequest {
		t.Fatalf("unexpected error for malformed input: %v", code)
	}
	if code := responses[`"b"`]["error"].(map[string]any)["code"].(float64); code != codeMethodNotFound {
		t.Fatalf("unknown method returned %v", code)
	}
	if code := responses[`"c"`]["error"].(map[string]any)["code"].(float64); code != codeInvalidParams {
		t.Fatalf("unknown tool returned %v", code)
	}
	if len(responses) != 4 {
		t.Fatalf("notifications must not get responses: %v", responses)
	}
}

func TestMCPLegacyHandshake(t *testing.T) {
	h := newMCPHarness(t)
	responses := h.exchange(
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"legacy","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
	)
	init := responses["1"]["result"].(map[string]any)
	if init["protocolVersion"] != "2025-06-18" || init["serverInfo"].(map[string]any)["name"] != "famo-agent" {
		t.Fatalf("unexpected initialize result: %v", init)
	}
	if _, ok := init["capabilities"].(map[string]any)["tools"]; !ok {
		t.Fatalf("missing tools capability: %v", init)
	}
	// After initialize, requests without per-request metadata use the negotiated revision.
	responses = h.exchange(
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_projects","arguments":{}}}`,
	)
	if tools := responses["2"]["result"].(map[string]any)["tools"].([]any); len(tools) != 6 {
		t.Fatalf("unexpected legacy tool list: %v", tools)
	}
	if responses["3"]["result"].(map[string]any)["isError"] != false {
		t.Fatalf("legacy tool call failed: %v", responses["3"])
	}

	h = newMCPHarness(t)
	responses = h.exchange(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2099-01-01","capabilities":{}}}`)
	if v := responses["1"]["result"].(map[string]any)["protocolVersion"]; v != legacyVersions[0] {
		t.Fatalf("unknown legacy version negotiated %v", v)
	}
}

func TestMCPToolsMirrorCLI(t *testing.T) {
	h := newMCPHarness(t)
	project, err := h.db.CreateProject(t.Context(), tasks.ProjectInput{Name: "Work"})
	if err != nil {
		t.Fatal(err)
	}
	const date = "2026-11-18"

	created, isErr := h.callTool("add_task", map[string]any{"title": "Investigate timeout", "date": date, "project": "work"})
	if isErr || created["project_id"] != project.ID || created["scheduled_date"] != date {
		t.Fatalf("unexpected add result: %v", created)
	}
	id := created["id"].(string)
	if _, isErr := h.callTool("add_task", map[string]any{"title": "Undated"}); isErr {
		t.Fatal("undated task failed")
	}
	if result, isErr := h.callTool("add_task", map[string]any{"title": "Bad", "project": "Missing"}); !isErr || !strings.Contains(result["text"].(string), "Missing") {
		t.Fatalf("unknown project should be a tool error: %v", result)
	}
	if result, isErr := h.callTool("add_task", map[string]any{"title": "Bad", "date": "2026-02-30"}); !isErr || !strings.Contains(result["text"].(string), "YYYY-MM-DD") {
		t.Fatalf("invalid date should be a tool error: %v", result)
	}
	if result, isErr := h.callTool("add_task", map[string]any{"title": "Typo", "dat": date}); !isErr || !strings.Contains(result["text"].(string), "dat") {
		t.Fatalf("unknown argument should be a tool error: %v", result)
	}

	today, isErr := h.callTool("list_today_tasks", map[string]any{"date": date})
	if isErr || today["date"] != date || len(today["tasks"].([]any)) != 1 {
		t.Fatalf("unexpected today result: %v", today)
	}

	updated, isErr := h.callTool("update_task", map[string]any{
		"task_id": id, "version": 1, "description": "Reproduced", "links": []string{"https://example.com/report"},
	})
	if isErr || updated["version"].(float64) != 2 || updated["description"] != "Reproduced" || len(updated["links"].([]any)) != 1 {
		t.Fatalf("unexpected update: %v", updated)
	}
	if result, isErr := h.callTool("update_task", map[string]any{"task_id": id, "version": 2}); !isErr || !strings.Contains(result["text"].(string), "description") {
		t.Fatalf("empty update should be a tool error: %v", result)
	}

	conflict, isErr := h.callTool("complete_task", map[string]any{"task_id": id, "version": 1})
	if !isErr || conflict["details"].(map[string]any)["status"].(float64) != 409 || !strings.Contains(conflict["text"].(string), "get_task_context") {
		t.Fatalf("stale version should be a conflict tool error: %v", conflict)
	}

	current, isErr := h.callTool("get_task_context", map[string]any{"task_id": id})
	if isErr || current["task"].(map[string]any)["version"].(float64) != 2 {
		t.Fatalf("unexpected context: %v", current)
	}
	if _, isErr := h.callTool("complete_task", map[string]any{"task_id": id, "version": 2}); isErr {
		t.Fatal("complete failed")
	}
	if today, _ := h.callTool("list_today_tasks", map[string]any{"date": date}); len(today["tasks"].([]any)) != 0 {
		t.Fatalf("completed task still listed: %v", today)
	}
	if missing, isErr := h.callTool("get_task_context", map[string]any{"task_id": "missing"}); !isErr || missing["details"].(map[string]any)["status"].(float64) != 404 {
		t.Fatalf("missing task should be a 404 tool error: %v", missing)
	}

	projects, isErr := h.callTool("list_projects", nil)
	if isErr || len(projects["projects"].([]any)) != 1 {
		t.Fatalf("unexpected projects: %v", projects)
	}
}

func TestMCPUnavailableAPIIsToolError(t *testing.T) {
	s := newMCPServer(func(ctx context.Context, name string, fn func(*client) (any, error)) (any, error) {
		return session{infoPath: filepath.Join(t.TempDir(), "missing.json"), clientName: name, store: &memoryTokenStore{}}.withClient(ctx, fn)
	})
	h := &mcpHarness{t: t, server: s}
	result, isErr := h.callTool("list_projects", nil)
	if !isErr || !strings.Contains(result["text"].(string), "Open Famo") {
		t.Fatalf("unexpected result: %v", result)
	}
}

func TestMCPCancellationSuppressesResponse(t *testing.T) {
	block := make(chan struct{})
	s := newMCPServer(func(ctx context.Context, _ string, _ func(*client) (any, error)) (any, error) {
		close(block)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	reader, writer := io.Pipe()
	var out bytes.Buffer
	done := make(chan error)
	go func() { done <- s.serve(context.Background(), reader, &out) }()
	fmt.Fprintln(writer, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"list_projects","_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`)
	<-block
	fmt.Fprintln(writer, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":7}}`)
	writer.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 {
		t.Fatalf("cancelled request produced output: %s", &out)
	}
}

func TestCLIProjectsAndAddWithProject(t *testing.T) {
	h := newMCPHarness(t)
	home, err := h.db.CreateProject(t.Context(), tasks.ProjectInput{Name: "Home"})
	if err != nil {
		t.Fatal(err)
	}
	api := newTestAPI(t, h.db)
	var stdout, stderr bytes.Buffer
	if code := Run(t.Context(), []string{"--url", api.url, "add", "--title", "Groceries", "--project", home.ID}, &stdout, &stderr); code != 0 {
		t.Fatalf("add failed: %s", &stderr)
	}
	var created task
	if err := json.Unmarshal(stdout.Bytes(), &created); err != nil || created.ProjectID != home.ID {
		t.Fatalf("unexpected task: %s", &stdout)
	}
	stdout.Reset()
	if code := Run(t.Context(), []string{"--url", api.url, "projects"}, &stdout, &stderr); code != 0 {
		t.Fatalf("projects failed: %s", &stderr)
	}
	var projects []project
	if err := json.Unmarshal(stdout.Bytes(), &projects); err != nil || len(projects) != 1 || projects[0].Name != "Home" {
		t.Fatalf("unexpected projects: %s", &stdout)
	}
}
