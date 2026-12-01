package provider_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/0xmhha/trace-agent/internal/usage"
	"github.com/0xmhha/trace-agent/internal/usage/provider"
)

const sampleAntigravityTranscript = `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-01T06:00:00Z","cwd":"/work/agy-app","content":"<USER_REQUEST>\n<task>\nDebug failing tests and inspect git status\n</task>\n</USER_REQUEST>"}
{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-01T06:00:02Z","model":"gemini-4-carbon-medium","input_tokens":1200,"cache_read_tokens":4000,"output_tokens":180,"thinking_tokens":90,"thinking":"Checking git and tests","tool_calls":[{"name":"run_command","args":{"CommandLine":"cd /work/agy-app && git status","toolSummary":"Check git status"}},{"name":"run_command","args":{"CommandLine":"go test ./...","toolSummary":"Run unit tests"}},{"name":"invoke_subagent","args":{"TypeName":"research","Role":"Log Researcher","Prompt":"Check logs"}}]}
{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-01T06:00:03Z","content":"Created At: 2026-12-01T15:00:02+09:00\nCompleted At: 2026-12-01T15:00:03+09:00\nCommand exited with code 0.\n\nOn branch main"}
{"step_index":3,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-01T06:00:06Z","content":"Created At: 2026-12-01T15:00:03+09:00\nCompleted At: 2026-12-01T15:00:06+09:00\nCommand exited with code 1.\n\nFAIL\texample/pkg","truncated_fields":["content"]}
{"step_index":4,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-01T06:00:08Z","content":"Subagent report ready"}
{"step_index":5,"source":"MODEL","type":"FINAL_RESPONSE","status":"DONE","created_at":"2026-12-01T06:00:10Z","model":"gemini-4-carbon-medium","input_tokens":800,"cache_read_tokens":5200,"output_tokens":220,"content":"Found failing test in example/pkg."}
`

const sampleCodexRollout = `{"timestamp":"2026-12-01T07:00:00Z","type":"session_meta","payload":{"id":"cx-sess-01","cwd":"/work/codex-repo","cli_version":"0.169.1","git":{"branch":"feat/refactor"}}}
{"timestamp":"2026-12-01T07:00:01Z","type":"turn_context","payload":{"turn_id":"turn-1","model":"gpt-5.2","cwd":"/work/codex-repo"}}
{"timestamp":"2026-12-01T07:00:01Z","type":"response_item","payload":{"type":"message","id":"msg-u1","role":"user","content":[{"type":"input_text","text":"<environment_context>\ncwd: /work/codex-repo\n</environment_context>"}]}}
{"timestamp":"2026-12-01T07:00:02Z","type":"response_item","payload":{"type":"message","id":"msg-u2","role":"user","content":[{"type":"input_text","text":"Check why cargo build fails in workspace"}]}}
{"timestamp":"2026-12-01T07:00:03Z","type":"response_item","payload":{"type":"reasoning","id":"rsn-1"}}
{"timestamp":"2026-12-01T07:00:04Z","type":"response_item","payload":{"type":"function_call","id":"fc-1","call_id":"call-cmd-1","name":"exec_command","arguments":"{\"cmd\":\"/bin/zsh -lc 'cd /work/codex-repo && cargo check'\"}"}}
{"timestamp":"2026-12-01T07:00:06Z","type":"response_item","payload":{"type":"function_call_output","call_id":"call-cmd-1","output":"Wall time: 1.45 seconds\nProcess exited with code 101\nOutput:\nerror[E0425]: cannot find value"}}
{"timestamp":"2026-12-01T07:00:07Z","type":"response_item","payload":{"type":"function_call","id":"fc-2","call_id":"call-mcp-1","name":"mcp__docs__lookup","arguments":"{\"query\":\"E0425\"}"}}
{"timestamp":"2026-12-01T07:00:08Z","type":"response_item","payload":{"type":"function_call_output","call_id":"call-mcp-1","output":"{\"found\":true}"}}
{"timestamp":"2026-12-01T07:00:09Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":2500,"cached_input_tokens":1500,"output_tokens":340,"reasoning_output_tokens":120}}}}
{"timestamp":"2026-12-01T07:00:10Z","type":"response_item","payload":{"type":"message","id":"msg-a1","role":"assistant","content":[{"type":"output_text","text":"Fixed missing identifier."}]}}
{"timestamp":"2026-12-01T07:00:11Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"turn-1"}}
`

