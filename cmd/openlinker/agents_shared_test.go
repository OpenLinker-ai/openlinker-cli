package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/OpenLinker-ai/openlinker-cli/pkg/shared"
)

func TestAgentsSharedCommand(t *testing.T) {
	const grants = `{"items":[
		{"id":"agent-1","slug":"editor","name":"Editor","description":"Review","role":"manager","connection_mode":"runtime","grant_id":"grant-1","grant_version":4294967297,"can_run":false,"connection_status":"missing_feature"},
		{"id":"agent-2","slug":"writer","name":"Writer","description":"","role":"caller","connection_mode":"direct_http","grant_id":"grant-2","grant_version":1,"can_run":true}
	]}`
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"grants", http.StatusOK, grants},
		{"empty", http.StatusOK, `{"items":[]}`},
		{"hidden", http.StatusNotFound, `{"error":{"code":"NOT_FOUND","message":"unavailable"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodGet || r.RequestURI != "/api/v1/collaboration/shared-agents" || r.ContentLength != 0 {
					t.Errorf("unexpected request: %s %s, length %d", r.Method, r.RequestURI, r.ContentLength)
				}
				if r.Header.Get("Authorization") != "Bearer ol_user_shared" || r.Header.Get("X-OpenLinker-SDK") != shared.SDKAgent {
					t.Error("expected CLI user credential and SDK header")
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			var stdout, stderr bytes.Buffer
			code := runCLI([]string{"--api", server.URL + "/api/v1", "agents", "shared"}, nil, &stdout, &stderr,
				testEnv(map[string]string{"OPENLINKER_USER_TOKEN": "ol_user_shared"}))
			if calls.Load() != 1 {
				t.Fatalf("request count = %d, want 1", calls.Load())
			}
			if strings.Contains(stdout.String()+stderr.String(), "ol_user_shared") {
				t.Fatal("command leaked its credential")
			}
			if tc.status != http.StatusOK {
				if code == 0 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "NOT_FOUND") {
					t.Fatalf("hidden list: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
				}
				return
			}
			if code != 0 || stderr.Len() != 0 {
				t.Fatalf("code=%d stderr=%q", code, stderr.String())
			}
			var got, want any
			if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tc.body), &want); err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("JSON = %s, want %s", stdout.String(), tc.body)
			}
		})
	}
}

func TestAgentsSharedDiscoveryAndArguments(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("help, context and invalid commands must stay offline")
	}))
	defer server.Close()
	env := testEnv(map[string]string{"OPENLINKER_API_BASE": server.URL, "OPENLINKER_USER_TOKEN": "ol_user_shared"})
	var stdout, stderr bytes.Buffer
	if runCLI([]string{"context"}, nil, &stdout, &stderr, env) != 0 {
		t.Fatal(stderr.String())
	}
	var info struct {
		Capabilities []string `json:"capabilities"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &info); err != nil || !slices.Contains(info.Capabilities, "agents.shared") {
		t.Fatal("context must advertise agents.shared")
	}
	if runCLI([]string{"--help"}, nil, &stdout, &stderr, env) != 0 || !strings.Contains(stderr.String(), "agents shared") {
		t.Fatal("root help must include agents shared")
	}
	for _, args := range [][]string{{"agents", "shared", "slug"}, {"agents", "shared", "--query", "name"}} {
		stdout.Reset()
		stderr.Reset()
		if runCLI(args, nil, &stdout, &stderr, env) == 0 || stdout.Len() != 0 || stderr.Len() == 0 {
			t.Fatalf("expected invalid command %v to fail with a diagnostic", args)
		}
	}
}
