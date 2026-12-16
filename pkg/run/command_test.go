package runcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OpenLinker-ai/openlinker-cli/pkg/shared"
)

const testAgentID = "6f1c2b4e-8d2a-4c11-9a77-1f0e3b5d7c90"

type fakeCore struct {
	t        *testing.T
	mu       sync.Mutex
	requests []recordedRequest
	create   func(w http.ResponseWriter, r *http.Request)
	poll     func(n int, w http.ResponseWriter, r *http.Request)
	agent    func(w http.ResponseWriter, r *http.Request)
	polls    int
}

type recordedRequest struct {
	Method string
	Path   string
	Body   map[string]any
	Raw    string
}

func newFakeCore(t *testing.T) (*fakeCore, *httptest.Server) {
	core := &fakeCore{t: t}
	server := httptest.NewServer(http.HandlerFunc(core.serve))
	t.Cleanup(server.Close)
	return core, server
}

func (c *fakeCore) serve(w http.ResponseWriter, r *http.Request) {
	raw := new(bytes.Buffer)
	_, _ = raw.ReadFrom(r.Body)
	var body map[string]any
	if raw.Len() > 0 {
		_ = json.Unmarshal(raw.Bytes(), &body)
	}
	c.mu.Lock()
	c.requests = append(c.requests, recordedRequest{Method: r.Method, Path: r.URL.Path, Body: body, Raw: raw.String()})
	c.mu.Unlock()
	switch {
	case r.Method == http.MethodPost && (r.URL.Path == "/api/v1/run" || r.URL.Path == "/api/v1/runs"):
		if c.create == nil {
			c.t.Errorf("unexpected create %s", r.URL.Path)
			http.Error(w, "unexpected", http.StatusTeapot)
			return
		}
		c.create(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/runs/"):
		c.mu.Lock()
		c.polls++
		n := c.polls
		c.mu.Unlock()
		if c.poll == nil {
			c.t.Errorf("unexpected poll %s", r.URL.Path)
			http.Error(w, "unexpected", http.StatusTeapot)
			return
		}
		c.poll(n, w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/agents/"):
		if c.agent == nil {
			c.t.Errorf("unexpected agent lookup %s", r.URL.Path)
			http.Error(w, "unexpected", http.StatusTeapot)
			return
		}
		c.agent(w, r)
	default:
		c.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		http.Error(w, "unexpected", http.StatusTeapot)
	}
}

func (c *fakeCore) snapshot() []recordedRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]recordedRequest(nil), c.requests...)
}

func (c *fakeCore) count(method, prefix string) int {
	total := 0
	for _, request := range c.snapshot() {
		if request.Method == method && strings.HasPrefix(request.Path, prefix) {
			total++
		}
	}
	return total
}

func writeRun(w http.ResponseWriter, run map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(run)
}

func runningRun(id string) map[string]any {
	return map[string]any{
		"run_id":      id,
		"status":      "running",
		"a2a_context": map[string]any{"protocol_context_id": "ctx-" + id, "root_context_id": "ctx-" + id, "protocol_task_id": id, "source": "a2a_protocol"},
	}
}

func terminalRun(id, status string) map[string]any {
	run := runningRun(id)
	run["status"] = status
	run["output"] = map[string]any{"answer": "done"}
	return run
}

func writeCoreError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": code, "message": message}})
}

type execResult struct {
	stdout string
	stderr string
	err    error
}

func fastPolling(t *testing.T) {
	previous := waitPolicy
	waitPolicy = pollPolicy{initial: 10 * time.Millisecond, max: 30 * time.Millisecond, factor: 1.5, perRequest: 15 * time.Second}
	t.Cleanup(func() { waitPolicy = previous })
}

