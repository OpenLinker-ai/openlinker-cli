//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

type caseResult struct {
	Name       string   `json:"name"`
	Args       []string `json:"args"`
	ExitCode   int      `json:"exit_code"`
	RunID      string   `json:"run_id,omitempty"`
	Status     string   `json:"status,omitempty"`
	Replayed   bool     `json:"replayed,omitempty"`
	Context    string   `json:"protocol_context_id,omitempty"`
	StderrTail string   `json:"stderr_tail,omitempty"`
	DurationMS int64    `json:"duration_ms"`
	Passed     bool     `json:"passed"`
	Note       string   `json:"note,omitempty"`
}

type report struct {
	API        string       `json:"api"`
	StartedAt  string       `json:"started_at"`
	FinishedAt string       `json:"finished_at"`
	GitCommit  string       `json:"git_commit"`
	Cases      []caseResult `json:"cases"`
}

var (
	reportMu sync.Mutex
	results  report
)

type invocation struct {
	exitCode int
	stdout   []byte
	stderr   string
	duration time.Duration
}

type runOutput struct {
	RunID      string `json:"run_id"`
	AgentID    string `json:"agent_id"`
	Status     string `json:"status"`
	Replayed   bool   `json:"replayed"`
	A2AContext *struct {
		ProtocolContextID string `json:"protocol_context_id"`
	} `json:"a2a_context"`
}

var conversationLine = regexp.MustCompile(`conversation: (\S+) \(pass --conversation-id`)

func TestMain(m *testing.M) {
	code := m.Run()
	if path := strings.TrimSpace(os.Getenv("OPENLINKER_E2E_RESULT")); path != "" {
		results.FinishedAt = time.Now().UTC().Format(time.RFC3339)
		raw, err := json.MarshalIndent(results, "", "  ")
		if err == nil {
			err = os.WriteFile(path, append(raw, '\n'), 0o600)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "write e2e result: %v\n", err)
			code = 1
		}
	}
	os.Exit(code)
}

func requireEnv(t *testing.T, key string) string {
	t.Helper()
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		t.Skipf("%s is not set", key)
	}
	return value
}

func buildBinary(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "openlinker")
	build := exec.Command("go", "build", "-o", binary, "./cmd/openlinker")
	build.Dir = root
	build.Env = append(os.Environ(), "GOWORK=off")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, output)
	}
	commit, _ := exec.Command("git", "-C", root, "rev-parse", "HEAD").Output()
	reportMu.Lock()
	results.GitCommit = strings.TrimSpace(string(commit))
	reportMu.Unlock()
	return binary
}

func invoke(t *testing.T, binary, api string, args ...string) invocation {
	t.Helper()
	full := append([]string{"--api", api}, args...)
	command := exec.Command(binary, full...)
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	command.Stdout = stdout
	command.Stderr = stderr
	command.Env = os.Environ()
	started := time.Now()
	err := command.Run()
	result := invocation{stdout: stdout.Bytes(), stderr: stderr.String(), duration: time.Since(started)}
	if exitErr, ok := err.(*exec.ExitError); ok {
		result.exitCode = exitErr.ExitCode()
	} else if err != nil {
		t.Fatalf("start %v: %v", args, err)
	}
	return result
}

func decodeRun(t *testing.T, raw []byte) runOutput {
	t.Helper()
	var out runOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("stdout is not run JSON: %v\n%s", err, raw)
	}
	return out
}

func record(name string, args []string, inv invocation, out runOutput, passed bool, note string) {
	tail := inv.stderr
	if len(tail) > 400 {
		tail = tail[len(tail)-400:]
	}
	entry := caseResult{Name: name, Args: args, ExitCode: inv.exitCode, RunID: out.RunID, Status: out.Status, Replayed: out.Replayed, StderrTail: strings.TrimSpace(tail), DurationMS: inv.duration.Milliseconds(), Passed: passed, Note: note}
	if out.A2AContext != nil {
		entry.Context = out.A2AContext.ProtocolContextID
	}
	reportMu.Lock()
	results.Cases = append(results.Cases, entry)
	reportMu.Unlock()
}

