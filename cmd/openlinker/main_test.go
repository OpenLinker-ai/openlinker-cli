package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/OpenLinker-ai/openlinker-cli/pkg/root"
	"github.com/OpenLinker-ai/openlinker-cli/pkg/shared"
)

func TestContextCommandRedactsCredentials(t *testing.T) {
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	code := runCLI([]string{"context"}, strings.NewReader(""), stdout, stderr, testEnv(map[string]string{
		"OPENLINKER_API_BASE":   "http://core.test",
		"OPENLINKER_RUN_ID":     "run-1",
		"OPENLINKER_AGENT_ID":   "agent-1",
		"OPENLINKER_TRACE_ID":   "trace-1",
		"OPENLINKER_USER_TOKEN": "user-secret",
	}))
	if code != 0 {
		t.Fatalf("runCLI() code = %d stderr=%s", code, stderr.String())
	}
	out := stdout.String()
	for _, secret := range []string{"user-secret"} {
		if strings.Contains(out, secret) {
			t.Fatalf("context output leaked %q: %s", secret, out)
		}
	}
	if !strings.Contains(out, `"run_id": "run-1"`) || !strings.Contains(out, `"trace_id": "trace-1"`) {
		t.Fatalf("context output missing run context: %s", out)
	}
	for _, field := range []string{`"cli_version": "dev"`, `"surface_version": "openlinker.cli.v1"`, `"runs.async"`, `"runs.cancel"`, `"tasks.create"`} {
		if !strings.Contains(out, field) {
			t.Fatalf("context output missing %s: %s", field, out)
		}
	}
}

func TestDefaultOptionsUseOnlyCanonicalEnvironment(t *testing.T) {
	opts := shared.DefaultGlobalOptions(testEnv(map[string]string{
		"OPENLINKER_API_BASE":      "http://canonical.test",
		"OPENLINKER_USER_TOKEN":    "ol_user_canonical",
		"OPENLINKER_API_URL":       "http://legacy.test",
		"OPENLINKER_TOKEN":         "legacy-user-token",
		"OPENLINKER_DEMO_JWT":      "legacy-demo-jwt",
		"OPENLINKER_RUNTIME_TOKEN": "legacy-runtime-token",
		"OPENLINKER_AGENT_TOKEN":   "legacy-agent-token",
	}))
	if opts.APIBase != "http://canonical.test" || opts.UserToken != "ol_user_canonical" {
		t.Fatalf("canonical options = %#v", opts)
	}

	legacyOnly := shared.DefaultGlobalOptions(testEnv(map[string]string{
		"OPENLINKER_API_URL":       "http://legacy.test",
		"OPENLINKER_TOKEN":         "legacy-user-token",
		"OPENLINKER_DEMO_JWT":      "legacy-demo-jwt",
		"OPENLINKER_RUNTIME_TOKEN": "legacy-runtime-token",
		"OPENLINKER_AGENT_TOKEN":   "legacy-agent-token",
	}))
	if legacyOnly.APIBase != "https://openlinker.ai" || legacyOnly.UserToken != "" {
		t.Fatalf("legacy aliases were accepted: %#v", legacyOnly)
	}
}

func TestContextReportsEffectiveDefaultAPIBase(t *testing.T) {
	tests := []struct {
		name string
		args []string
		env  map[string]string
		want string
	}{
		{name: "hosted default", want: "https://openlinker.ai"},
		{name: "empty environment", env: map[string]string{"OPENLINKER_API_BASE": "", "OPENLINKER_URL": ""}, want: "https://openlinker.ai"},
		{name: "URL environment", env: map[string]string{"OPENLINKER_URL": "http://localhost:8080"}, want: "http://localhost:8080"},
		{name: "API environment takes precedence", env: map[string]string{"OPENLINKER_API_BASE": "https://core.example", "OPENLINKER_URL": "https://fallback.example"}, want: "https://core.example"},
		{name: "flag takes precedence", args: []string{"--api", "https://override.example"}, env: map[string]string{"OPENLINKER_API_BASE": "https://core.example", "OPENLINKER_URL": "https://fallback.example"}, want: "https://override.example"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
			args := append(append([]string{}, tt.args...), "context")
			if code := runCLI(args, strings.NewReader(""), stdout, stderr, testEnv(tt.env)); code != 0 {
				t.Fatalf("runCLI() code = %d stderr=%s", code, stderr.String())
			}
			var result struct {
				APIBase string `json:"api_base"`
			}
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result.APIBase != tt.want {
				t.Fatalf("api_base = %q, want %q", result.APIBase, tt.want)
			}
		})
	}
}