func execRun(t *testing.T, ctx context.Context, server *httptest.Server, timeout time.Duration, saved bool, args ...string) execResult {
	t.Helper()
	if ctx == nil {
		ctx = context.Background()
	}
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	opts := shared.GlobalOptions{APIBase: server.URL, UserToken: "user-token", Timeout: timeout, SavedCredential: saved}
	cmd := New(shared.IO{Stdin: strings.NewReader(""), Stdout: stdout, Stderr: stderr, Getenv: func(string) string { return "" }}, &opts)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetOut(stderr)
	cmd.SetErr(stderr)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(ctx)
	return execResult{stdout: stdout.String(), stderr: stderr.String(), err: err}
}

func decodeStdout(t *testing.T, raw string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("stdout is not one JSON object: %v\n%s", err, raw)
	}
	return out
}

func TestSyncRunWaitsUntilTerminal(t *testing.T) {
	fastPolling(t)
	core, server := newFakeCore(t)
	core.create = func(w http.ResponseWriter, r *http.Request) { writeRun(w, runningRun("run-1")) }
	core.poll = func(n int, w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/runs/run-1" {
			t.Errorf("poll path = %s", r.URL.Path)
		}
		if n < 3 {
			writeRun(w, runningRun("run-1"))
			return
		}
		writeRun(w, terminalRun("run-1", "success"))
	}
	result := execRun(t, nil, server, 5*time.Second, false, "--agent", testAgentID, "--text", "hello")
	if result.err != nil {
		t.Fatalf("err = %v stderr=%s", result.err, result.stderr)
	}
	out := decodeStdout(t, result.stdout)
	if out["status"] != "success" || out["output"] == nil {
		t.Fatalf("stdout = %s", result.stdout)
	}
	if got := core.count(http.MethodGet, "/api/v1/runs/"); got != 3 {
		t.Fatalf("polls = %d", got)
	}
	if !strings.Contains(result.stderr, "conversation: ctx-run-1 (pass --conversation-id ctx-run-1 to continue it)") {
		t.Fatalf("stderr = %q", result.stderr)
	}
}

func TestSyncRunTerminalOnCreateDoesNotPoll(t *testing.T) {
	fastPolling(t)
	core, server := newFakeCore(t)
	core.create = func(w http.ResponseWriter, r *http.Request) { writeRun(w, terminalRun("run-1", "success")) }
	result := execRun(t, nil, server, 5*time.Second, false, "--agent", testAgentID, "--text", "hello")
	if result.err != nil {
		t.Fatalf("err = %v", result.err)
	}
	if decodeStdout(t, result.stdout)["status"] != "success" {
		t.Fatalf("stdout = %s", result.stdout)
	}
	if got := core.count(http.MethodGet, "/api/v1/runs/"); got != 0 {
		t.Fatalf("polls = %d", got)
	}
}

func TestSyncRunEndsOnEveryTerminalStatusWithSuccessExit(t *testing.T) {
	fastPolling(t)
	for _, status := range []string{"failed", "timeout", "canceled"} {
		t.Run(status, func(t *testing.T) {
			core, server := newFakeCore(t)
			core.create = func(w http.ResponseWriter, r *http.Request) { writeRun(w, runningRun("run-1")) }
			core.poll = func(n int, w http.ResponseWriter, r *http.Request) { writeRun(w, terminalRun("run-1", status)) }
			result := execRun(t, nil, server, 5*time.Second, false, "--agent", testAgentID, "--text", "hello")
			if result.err != nil {
				t.Fatalf("err = %v", result.err)
			}
			if decodeStdout(t, result.stdout)["status"] != status {
				t.Fatalf("stdout = %s", result.stdout)
			}
		})
	}
}