func TestRunAgainstCore(t *testing.T) {
	api := requireEnv(t, "OPENLINKER_E2E_API")
	if strings.TrimSpace(os.Getenv("OPENLINKER_USER_TOKEN")) == "" && strings.TrimSpace(os.Getenv("OPENLINKER_CONFIG_DIR")) == "" {
		t.Skip("set OPENLINKER_USER_TOKEN or OPENLINKER_CONFIG_DIR with a saved login")
	}
	demoAgent := requireEnv(t, "OPENLINKER_E2E_DEMO_AGENT")
	demoSlug := requireEnv(t, "OPENLINKER_E2E_DEMO_SLUG")
	nodeAgent := requireEnv(t, "OPENLINKER_E2E_NODE_AGENT")
	demoInput := envOr("OPENLINKER_E2E_DEMO_INPUT", "hello from the CLI e2e")
	nodeInput := envOr("OPENLINKER_E2E_NODE_INPUT", "Reply with one short sentence.")
	nodeFollowUp := envOr("OPENLINKER_E2E_NODE_FOLLOWUP", "Repeat your previous answer in fewer words.")
	results.API = api
	results.StartedAt = time.Now().UTC().Format(time.RFC3339)
	binary := buildBinary(t)

	t.Run("demo sync waits for success", func(t *testing.T) {
		args := []string{"--timeout", "120s", "run", "--agent", demoAgent, "--input", demoInput}
		inv := invoke(t, binary, api, args...)
		out := decodeRun(t, inv.stdout)
		passed := inv.exitCode == 0 && out.Status == "success"
		record(t.Name(), args, inv, out, passed, "")
		if !passed {
			t.Fatalf("exit=%d status=%s stderr=%s", inv.exitCode, out.Status, inv.stderr)
		}
	})

	t.Run("slug resolves to the agent", func(t *testing.T) {
		args := []string{"--timeout", "120s", "run", "--agent", demoSlug, "--input", demoInput}
		inv := invoke(t, binary, api, args...)
		out := decodeRun(t, inv.stdout)
		passed := inv.exitCode == 0 && out.Status == "success" && strings.EqualFold(out.AgentID, demoAgent)
		record(t.Name(), args, inv, out, passed, "agent_id "+out.AgentID)
		if !passed {
			t.Fatalf("exit=%d status=%s agent_id=%s stderr=%s", inv.exitCode, out.Status, out.AgentID, inv.stderr)
		}
	})

	t.Run("uppercase UUID is accepted", func(t *testing.T) {
		args := []string{"--timeout", "120s", "run", "--agent", strings.ToUpper(demoAgent), "--input", demoInput}
		inv := invoke(t, binary, api, args...)
		out := decodeRun(t, inv.stdout)
		passed := inv.exitCode == 0 && out.Status == "success" && strings.EqualFold(out.AgentID, demoAgent)
		record(t.Name(), args, inv, out, passed, "agent_id "+out.AgentID)
		if !passed {
			t.Fatalf("exit=%d status=%s agent_id=%s stderr=%s", inv.exitCode, out.Status, out.AgentID, inv.stderr)
		}
	})

	t.Run("idempotent retry replays", func(t *testing.T) {
		key := fmt.Sprintf("cli-e2e-%d", time.Now().UnixNano())
		args := []string{"--timeout", "120s", "run", "--agent", demoAgent, "--input", demoInput, "--idempotency-key", key}
		first := invoke(t, binary, api, args...)
		firstOut := decodeRun(t, first.stdout)
		second := invoke(t, binary, api, args...)
		secondOut := decodeRun(t, second.stdout)
		passed := first.exitCode == 0 && second.exitCode == 0 && secondOut.Replayed && secondOut.RunID == firstOut.RunID && secondOut.Status == "success"
		record(t.Name(), args, second, secondOut, passed, "first run_id "+firstOut.RunID)
		if !passed {
			t.Fatalf("first=%+v second=%+v stderr=%s", firstOut, secondOut, second.stderr)
		}
	})

	var conversation string
	t.Run("native isolation agent runs without context flags", func(t *testing.T) {
		args := []string{"--timeout", "300s", "run", "--agent", nodeAgent, "--input", nodeInput}
		inv := invoke(t, binary, api, args...)
		out := decodeRun(t, inv.stdout)
		match := conversationLine.FindStringSubmatch(inv.stderr)
		if match != nil {
			conversation = match[1]
		}
		passed := inv.exitCode == 0 && out.Status == "success" && conversation != "" && out.A2AContext != nil && out.A2AContext.ProtocolContextID == conversation
		record(t.Name(), args, inv, out, passed, "")
		if !passed {
			t.Fatalf("exit=%d status=%s conversation=%q stderr=%s", inv.exitCode, out.Status, conversation, inv.stderr)
		}
	})

	t.Run("conversation continues", func(t *testing.T) {
		if conversation == "" {
			t.Skip("no conversation from the previous case")
		}
		args := []string{"--timeout", "300s", "run", "--agent", nodeAgent, "--conversation-id", conversation, "--input", nodeFollowUp}
		inv := invoke(t, binary, api, args...)
		out := decodeRun(t, inv.stdout)
		passed := inv.exitCode == 0 && out.Status == "success" && out.A2AContext != nil && out.A2AContext.ProtocolContextID == conversation && !strings.Contains(inv.stderr, "conversation:")
		record(t.Name(), args, inv, out, passed, "")
		if !passed {
			t.Fatalf("exit=%d status=%s stderr=%s", inv.exitCode, out.Status, inv.stderr)
		}
	})

	t.Run("timeout leaves the run going", func(t *testing.T) {
		args := []string{"--timeout", "2s", "run", "--agent", nodeAgent, "--input", nodeInput}
		inv := invoke(t, binary, api, args...)
		out := decodeRun(t, inv.stdout)
		stopped := inv.exitCode == 1 && out.RunID != "" && strings.Contains(inv.stderr, "is still") && strings.Contains(inv.stderr, "openlinker runs get --id "+out.RunID)
		if !stopped {
			record(t.Name(), args, inv, out, false, "")
			t.Fatalf("exit=%d out=%+v stderr=%s", inv.exitCode, out, inv.stderr)
		}
		final := out
		deadline := time.Now().Add(5 * time.Minute)
		for time.Now().Before(deadline) {
			time.Sleep(3 * time.Second)
			get := invoke(t, binary, api, "runs", "get", "--id", out.RunID)
			if get.exitCode != 0 {
				continue
			}
			final = decodeRun(t, get.stdout)
			if final.Status != "running" && final.Status != "" {
				break
			}
		}
		passed := final.Status == "success"
		record(t.Name(), args, inv, final, passed, "status after the CLI stopped waiting, read with runs get")
		if !passed {
			t.Fatalf("run %s final status %s", out.RunID, final.Status)
		}
	})
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}