func TestRemovedRuntimeInterfacesAreRejected(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "runtime token flag", args: []string{"--runtime-token", "legacy", "context"}, want: "unknown flag: --runtime-token"},
		{name: "delegate command", args: []string{"delegate", "--agent", "agent-child"}, want: "unknown command \"delegate\""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout := &bytes.Buffer{}
			stderr := &bytes.Buffer{}
			if code := runCLI(tt.args, strings.NewReader(""), stdout, stderr, testEnv(nil)); code == 0 {
				t.Fatalf("runCLI(%v) succeeded stdout=%s", tt.args, stdout.String())
			}
			if !strings.Contains(stderr.String(), tt.want) {
				t.Fatalf("stderr = %q, want %q", stderr.String(), tt.want)
			}
		})
	}
}

func TestRunCommandSendsUserTokenAndInput(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/run" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer user-token" {
			t.Fatalf("Authorization = %q", got)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["agent_id"] != testRunAgentID {
			t.Fatalf("agent_id = %v", body["agent_id"])
		}
		input := body["input"].(map[string]any)
		if input["task"] != "hello" {
			t.Fatalf("input = %#v", input)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"run_id": "run-started",
			"status": "success",
			"output": map[string]any{"ok": true},
		})
	}))
	defer server.Close()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	code := runCLI([]string{
		"--api", server.URL,
		"--token", "user-token",
		"run",
		"--agent", testRunAgentID,
		"--input", `{"task":"hello"}`,
	}, strings.NewReader(""), stdout, stderr, testEnv(nil))
	if code != 0 {
		t.Fatalf("runCLI() code = %d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"run_id": "run-started"`) {
		t.Fatalf("stdout = %s", stdout.String())
	}
}

func TestRunCommandSupportsAsyncAndIdempotency(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/runs" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Idempotency-Key"); got != "plugin-request-1" {
			t.Fatalf("Idempotency-Key = %q", got)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if _, exists := body["idempotency_key"]; exists {
			t.Fatalf("idempotency key leaked into body: %#v", body)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"run_id": "run-async",
			"status": "pending",
		})
	}))
	defer server.Close()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	code := runCLI([]string{
		"--api", server.URL,
		"--token", "user-token",
		"run",
		"--agent", testRunAgentID,
		"--text", "hello",
		"--async",
		"--idempotency-key", "plugin-request-1",
	}, strings.NewReader(""), stdout, stderr, testEnv(nil))
	if code != 0 {
		t.Fatalf("runCLI() code = %d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"run_id": "run-async"`) {
		t.Fatalf("stdout = %s", stdout.String())
	}
}