func TestSyncRunKeepsReplayedFromCreate(t *testing.T) {
	fastPolling(t)
	replayedCreate := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Idempotency-Replayed", "true")
		writeRun(w, runningRun("run-1"))
	}
	t.Run("terminal", func(t *testing.T) {
		core, server := newFakeCore(t)
		core.create = replayedCreate
		core.poll = func(n int, w http.ResponseWriter, r *http.Request) { writeRun(w, terminalRun("run-1", "success")) }
		result := execRun(t, nil, server, 5*time.Second, false, "--agent", testAgentID, "--text", "hello", "--idempotency-key", "k1")
		if result.err != nil {
			t.Fatalf("err = %v", result.err)
		}
		if decodeStdout(t, result.stdout)["replayed"] != true {
			t.Fatalf("stdout = %s", result.stdout)
		}
	})
	t.Run("deadline", func(t *testing.T) {
		core, server := newFakeCore(t)
		core.create = replayedCreate
		core.poll = func(n int, w http.ResponseWriter, r *http.Request) { writeRun(w, runningRun("run-1")) }
		result := execRun(t, nil, server, 200*time.Millisecond, false, "--agent", testAgentID, "--text", "hello", "--idempotency-key", "k1")
		if result.err == nil {
			t.Fatal("expected deadline error")
		}
		if decodeStdout(t, result.stdout)["replayed"] != true {
			t.Fatalf("stdout = %s", result.stdout)
		}
	})
}

func TestSyncRunRetriesTransientPollFailures(t *testing.T) {
	fastPolling(t)
	core, server := newFakeCore(t)
	core.create = func(w http.ResponseWriter, r *http.Request) { writeRun(w, runningRun("run-1")) }
	var retryWait atomic.Int64
	core.poll = func(n int, w http.ResponseWriter, r *http.Request) {
		switch n {
		case 1:
			writeCoreError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "try later")
		case 2:
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				t.Error("no hijacker")
				return
			}
			conn, _, err := hijacker.Hijack()
			if err == nil {
				_ = conn.Close()
			}
		case 3:
			w.Header().Set("Retry-After", "1")
			retryWait.Store(time.Now().UnixNano())
			writeCoreError(w, http.StatusTooManyRequests, "RATE_LIMITED", "slow down")
		default:
			if waited := time.Since(time.Unix(0, retryWait.Load())); waited < 900*time.Millisecond {
				t.Errorf("Retry-After not honored: %s", waited)
			}
			writeRun(w, terminalRun("run-1", "success"))
		}
	}
	result := execRun(t, nil, server, 10*time.Second, false, "--agent", testAgentID, "--text", "hello")
	if result.err != nil {
		t.Fatalf("err = %v stderr=%s", result.err, result.stderr)
	}
	if decodeStdout(t, result.stdout)["status"] != "success" {
		t.Fatalf("stdout = %s", result.stdout)
	}
	if got := core.count(http.MethodGet, "/api/v1/runs/"); got != 4 {
		t.Fatalf("polls = %d", got)
	}
}

func TestSyncRunRetriesPerRequestTimeout(t *testing.T) {
	previous := waitPolicy
	waitPolicy = pollPolicy{initial: 10 * time.Millisecond, max: 30 * time.Millisecond, factor: 1.5, perRequest: 100 * time.Millisecond}
	t.Cleanup(func() { waitPolicy = previous })
	core, server := newFakeCore(t)
	core.create = func(w http.ResponseWriter, r *http.Request) { writeRun(w, runningRun("run-1")) }
	core.poll = func(n int, w http.ResponseWriter, r *http.Request) {
		if n == 1 {
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
			return
		}
		writeRun(w, terminalRun("run-1", "success"))
	}
	result := execRun(t, nil, server, 5*time.Second, false, "--agent", testAgentID, "--text", "hello")
	if result.err != nil {
		t.Fatalf("err = %v", result.err)
	}
	if decodeStdout(t, result.stdout)["status"] != "success" {
		t.Fatalf("stdout = %s", result.stdout)
	}
	if got := core.count(http.MethodGet, "/api/v1/runs/"); got != 2 {
		t.Fatalf("polls = %d", got)
	}
}

