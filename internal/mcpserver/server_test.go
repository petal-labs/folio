package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/petal-labs/cortex/v2/pkg/cortex"
	"github.com/petal-labs/cortex/v2/pkg/mcpauth"

	"github.com/petal-labs/folio/internal/project"
)

func newTestServer(t *testing.T) *Server {
	t.Helper()
	client, err := cortex.Open(context.Background(), cortex.WithSQLite(t.TempDir()))
	if err != nil {
		t.Fatalf("cortex.Open: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	eng, err := project.NewEngine(client, &project.EngineOpts{HasEmbeddings: false})
	if err != nil {
		t.Fatalf("project.NewEngine: %v", err)
	}
	srv, err := New(Config{Name: "folio-test", Version: "0.1.0"}, eng)
	if err != nil {
		t.Fatalf("mcpserver.New: %v", err)
	}
	return srv
}

func TestExactlyFiveToolsAndEndToEndFlow(t *testing.T) {
	srv := newTestServer(t)

	// Verify MCP tools/list exposes exactly the 5 Folio tools.
	listReq := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`
	rawResp := srv.MCPServer().HandleMessage(context.Background(), []byte(listReq))
	b, err := json.Marshal(rawResp)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(b, &parsed); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	if len(parsed.Result.Tools) != 5 {
		t.Fatalf("expected exactly 5 tools, got %d: %+v", len(parsed.Result.Tools), parsed.Result.Tools)
	}

	// Simulate an authenticated caller ("claude-code") via mcpauth Principal.
	ctx := mcpauth.WithPrincipal(context.Background(), &mcpauth.Principal{
		Subject:    "claude-code",
		AuthMethod: "static_token",
	})

	// 1. project_update (auto-creates project + attributes automatically to claude-code)
	res, err := srv.handleProjectUpdate(ctx, mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name: "project_update",
			Arguments: map[string]any{
				"project": "folio",
				"kind":    "decision",
				"key":     "auth-mode",
				"content": "Start with static bearer tokens via pkg/mcpauth.",
			},
		},
	})
	if err != nil || res.IsError {
		t.Fatalf("project_update failed: err=%v res=%+v", err, res)
	}
	txt := extractText(res)
	if !strings.Contains(txt, `"agent": "claude-code"`) || !strings.Contains(txt, `"created_project": true`) {
		t.Fatalf("unexpected project_update response:\n%s", txt)
	}

	// 2. project_list
	listRes, err := srv.handleProjectList(ctx, mcp.CallToolRequest{})
	if err != nil || listRes.IsError {
		t.Fatalf("project_list failed: err=%v res=%+v", err, listRes)
	}
	if !strings.Contains(extractText(listRes), `"slug": "folio"`) {
		t.Fatalf("expected folio in project_list:\n%s", extractText(listRes))
	}

	// 3. project_brief
	briefRes, err := srv.handleProjectBrief(ctx, mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name:      "project_brief",
			Arguments: map[string]any{"project": "folio"},
		},
	})
	if err != nil || briefRes.IsError {
		t.Fatalf("project_brief failed: err=%v res=%+v", err, briefRes)
	}
	if !strings.Contains(extractText(briefRes), "auth-mode") {
		t.Fatalf("expected auth-mode in brief:\n%s", extractText(briefRes))
	}

	// 4. project_recall
	recallRes, err := srv.handleProjectRecall(ctx, mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name:      "project_recall",
			Arguments: map[string]any{"project": "folio", "query": "bearer tokens"},
		},
	})
	if err != nil || recallRes.IsError {
		t.Fatalf("project_recall failed: err=%v res=%+v", err, recallRes)
	}
	if !strings.Contains(extractText(recallRes), "auth-mode") {
		t.Fatalf("expected auth-mode in recall:\n%s", extractText(recallRes))
	}

	// 5. project_forget
	forgetRes, err := srv.handleProjectForget(ctx, mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name: "project_forget",
			Arguments: map[string]any{
				"project": "folio",
				"kind":    "decision",
				"key":     "auth-mode",
				"reason":  "Upgraded to OAuth 2.1",
			},
		},
	})
	if err != nil || forgetRes.IsError {
		t.Fatalf("project_forget failed: err=%v res=%+v", err, forgetRes)
	}
	if !strings.Contains(extractText(forgetRes), `"action": "superseded"`) {
		t.Fatalf("expected superseded in forget:\n%s", extractText(forgetRes))
	}
}

func TestStreamableHTTPWithStaticBearerTokenAndNamespaceScope(t *testing.T) {
	srv := newTestServer(t)

	// Seed two projects directly.
	_, err := srv.engine.Init(context.Background(), project.InitInput{Slug: "allowed-proj", Goal: "Visible"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = srv.engine.Init(context.Background(), project.InitInput{Slug: "secret-proj", Goal: "Hidden"})
	if err != nil {
		t.Fatal(err)
	}

	rawToken := "test-codex-secret-token"
	authCfg := mcpauth.DefaultConfig()
	authCfg.Enabled = true
	authCfg.Realm = "folio"
	authCfg.Tokens.Enabled = true
	authCfg.Tokens.Entries = []mcpauth.StaticTokenEntry{
		{
			Name:        "codex",
			TokenSHA256: mcpauth.HashToken(rawToken),
			Namespaces:  []string{"allowed-proj"},
		},
	}

	authenticator, active, err := mcpauth.New(&authCfg)
	if err != nil || !active {
		t.Fatalf("mcpauth.New failed: active=%v err=%v", active, err)
	}

	remote, err := srv.NewRemoteServer(&mcpauth.RemoteConfig{
		Transport:     "http",
		Addr:          "127.0.0.1:0",
		EndpointPath:  "/mcp",
		Stateless:     true,
		Authenticator: authenticator,
	})
	if err != nil {
		t.Fatalf("NewRemoteServer failed: %v", err)
	}

	ts := httptest.NewServer(remote.Handler())
	defer ts.Close()

	// Unauthenticated request -> 401 Unauthorized.
	payload := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"project_list","arguments":{}}}`
	resp, err := http.Post(ts.URL+"/mcp", "application/json", bytes.NewBufferString(payload))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer token, got %d", resp.StatusCode)
	}

	// Authenticated request with codex token -> sees only allowed-proj.
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/mcp", bytes.NewBufferString(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+rawToken)

	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with valid bearer token, got %d", resp2.StatusCode)
	}
	var bodyBuf bytes.Buffer
	_, _ = bodyBuf.ReadFrom(resp2.Body)
	body := bodyBuf.String()
	if !strings.Contains(body, "allowed-proj") {
		t.Fatalf("expected allowed-proj in response, got:\n%s", body)
	}
	if strings.Contains(body, "secret-proj") {
		t.Fatalf("scoped token should not see secret-proj, got:\n%s", body)
	}

	// Attempting to read secret-proj directly should be forbidden.
	deniedPayload := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"project_brief","arguments":{"project":"secret-proj"}}}`
	req3, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", bytes.NewBufferString(deniedPayload))
	req3.Header.Set("Content-Type", "application/json")
	req3.Header.Set("Accept", "application/json, text/event-stream")
	req3.Header.Set("Authorization", "Bearer "+rawToken)
	resp3, err := http.DefaultClient.Do(req3)
	if err != nil {
		t.Fatal(err)
	}
	defer resp3.Body.Close()
	var deniedBuf bytes.Buffer
	_, _ = deniedBuf.ReadFrom(resp3.Body)
	if !strings.Contains(deniedBuf.String(), "forbidden") {
		t.Fatalf("expected forbidden tool error for secret-proj, got:\n%s", deniedBuf.String())
	}
}

func TestBriefResourceAndLoadProjectPrompt(t *testing.T) {
	srv := newTestServer(t)
	ctx := context.Background()

	_, err := srv.engine.Init(ctx, project.InitInput{
		Slug:  "tahiti",
		Name:  "Tahiti",
		Goal:  "Guest runtime",
		Agent: "cli",
	})
	if err != nil {
		t.Fatal(err)
	}

	contents, err := srv.handleBriefResource(ctx, mcp.ReadResourceRequest{
		Params: mcp.ReadResourceParams{URI: "project://tahiti/brief"},
	})
	if err != nil {
		t.Fatalf("handleBriefResource failed: %v", err)
	}
	if len(contents) != 1 {
		t.Fatalf("expected 1 resource content, got %d", len(contents))
	}
	tc, ok := contents[0].(mcp.TextResourceContents)
	if !ok || !strings.Contains(tc.Text, "# Project: Tahiti") {
		t.Fatalf("unexpected resource contents: %+v", contents[0])
	}

	promptRes, err := srv.handleLoadProjectPrompt(ctx, mcp.GetPromptRequest{
		Params: mcp.GetPromptParams{
			Name:      "load_project",
			Arguments: map[string]string{"project": "tahiti"},
		},
	})
	if err != nil {
		t.Fatalf("handleLoadProjectPrompt failed: %v", err)
	}
	if len(promptRes.Messages) != 1 {
		t.Fatalf("expected 1 prompt message, got %d", len(promptRes.Messages))
	}
	msgText, ok := promptRes.Messages[0].Content.(mcp.TextContent)
	if !ok || !strings.Contains(msgText.Text, "project_update") {
		t.Fatalf("unexpected prompt content: %+v", promptRes.Messages[0].Content)
	}
}

func extractText(res *mcp.CallToolResult) string {
	if res == nil || len(res.Content) == 0 {
		return ""
	}
	if tc, ok := res.Content[0].(mcp.TextContent); ok {
		return tc.Text
	}
	return ""
}

func TestHTTPProbesAndAuthenticatorHotReload(t *testing.T) {
	srv := newTestServer(t)

	tok1 := "folio_initial_token_1"
	tok2 := "folio_reloaded_token_2"

	makeAuth := func(name, raw string) *mcpauth.CompositeAuthenticator {
		t.Helper()
		cfg := mcpauth.DefaultConfig()
		cfg.Enabled = true
		cfg.Realm = "folio"
		cfg.Tokens.Enabled = true
		cfg.Tokens.Entries = []mcpauth.StaticTokenEntry{
			{Name: name, TokenSHA256: mcpauth.HashToken(raw)},
		}
		a, active, err := mcpauth.New(&cfg)
		if err != nil || !active {
			t.Fatalf("mcpauth.New failed: active=%v err=%v", active, err)
		}
		return a
	}

	httpSrv, err := srv.NewHTTPServer(&mcpauth.RemoteConfig{
		Transport:     "http",
		Addr:          "127.0.0.1:0",
		EndpointPath:  "/mcp",
		Stateless:     true,
		Authenticator: makeAuth("agent-1", tok1),
	})
	if err != nil {
		t.Fatalf("NewHTTPServer failed: %v", err)
	}

	ts := httptest.NewServer(httpSrv.Handler())
	defer ts.Close()

	// /health and /ready succeed without auth even when /mcp requires bearer tokens.
	for _, path := range []string{"/health", "/ready"} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s failed: %v", path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s expected 200, got %d", path, resp.StatusCode)
		}
	}

	// POST /health -> 405 Method Not Allowed.
	badMethod, err := http.Post(ts.URL+"/health", "text/plain", nil)
	if err != nil {
		t.Fatal(err)
	}
	badMethod.Body.Close()
	if badMethod.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /health expected 405, got %d", badMethod.StatusCode)
	}

	callMCP := func(token string) int {
		t.Helper()
		payload := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	// Before reload: tok1 works, tok2 is rejected.
	if code := callMCP(tok1); code != http.StatusOK {
		t.Fatalf("expected tok1=200 before reload, got %d", code)
	}
	if code := callMCP(tok2); code != http.StatusUnauthorized {
		t.Fatalf("expected tok2=401 before reload, got %d", code)
	}

	// Hot-reload authenticator with tok2 (revoking tok1).
	httpSrv.ReloadAuthenticator(makeAuth("agent-2", tok2))

	if code := callMCP(tok2); code != http.StatusOK {
		t.Fatalf("expected tok2=200 after reload, got %d", code)
	}
	if code := callMCP(tok1); code != http.StatusUnauthorized {
		t.Fatalf("expected tok1=401 after reload, got %d", code)
	}
}

func TestToolErrorLogsInternalDetailsServerSide(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))

	client, err := cortex.Open(context.Background(), cortex.WithSQLite(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })

	eng, err := project.NewEngine(client, &project.EngineOpts{Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := New(Config{Name: "folio-test", Version: "0.1.0", Logger: logger}, eng)
	if err != nil {
		t.Fatal(err)
	}

	res := srv.toolError("project_update", errors.New("sqlite disk I/O error: /secret/path"))
	if !res.IsError {
		t.Fatal("expected IsError=true")
	}
	if got := extractText(res); got != "internal server error" {
		t.Fatalf("expected sanitized client message, got %q", got)
	}
	if !strings.Contains(logBuf.String(), "sqlite disk I/O error") {
		t.Fatalf("expected internal error logged server-side, got:\n%s", logBuf.String())
	}
}

func TestCrossProjectRecallEnforcesNamespaceScoping(t *testing.T) {
	srv := newTestServer(t)
	ctx := context.Background()

	// Seed two projects with matching keyword "quantum".
	for _, p := range []string{"public-proj", "secret-proj"} {
		res, err := srv.handleProjectUpdate(ctx, mcp.CallToolRequest{
			Params: mcp.CallToolParams{
				Name: "project_update",
				Arguments: map[string]any{
					"project": p,
					"kind":    "decision",
					"key":     "crypto-choice",
					"content": "Adopt post-quantum signatures in " + p,
				},
			},
		})
		if err != nil || res.IsError {
			t.Fatalf("seed %s failed: err=%v res=%+v", p, err, res)
		}
	}

	// Unscoped call with omitted project searches both projects.
	resAll, err := srv.handleProjectRecall(ctx, mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name: "project_recall",
			Arguments: map[string]any{
				"query":   "quantum",
				"sources": []any{"state"},
			},
		},
	})
	if err != nil || resAll.IsError {
		t.Fatalf("unscoped project_recall failed: err=%v res=%+v", err, resAll)
	}
	var allOut project.RecallResult
	if err := json.Unmarshal([]byte(extractText(resAll)), &allOut); err != nil {
		t.Fatalf("unmarshal unscoped recall: %v", err)
	}
	if allOut.Project != "*" || len(allOut.CanonicalState) != 2 {
		t.Fatalf("expected 2 cross-project hits, got %+v", allOut)
	}

	// Scoped principal allowed ONLY on public-proj calling project_recall(project="*")
	// MUST NOT receive hits from secret-proj.
	scopedCtx := mcpauth.WithPrincipal(ctx, &mcpauth.Principal{
		Subject:           "scoped-agent",
		NamespaceScoped:   true,
		AllowedNamespaces: []string{"public-proj"},
	})
	resScoped, err := srv.handleProjectRecall(scopedCtx, mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name: "project_recall",
			Arguments: map[string]any{
				"project": "*",
				"query":   "quantum",
				"sources": []any{"state"},
			},
		},
	})
	if err != nil || resScoped.IsError {
		t.Fatalf("scoped project_recall failed: err=%v res=%+v", err, resScoped)
	}
	var scopedOut project.RecallResult
	if err := json.Unmarshal([]byte(extractText(resScoped)), &scopedOut); err != nil {
		t.Fatalf("unmarshal scoped recall: %v", err)
	}
	if len(scopedOut.CanonicalState) != 1 || scopedOut.CanonicalState[0].Project != "public-proj" {
		t.Fatalf("scoped cross-project recall leaked unauthorized project: %+v", scopedOut.CanonicalState)
	}
}

func TestVersionConflictJSONPayloadAndInvalidParams(t *testing.T) {
	srv := newTestServer(t)
	ctx := context.Background()

	// Seed v1 decision.
	res, err := srv.handleProjectUpdate(ctx, mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name: "project_update",
			Arguments: map[string]any{
				"project": "edge-proj",
				"kind":    "decision",
				"key":     "db",
				"content": "Use SQLite",
				"agent":   "claude-code",
			},
		},
	})
	if err != nil || res.IsError {
		t.Fatalf("seed v1 failed: err=%v res=%+v", err, res)
	}

	// Update to v2.
	if _, err := srv.handleProjectUpdate(ctx, mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name: "project_update",
			Arguments: map[string]any{
				"project": "edge-proj",
				"kind":    "decision",
				"key":     "db",
				"content": "Use Postgres",
				"agent":   "codex",
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Stale write with expected_version=1 returns structured version_conflict JSON.
	conflictRes, err := srv.handleProjectUpdate(ctx, mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Name: "project_update",
			Arguments: map[string]any{
				"project":          "edge-proj",
				"kind":             "decision",
				"key":              "db",
				"content":          "Stale overwrite",
				"expected_version": float64(1),
			},
		},
	})
	if err != nil || !conflictRes.IsError {
		t.Fatalf("expected conflict error result, got err=%v res=%+v", err, conflictRes)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(extractText(conflictRes)), &payload); err != nil {
		t.Fatalf("expected JSON conflict payload, got %q: %v", extractText(conflictRes), err)
	}
	if payload["error"] != "version_conflict" || payload["current_agent"] != "codex" {
		t.Fatalf("unexpected conflict payload: %+v", payload)
	}

	// Parameter type validation checks across tools.
	badCases := []struct {
		name string
		call func() (*mcp.CallToolResult, error)
	}{
		{
			name: "non-int recent_limit",
			call: func() (*mcp.CallToolResult, error) {
				return srv.handleProjectBrief(ctx, mcp.CallToolRequest{
					Params: mcp.CallToolParams{Arguments: map[string]any{"project": "edge-proj", "recent_limit": "ten"}},
				})
			},
		},
		{
			name: "fractional expected_version",
			call: func() (*mcp.CallToolResult, error) {
				return srv.handleProjectUpdate(ctx, mcp.CallToolRequest{
					Params: mcp.CallToolParams{Arguments: map[string]any{
						"project": "edge-proj", "kind": "fact", "content": "x", "expected_version": 1.5,
					}},
				})
			},
		},
		{
			name: "non-bool pinned",
			call: func() (*mcp.CallToolResult, error) {
				return srv.handleProjectUpdate(ctx, mcp.CallToolRequest{
					Params: mcp.CallToolParams{Arguments: map[string]any{
						"project": "edge-proj", "kind": "fact", "content": "x", "pinned": "yes",
					}},
				})
			},
		},
		{
			name: "non-array sources",
			call: func() (*mcp.CallToolResult, error) {
				return srv.handleProjectRecall(ctx, mcp.CallToolRequest{
					Params: mcp.CallToolParams{Arguments: map[string]any{
						"project": "edge-proj", "query": "db", "sources": "state",
					}},
				})
			},
		},
		{
			name: "invalid status on project_list",
			call: func() (*mcp.CallToolResult, error) {
				return srv.handleProjectList(ctx, mcp.CallToolRequest{
					Params: mcp.CallToolParams{Arguments: map[string]any{"status": "deleted"}},
				})
			},
		},
		{
			name: "invalid hard_delete type on project_forget",
			call: func() (*mcp.CallToolResult, error) {
				return srv.handleProjectForget(ctx, mcp.CallToolRequest{
					Params: mcp.CallToolParams{Arguments: map[string]any{
						"project": "edge-proj", "kind": "decision", "key": "db", "hard_delete": "true",
					}},
				})
			},
		},
	}

	for _, tc := range badCases {
		res, err := tc.call()
		if err != nil {
			t.Fatalf("%s returned unexpected protocol error: %v", tc.name, err)
		}
		if res == nil || !res.IsError {
			t.Fatalf("%s expected tool error result, got %+v", tc.name, res)
		}
	}

	// Invalid resource URI & scoped authorization rejection.
	if _, err := parseBriefResourceURI("http://edge-proj/brief"); err == nil {
		t.Fatal("expected error for non-project URI scheme")
	}
	if _, err := parseBriefResourceURI("project://edge-proj/other"); err == nil {
		t.Fatal("expected error for non-brief URI path")
	}

	scopedCtx := mcpauth.WithPrincipal(ctx, &mcpauth.Principal{
		Subject:           "restricted",
		NamespaceScoped:   true,
		AllowedNamespaces: []string{"allowed-only"},
	})
	if _, err := srv.handleBriefResource(scopedCtx, mcp.ReadResourceRequest{
		Params: mcp.ReadResourceParams{URI: "project://edge-proj/brief"},
	}); err == nil {
		t.Fatal("expected forbidden error on unauthorized brief resource")
	}
	if _, err := srv.handleLoadProjectPrompt(scopedCtx, mcp.GetPromptRequest{
		Params: mcp.GetPromptParams{Name: "load_project", Arguments: map[string]string{"project": "edge-proj"}},
	}); err == nil {
		t.Fatal("expected forbidden error on unauthorized load_project prompt")
	}
	forgetForbidden, err := srv.handleProjectForget(scopedCtx, mcp.CallToolRequest{
		Params: mcp.CallToolParams{Arguments: map[string]any{"project": "edge-proj", "kind": "decision", "key": "db"}},
	})
	if err != nil || !forgetForbidden.IsError {
		t.Fatalf("expected forbidden tool error on project_forget, got err=%v res=%+v", err, forgetForbidden)
	}
}