func TestTasksCreateCommand(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/tasks/recommend" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["query"] != "summarize this" || body["template_id"] != "summary" {
			t.Fatalf("body = %#v", body)
		}
		if got := body["skill_ids"].([]any); len(got) != 1 || got[0] != "summary" {
			t.Fatalf("skill_ids = %#v", body["skill_ids"])
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"task_id":    "task-1",
			"visibility": "private",
			"recommendations": []map[string]any{{
				"agent":       map[string]any{"id": "agent-1", "slug": "writer", "name": "Writer"},
				"match_score": 0.9,
				"why":         "matches summary",
			}},
		})
	}))
	defer server.Close()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	code := runCLI([]string{
		"--api", server.URL,
		"--token", "user-token",
		"tasks", "create",
		"--query", "summarize this",
		"--template", "summary",
		"--skill", "summary",
		"--mcp-tool", "search_agents",
		"--agent-slug", "writer",
	}, strings.NewReader(""), stdout, stderr, testEnv(nil))
	if code != 0 {
		t.Fatalf("runCLI() code = %d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"task_id": "task-1"`) || !strings.Contains(stdout.String(), `"slug": "writer"`) {
		t.Fatalf("stdout = %s", stdout.String())
	}
}

func TestRunsCancelCommand(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/runs/run-1/cancel" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"run_id":       "run-1",
			"status":       "running",
			"cancel_state": "requested",
		})
	}))
	defer server.Close()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	code := runCLI([]string{
		"--api", server.URL,
		"--token", "user-token",
		"runs", "cancel", "run-1",
	}, strings.NewReader(""), stdout, stderr, testEnv(nil))
	if code != 0 {
		t.Fatalf("runCLI() code = %d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"cancel_state": "requested"`) {
		t.Fatalf("stdout = %s", stdout.String())
	}
}

func TestRunsChildrenCommand(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/runs/parent-run/children" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer user-token" {
			t.Fatalf("Authorization = %q", got)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"items": []map[string]any{
				{"child_run_id": "child-1", "status": "success"},
			},
		})
	}))
	defer server.Close()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	code := runCLI([]string{
		"--api", server.URL,
		"--token", "user-token",
		"runs",
		"children",
		"--id", "parent-run",
	}, strings.NewReader(""), stdout, stderr, testEnv(nil))
	if code != 0 {
		t.Fatalf("runCLI() code = %d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"child_run_id": "child-1"`) {
		t.Fatalf("stdout = %s", stdout.String())
	}
}

func TestPayloadTreatsPlainTextAsTextInput(t *testing.T) {
	payload, err := shared.Payload(strings.NewReader(""), "hello world", "", "")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"text":"hello world"`) {
		t.Fatalf("payload = %#v", payload)
	}
}

const testRunAgentID = "6f1c2b4e-8d2a-4c11-9a77-1f0e3b5d7c90"

func TestRunContextInterruptStopsWaitingWithoutCancelingRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var cancelRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/run":
			_ = json.NewEncoder(w).Encode(map[string]any{"run_id": "run-wait", "status": "running", "a2a_context": map[string]any{"protocol_context_id": "ctx-run-wait"}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/runs/run-wait":
			cancel()
			_ = json.NewEncoder(w).Encode(map[string]any{"run_id": "run-wait", "status": "running"})
		case strings.HasSuffix(r.URL.Path, "/cancel"):
			cancelRequests.Add(1)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	code := root.RunContext(ctx, []string{
		"--api", server.URL,
		"--token", "user-token",
		"run",
		"--agent", testRunAgentID,
		"--text", "hello",
	}, strings.NewReader(""), stdout, stderr, testEnv(nil))
	if code != 1 {
		t.Fatalf("code = %d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"run_id": "run-wait"`) {
		t.Fatalf("stdout = %s", stdout.String())
	}
	if !strings.Contains(stderr.String(), "openlinker: stopped waiting for run run-wait (running)") || strings.Count(stderr.String(), "stopped waiting") != 1 {
		t.Fatalf("stderr = %s", stderr.String())
	}
	if !strings.Contains(stderr.String(), "conversation: ctx-run-wait") {
		t.Fatalf("stderr = %s", stderr.String())
	}
	if cancelRequests.Load() != 0 {
		t.Fatal("interrupt must not cancel the run")
	}
}

func testEnv(values map[string]string) func(string) string {
	return func(key string) string {
		if values == nil {
			return ""
		}
		return values[key]
	}
}