func TestSyncRunPollRedirectIsFatalWithExplicitToken(t *testing.T) {
	fastPolling(t)
	core, server := newFakeCore(t)
	core.create = func(w http.ResponseWriter, r *http.Request) { writeRun(w, runningRun("run-1")) }
	core.poll = func(n int, w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/runs/run-1" {
			http.Redirect(w, r, "/api/v1/runs/run-1-moved", http.StatusFound)
			return
		}
		writeRun(w, terminalRun("run-1", "success"))
	}
	result := execRun(t, nil, server, 5*time.Second, false, "--agent", testAgentID, "--text", "hello")
	if result.err == nil || !strings.Contains(result.err.Error(), "waiting for run run-1") || !strings.Contains(result.err.Error(), "302") {
		t.Fatalf("err = %v", result.err)
	}
	if decodeStdout(t, result.stdout)["status"] != "running" {
		t.Fatalf("stdout = %s", result.stdout)
	}
	if got := core.count(http.MethodGet, "/api/v1/runs/"); got != 1 {
		t.Fatalf("polls = %d", got)
	}
}

func TestRunLookupStillFollowsRedirectWithExplicitToken(t *testing.T) {
	fastPolling(t)
	core, server := newFakeCore(t)
	core.create = func(w http.ResponseWriter, r *http.Request) { writeRun(w, terminalRun("run-1", "success")) }
	core.agent = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/agents/old-slug" {
			http.Redirect(w, r, "/api/v1/agents/new-slug", http.StatusMovedPermanently)
			return
		}
		writeRun(w, map[string]any{"id": testAgentID, "slug": "new-slug"})
	}
	result := execRun(t, nil, server, 5*time.Second, false, "--agent", "old-slug", "--text", "hello")
	if result.err != nil {
		t.Fatalf("err = %v", result.err)
	}
}

func TestSyncRunDeadlineWithEmptyStatusSaysUnknown(t *testing.T) {
	fastPolling(t)
	core, server := newFakeCore(t)
	core.create = func(w http.ResponseWriter, r *http.Request) { writeRun(w, map[string]any{"run_id": "run-1"}) }
	core.poll = func(n int, w http.ResponseWriter, r *http.Request) { writeRun(w, map[string]any{"run_id": "run-1"}) }
	result := execRun(t, nil, server, 200*time.Millisecond, false, "--agent", testAgentID, "--text", "hello")
	if result.err == nil || !strings.Contains(result.err.Error(), "run run-1 is still unknown after 200ms") {
		t.Fatalf("err = %v", result.err)
	}
}