func TestDetectClient(t *testing.T) {
	cases := []struct {
		name string
		line string
		want usage.AgentClient
	}{
		{"antigravity", `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","created_at":"2026-12-01T00:00:00Z"}`, usage.ClientAntigravity},
		{"codex", `{"timestamp":"2026-12-01T00:00:00Z","type":"session_meta","payload":{"id":"x"}}`, usage.ClientCodex},
		{"codex-wrapped", `{"stream":"r","seq":1,"record":{"type":"response_item","payload":{}}}`, usage.ClientCodex},
		{"claude", `{"type":"assistant","sessionId":"s1","message":{"id":"m1"}}`, usage.ClientClaude},
	}
	for _, tc := range cases {
		if got := provider.DetectClient([]byte(tc.line)); got != tc.want {
			t.Errorf("%s: DetectClient = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestAntigravityScanAndTimeline(t *testing.T) {
	batch, err := provider.Scan(strings.NewReader(sampleAntigravityTranscript), usage.ScanInput{
		Client:    usage.ClientAuto,
		RootID:    "default:antigravity",
		SessionID: "conv-agy-1",
	})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if batch.Session.Client != usage.ClientAntigravity || batch.Session.SessionID != "conv-agy-1" {
		t.Fatalf("Session = %+v", batch.Session)
	}
	if batch.Session.Title != "Debug failing tests and inspect git status" {
		t.Errorf("Title = %q", batch.Session.Title)
	}
	if len(batch.Prompts) != 1 || len(batch.ModelCalls) != 2 || len(batch.ToolCalls) != 3 || len(batch.ToolResults) != 3 {
		t.Fatalf("counts prompts=%d models=%d calls=%d results=%d",
			len(batch.Prompts), len(batch.ModelCalls), len(batch.ToolCalls), len(batch.ToolResults))
	}
	// Verify shell target program extraction ("cd /work && git status" -> "git", "go test ./..." -> "go").
	if batch.ToolCalls[0].Target != "git" || batch.ToolCalls[1].Target != "go" {
		t.Errorf("targets = %q, %q; want git, go", batch.ToolCalls[0].Target, batch.ToolCalls[1].Target)
	}
	if batch.ToolCalls[2].Category != usage.ToolAgent || batch.ToolCalls[2].SubagentType != "research" {
		t.Errorf("subagent call = %+v", batch.ToolCalls[2])
	}
	// Verify call <-> result key pairing and error/duration parsing!
	if batch.ToolCalls[1].Key != batch.ToolResults[1].Key || !batch.ToolResults[1].IsError || batch.ToolResults[1].DurationMs != 3000 {
		t.Errorf("second call/result = %+v / %+v", batch.ToolCalls[1], batch.ToolResults[1])
	}

	// Verify Timeline paging invariance (limit=1 vs limit=50).
	full, err := provider.Timeline(strings.NewReader(sampleAntigravityTranscript), usage.TimelineRequest{
		Client:    usage.ClientAuto,
		SessionID: "conv-agy-1",
		Limit:     50,
	})
	if err != nil {
		t.Fatalf("Timeline full: %v", err)
	}
	var paged []usage.TimelineItem
	cursor := ""
	for range 30 {
		p, err := provider.Timeline(strings.NewReader(sampleAntigravityTranscript), usage.TimelineRequest{
			Client:    usage.ClientAntigravity,
			SessionID: "conv-agy-1",
			Cursor:    cursor,
			Limit:     1,
		})
		if err != nil {
			t.Fatalf("Timeline paged: %v", err)
		}
		paged = append(paged, p.Items...)
		if p.NextCursor == "" {
			break
		}
		cursor = p.NextCursor
	}
	if !reflect.DeepEqual(paged, full.Items) {
		t.Fatalf("paged timeline != full timeline:\npaged=%+v\nfull=%+v", paged, full.Items)
	}
}

func TestCodexScanAndTimeline(t *testing.T) {
	batch, err := provider.Scan(strings.NewReader(sampleCodexRollout), usage.ScanInput{
		Client: usage.ClientAuto,
		RootID: "default:codex",
	})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if batch.Session.Client != usage.ClientCodex || batch.Session.SessionID != "cx-sess-01" {
		t.Fatalf("Session = %+v", batch.Session)
	}
	if batch.Session.ProjectPath != "/work/codex-repo" || batch.Session.GitBranch != "feat/refactor" {
		t.Errorf("Session meta = %+v", batch.Session)
	}
	// Environment context block is skipped; human prompt is counted once.
	if len(batch.Prompts) != 1 || batch.Session.Title != "Check why cargo build fails in workspace" {
		t.Errorf("Prompts = %+v, Title = %q", batch.Prompts, batch.Session.Title)
	}
	if len(batch.ToolCalls) != 2 || len(batch.ToolResults) != 2 {
		t.Fatalf("ToolCalls=%d ToolResults=%d", len(batch.ToolCalls), len(batch.ToolResults))
	}
	// "/bin/zsh -lc 'cd /work/codex-repo && cargo check'" unwraps zsh -lc and skips cd -> "cargo"!
	if batch.ToolCalls[0].Target != "cargo" {
		t.Errorf("codex unwrapped shell target = %q, want cargo", batch.ToolCalls[0].Target)
	}
	if !batch.ToolResults[0].IsError || batch.ToolResults[0].DurationMs != 1450 {
		t.Errorf("codex result 0 = %+v, want IsError=true DurationMs=1450", batch.ToolResults[0])
	}
	if batch.ToolCalls[1].Category != usage.ToolMCP || batch.ToolCalls[1].MCPServer != "docs" {
		t.Errorf("codex mcp call = %+v", batch.ToolCalls[1])
	}

	full, err := provider.Timeline(bytes.NewReader([]byte(sampleCodexRollout)), usage.TimelineRequest{
		Client:    usage.ClientCodex,
		SessionID: "cx-sess-01",
		Limit:     50,
	})
	if err != nil {
		t.Fatalf("Timeline: %v", err)
	}
	if len(full.Items) == 0 {
		t.Fatal("expected timeline items")
	}
	var paged []usage.TimelineItem
	cursor := ""
	for range 30 {
		p, err := provider.Timeline(bytes.NewReader([]byte(sampleCodexRollout)), usage.TimelineRequest{
			Client:    usage.ClientCodex,
			SessionID: "cx-sess-01",
			Cursor:    cursor,
			Limit:     2,
		})
		if err != nil {
			t.Fatalf("Timeline paged: %v", err)
		}
		paged = append(paged, p.Items...)
		if p.NextCursor == "" {
			break
		}
		cursor = p.NextCursor
	}
	if !reflect.DeepEqual(paged, full.Items) {
		t.Fatalf("codex paged != full")
	}
}

func TestDiscoverMultiClientAndCustomAuto(t *testing.T) {
	dir := t.TempDir()
	// 1. Antigravity conversation folder with both transcript_full.jsonl and transcript.jsonl
	agyLogs := filepath.Join(dir, "conv-001", ".system_generated", "logs")
	if err := os.MkdirAll(agyLogs, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agyLogs, "transcript.jsonl"), []byte(sampleAntigravityTranscript), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agyLogs, "transcript_full.jsonl"), []byte(sampleAntigravityTranscript), 0o600); err != nil {
		t.Fatal(err)
	}
	// 2. Codex nested rollout
	cxDir := filepath.Join(dir, "2026", "12", "01")
	if err := os.MkdirAll(cxDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cxDir, "rollout-01.jsonl"), []byte(sampleCodexRollout), 0o600); err != nil {
		t.Fatal(err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()

	cands, err := provider.Discover(context.Background(), root, usage.SourceRoot{
		ID:     "custom:test",
		Client: usage.ClientAuto,
		Kind:   usage.RootCustom,
		Path:   dir,
	}, "default:claude", nil)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	// Expect exactly 2 files (transcript_full.jsonl preferred over transcript.jsonl + rollout-01.jsonl).
	if len(cands) != 2 {
		t.Fatalf("got %d candidates (%+v), want 2", len(cands), cands)
	}
}