func TestSyncRunStopsOnFatalPollErrors(t *testing.T) {
	fastPolling(t)
	cases := []struct {
		name  string
		saved bool
		poll  func(w http.ResponseWriter, r *http.Request)
		want  []string
	}{
		{name: "unauthorized", poll: func(w http.ResponseWriter, r *http.Request) {
			writeCoreError(w, http.StatusUnauthorized, "UNAUTHORIZED", "bad token")
		}, want: []string{"run-1", "UNAUTHORIZED"}},
		{name: "forbidden", poll: func(w http.ResponseWriter, r *http.Request) {
			writeCoreError(w, http.StatusForbidden, "FORBIDDEN", "missing grant")
		}, want: []string{"run-1", "runs:read", "--async"}},
		{name: "not found", poll: func(w http.ResponseWriter, r *http.Request) {
			writeCoreError(w, http.StatusNotFound, "NOT_FOUND", "run not found")
		}, want: []string{"run-1", "NOT_FOUND"}},
		{name: "redirect with saved credential", saved: true, poll: func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://elsewhere.test/runs/run-1", http.StatusFound)
		}, want: []string{"run-1", "302"}},
		{name: "oversized body", poll: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"run_id":"run-1","status":"running","pad":"`))
			_, _ = w.Write(bytes.Repeat([]byte("x"), 4<<20))
			_, _ = w.Write([]byte(`"}`))
		}, want: []string{"run-1", "exceeds"}},
		{name: "malformed json", poll: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"run_id":`))
		}, want: []string{"run-1", "decode"}},
		{name: "different run id", poll: func(w http.ResponseWriter, r *http.Request) {
			writeRun(w, terminalRun("run-2", "success"))
		}, want: []string{"run-1", "run-2"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			core, server := newFakeCore(t)
			core.create = func(w http.ResponseWriter, r *http.Request) { writeRun(w, runningRun("run-1")) }
			core.poll = func(n int, w http.ResponseWriter, r *http.Request) { tc.poll(w, r) }
			result := execRun(t, nil, server, 5*time.Second, tc.saved, "--agent", testAgentID, "--text", "hello")
			if result.err == nil {
				t.Fatal("expected error")
			}
			for _, want := range tc.want {
				if !strings.Contains(result.err.Error(), want) {
					t.Fatalf("err = %q, want %q", result.err, want)
				}
			}
			out := decodeStdout(t, result.stdout)
			if out["run_id"] != "run-1" || out["status"] != "running" {
				t.Fatalf("stdout = %s", result.stdout)
			}
			if got := core.count(http.MethodGet, "/api/v1/runs/"); got != 1 {
				t.Fatalf("polls = %d", got)
			}
		})
	}
}

func TestSyncRunWithoutRunIDCannotWait(t *testing.T) {
	fastPolling(t)
	core, server := newFakeCore(t)
	core.create = func(w http.ResponseWriter, r *http.Request) { writeRun(w, map[string]any{"status": "running"}) }
	result := execRun(t, nil, server, 5*time.Second, false, "--agent", testAgentID, "--text", "hello")
	if result.err == nil || !strings.Contains(result.err.Error(), "run created without run_id; cannot wait for it") {
		t.Fatalf("err = %v", result.err)
	}
	if decodeStdout(t, result.stdout)["status"] != "running" {
		t.Fatalf("stdout = %s", result.stdout)
	}
}

func TestSyncRunDeadlineDuringBackoff(t *testing.T) {
	previous := waitPolicy
	waitPolicy = pollPolicy{initial: 10 * time.Millisecond, max: 2 * time.Second, factor: 50, perRequest: 15 * time.Second}
	t.Cleanup(func() { waitPolicy = previous })
	core, server := newFakeCore(t)
	core.create = func(w http.ResponseWriter, r *http.Request) { writeRun(w, runningRun("run-1")) }
	core.poll = func(n int, w http.ResponseWriter, r *http.Request) { writeRun(w, runningRun("run-1")) }
	started := time.Now()
	result := execRun(t, nil, server, 300*time.Millisecond, false, "--agent", testAgentID, "--text", "hello")
	if elapsed := time.Since(started); elapsed > 1500*time.Millisecond {
		t.Fatalf("deadline not enforced during backoff: %s", elapsed)
	}
	assertLocalDeadline(t, result)
}

func TestSyncRunDeadlineDuringInFlightPoll(t *testing.T) {
	fastPolling(t)
	core, server := newFakeCore(t)
	core.create = func(w http.ResponseWriter, r *http.Request) { writeRun(w, runningRun("run-1")) }
	core.poll = func(n int, w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}
	started := time.Now()
	result := execRun(t, nil, server, 300*time.Millisecond, false, "--agent", testAgentID, "--text", "hello")
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("deadline not enforced during poll: %s", elapsed)
	}
	assertLocalDeadline(t, result)
}

func assertLocalDeadline(t *testing.T, result execResult) {
	t.Helper()
	if result.err == nil {
		t.Fatal("expected deadline error")
	}
	for _, want := range []string{"run run-1 is still running after 300ms", "openlinker runs get --id run-1", "--timeout"} {
		if !strings.Contains(result.err.Error(), want) {
			t.Fatalf("err = %q, want %q", result.err, want)
		}
	}
	out := decodeStdout(t, result.stdout)
	if out["run_id"] != "run-1" || out["status"] != "running" {
		t.Fatalf("stdout = %s", result.stdout)
	}
}

func TestSyncRunInterruptWhilePollingLeavesRunRunning(t *testing.T) {
	fastPolling(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	core, server := newFakeCore(t)
	core.create = func(w http.ResponseWriter, r *http.Request) { writeRun(w, runningRun("run-1")) }
	core.poll = func(n int, w http.ResponseWriter, r *http.Request) {
		if n == 2 {
			cancel()
		}
		writeRun(w, runningRun("run-1"))
	}
	result := execRun(t, ctx, server, 5*time.Second, false, "--agent", testAgentID, "--text", "hello")
	if result.err == nil {
		t.Fatal("expected interrupt error")
	}
	for _, want := range []string{"stopped waiting for run run-1 (running)", "continues", "openlinker runs get --id run-1"} {
		if !strings.Contains(result.err.Error(), want) {
			t.Fatalf("err = %q, want %q", result.err, want)
		}
	}
	if decodeStdout(t, result.stdout)["run_id"] != "run-1" {
		t.Fatalf("stdout = %s", result.stdout)
	}
	if got := core.count(http.MethodPost, "/api/v1/runs/"); got != 0 {
		t.Fatalf("cancel requests = %d", got)
	}
}

func TestSyncRunInterruptBeforeCreatePrintsNothing(t *testing.T) {
	fastPolling(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	core, server := newFakeCore(t)
	core.create = func(w http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
	}
	result := execRun(t, ctx, server, 5*time.Second, false, "--agent", testAgentID, "--text", "hello")
	if result.err == nil {
		t.Fatal("expected error")
	}
	if result.stdout != "" || strings.Contains(result.stderr, "conversation:") {
		t.Fatalf("stdout=%q stderr=%q", result.stdout, result.stderr)
	}
}

func TestRunCreateFailurePrintsNoConversation(t *testing.T) {
	fastPolling(t)
	core, server := newFakeCore(t)
	core.create = func(w http.ResponseWriter, r *http.Request) {
		writeCoreError(w, http.StatusBadRequest, "INVALID_INPUT", "bad input")
	}
	result := execRun(t, nil, server, 5*time.Second, false, "--agent", testAgentID, "--text", "hello")
	if result.err == nil || !strings.Contains(result.err.Error(), "INVALID_INPUT") {
		t.Fatalf("err = %v", result.err)
	}
	if result.stdout != "" || strings.Contains(result.stderr, "conversation:") {
		t.Fatalf("stdout=%q stderr=%q", result.stdout, result.stderr)
	}
}

func TestAsyncRunCreatesOnceWithoutPolling(t *testing.T) {
	fastPolling(t)
	core, server := newFakeCore(t)
	core.create = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/runs" {
			t.Errorf("path = %s", r.URL.Path)
		}
		writeRun(w, runningRun("run-1"))
	}
	result := execRun(t, nil, server, 5*time.Second, false, "--agent", testAgentID, "--text", "hello", "--async")
	if result.err != nil {
		t.Fatalf("err = %v", result.err)
	}
	if decodeStdout(t, result.stdout)["status"] != "running" {
		t.Fatalf("stdout = %s", result.stdout)
	}
	if got := len(core.snapshot()); got != 1 {
		t.Fatalf("requests = %d", got)
	}
	body := core.snapshot()[0].Body
	if ctxValue, ok := body["a2a_context"].(map[string]any); !ok || len(ctxValue) != 0 {
		t.Fatalf("a2a_context = %#v", body["a2a_context"])
	}
	if !strings.Contains(result.stderr, "conversation: ctx-run-1") {
		t.Fatalf("stderr = %q", result.stderr)
	}
}

func TestRunSendsConversationContext(t *testing.T) {
	fastPolling(t)
	cases := []struct {
		name     string
		args     []string
		want     map[string]any
		wantHint bool
	}{
		{name: "no flags", args: nil, want: map[string]any{}, wantHint: true},
		{name: "conversation id", args: []string{"--conversation-id", "  conv-7  "}, want: map[string]any{"protocol_context_id": "conv-7", "root_context_id": "conv-7"}},
		{name: "protocol task id", args: []string{"--protocol-task-id", " task-3 "}, want: map[string]any{"protocol_task_id": "task-3"}, wantHint: true},
		{name: "root only json", args: []string{"--a2a-context", `{"root_context_id":" root-1 "}`}, want: map[string]any{"root_context_id": "root-1"}},
		{name: "matching values", args: []string{"--a2a-context", `{"protocol_context_id":"conv-7","protocol_task_id":"task-3"}`, "--conversation-id", "conv-7", "--protocol-task-id", "task-3"}, want: map[string]any{"protocol_context_id": "conv-7", "root_context_id": "conv-7", "protocol_task_id": "task-3"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			core, server := newFakeCore(t)
			core.create = func(w http.ResponseWriter, r *http.Request) { writeRun(w, terminalRun("run-1", "success")) }
			args := append([]string{"--agent", testAgentID, "--text", "hello"}, tc.args...)
			result := execRun(t, nil, server, 5*time.Second, false, args...)
			if result.err != nil {
				t.Fatalf("err = %v", result.err)
			}
			requests := core.snapshot()
			if len(requests) != 1 {
				t.Fatalf("requests = %d", len(requests))
			}
			got, ok := requests[0].Body["a2a_context"].(map[string]any)
			if !ok {
				t.Fatalf("body = %s", requests[0].Raw)
			}
			gotJSON, _ := json.Marshal(got)
			wantJSON, _ := json.Marshal(tc.want)
			if string(gotJSON) != string(wantJSON) {
				t.Fatalf("a2a_context = %s, want %s", gotJSON, wantJSON)
			}
			if hint := strings.Contains(result.stderr, "conversation: ctx-run-1"); hint != tc.wantHint {
				t.Fatalf("hint = %v stderr = %q", hint, result.stderr)
			}
		})
	}
}

func TestRunRejectsInvalidConversationFlagsBeforeAnyRequest(t *testing.T) {
	fastPolling(t)
	cases := []struct {
		name string
		args []string
		want string
	}{
		{name: "conversation conflict", args: []string{"--a2a-context", `{"protocol_context_id":"a"}`, "--conversation-id", "b"}, want: "--conversation-id conflicts with --a2a-context"},
		{name: "root conflict", args: []string{"--a2a-context", `{"root_context_id":"a"}`, "--conversation-id", "b"}, want: "--conversation-id conflicts with --a2a-context"},
		{name: "task conflict", args: []string{"--a2a-context", `{"protocol_task_id":"a"}`, "--protocol-task-id", "b"}, want: "--protocol-task-id conflicts with --a2a-context"},
		{name: "null", args: []string{"--a2a-context", "null"}, want: "--a2a-context must be a JSON object"},
		{name: "empty", args: []string{"--a2a-context", ""}, want: "--a2a-context must be a JSON object"},
		{name: "blank", args: []string{"--a2a-context", "  "}, want: "--a2a-context must be a JSON object"},
		{name: "array", args: []string{"--a2a-context", "[]"}, want: "--a2a-context must be a JSON object"},
		{name: "scalar", args: []string{"--a2a-context", `"x"`}, want: "--a2a-context must be a JSON object"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			core, server := newFakeCore(t)
			args := append([]string{"--agent", testAgentID, "--text", "hello"}, tc.args...)
			result := execRun(t, nil, server, 5*time.Second, false, args...)
			if result.err == nil || !strings.Contains(result.err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", result.err, tc.want)
			}
			if got := len(core.snapshot()); got != 0 {
				t.Fatalf("requests = %d", got)
			}
		})
	}
}

func TestRunResolvesAgentSlug(t *testing.T) {
	fastPolling(t)
	core, server := newFakeCore(t)
	core.agent = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/agents/listing-review-doctor" {
			t.Errorf("lookup path = %s", r.URL.Path)
		}
		writeRun(w, map[string]any{"id": testAgentID, "slug": "listing-review-doctor"})
	}
	core.create = func(w http.ResponseWriter, r *http.Request) { writeRun(w, terminalRun("run-1", "success")) }
	result := execRun(t, nil, server, 5*time.Second, false, "--agent", " listing-review-doctor ", "--text", "hello")
	if result.err != nil {
		t.Fatalf("err = %v", result.err)
	}
	requests := core.snapshot()
	if len(requests) != 2 || requests[1].Body["agent_id"] != testAgentID {
		t.Fatalf("requests = %#v", requests)
	}
}

func TestRunNormalizesResolvedUUID(t *testing.T) {
	fastPolling(t)
	core, server := newFakeCore(t)
	core.agent = func(w http.ResponseWriter, r *http.Request) {
		writeRun(w, map[string]any{"id": strings.ToUpper(testAgentID), "slug": "listing-review-doctor"})
	}
	core.create = func(w http.ResponseWriter, r *http.Request) { writeRun(w, terminalRun("run-1", "success")) }
	result := execRun(t, nil, server, 5*time.Second, false, "--agent", "listing-review-doctor", "--text", "hello")
	if result.err != nil {
		t.Fatalf("err = %v", result.err)
	}
	requests := core.snapshot()
	if len(requests) != 2 || requests[1].Body["agent_id"] != testAgentID {
		t.Fatalf("requests = %#v", requests)
	}
}

func TestRunUsesUUIDWithoutLookup(t *testing.T) {
	fastPolling(t)
	core, server := newFakeCore(t)
	upper := strings.ToUpper(testAgentID)
	core.create = func(w http.ResponseWriter, r *http.Request) { writeRun(w, terminalRun("run-1", "success")) }
	result := execRun(t, nil, server, 5*time.Second, false, "--agent", upper, "--text", "hello")
	if result.err != nil {
		t.Fatalf("err = %v", result.err)
	}
	requests := core.snapshot()
	if len(requests) != 1 || requests[0].Body["agent_id"] != testAgentID {
		t.Fatalf("requests = %#v", requests)
	}
}

func TestRunSlugLookupFailures(t *testing.T) {
	fastPolling(t)
	cases := []struct {
		name  string
		agent func(w http.ResponseWriter, r *http.Request)
		want  string
	}{
		{name: "not found", agent: func(w http.ResponseWriter, r *http.Request) {
			writeCoreError(w, http.StatusNotFound, "NOT_FOUND", "agent not found")
		}, want: `agent "private-one" not found among public or unlisted Agents; private Agents must be called by UUID`},
		{name: "server error", agent: func(w http.ResponseWriter, r *http.Request) {
			writeCoreError(w, http.StatusInternalServerError, "INTERNAL", "boom")
		}, want: "INTERNAL"},
		{name: "empty id", agent: func(w http.ResponseWriter, r *http.Request) {
			writeRun(w, map[string]any{"id": "", "slug": "private-one"})
		}, want: `agent "private-one" lookup returned no valid id`},
		{name: "invalid id", agent: func(w http.ResponseWriter, r *http.Request) {
			writeRun(w, map[string]any{"id": "not-a-uuid", "slug": "private-one"})
		}, want: `agent "private-one" lookup returned no valid id`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			core, server := newFakeCore(t)
			core.agent = tc.agent
			result := execRun(t, nil, server, 5*time.Second, false, "--agent", "private-one", "--text", "hello")
			if result.err == nil || !strings.Contains(result.err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", result.err, tc.want)
			}
			if got := core.count(http.MethodPost, "/api/v1/run"); got != 0 {
				t.Fatalf("creates = %d", got)
			}
		})
	}
}
