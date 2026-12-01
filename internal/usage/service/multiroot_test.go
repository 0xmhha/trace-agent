package service_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/0xmhha/trace-agent/internal/usage"
	"github.com/0xmhha/trace-agent/internal/usage/db"
	"github.com/0xmhha/trace-agent/internal/usage/insight"
	"github.com/0xmhha/trace-agent/internal/usage/provider"
	"github.com/0xmhha/trace-agent/internal/usage/service"
)

func TestMultiClientDefaultAndCustomRootsEndToEnd(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	claudeRoot := filepath.Join(tmp, "claude-projects")
	agyRoot := filepath.Join(tmp, "antigravity-brain")
	codexRoot := filepath.Join(tmp, "codex-sessions")
	customRoot := filepath.Join(tmp, "custom-debug-dir")

	// 1. Seed Claude Code session (1 delivered tool call + 1 unanswered/pending tool call).
	claudeDir := filepath.Join(claudeRoot, "-Users-dev-app")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	claudeSession := `{"type":"user","sessionId":"claude-sess-1","timestamp":"2026-04-15T10:00:00Z","cwd":"/Users/dev/app","message":{"role":"user","content":"Check git status and run tests"}}
{"type":"assistant","sessionId":"claude-sess-1","timestamp":"2026-04-15T10:00:02Z","message":{"id":"msg_1","role":"assistant","model":"claude-sonnet-4-6","usage":{"input_tokens":120,"output_tokens":40},"content":[{"type":"tool_use","id":"toolu_ok","name":"Bash","input":{"command":"git status","description":"Check git status"}}]}}
{"type":"user","sessionId":"claude-sess-1","timestamp":"2026-04-15T10:00:04Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_ok","content":"On branch main"}]}}
{"type":"assistant","sessionId":"claude-sess-1","timestamp":"2026-04-15T10:00:06Z","message":{"id":"msg_2","role":"assistant","model":"claude-sonnet-4-6","usage":{"input_tokens":150,"output_tokens":50},"content":[{"type":"tool_use","id":"toolu_hung","name":"Bash","input":{"command":"go test ./...","description":"Run unit tests"}}]}}
`
	if err := os.WriteFile(filepath.Join(claudeDir, "claude-sess-1.jsonl"), []byte(claudeSession), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Seed Antigravity CLI session (1 delivered run_command + 1 error run_command).
	agyLogsDir := filepath.Join(agyRoot, "conv-agy-1", ".system_generated", "logs")
	if err := os.MkdirAll(agyLogsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	agyTranscript := `{"step_index":1,"type":"USER_INPUT","status":"DONE","timestamp":"2026-04-15T11:00:00Z","user_input":{"items":[{"text":"Build frontend"}],"workspace_uris":["file:///Users/dev/app"]}}
{"step_index":2,"type":"PLANNER_RESPONSE","status":"DONE","timestamp":"2026-04-15T11:00:02Z","metadata":{"created_at":"2026-04-15T11:00:01Z","completed_at":"2026-04-15T11:00:02Z","source":"MODEL","generator_model":"gemini-2.5-pro","token_usage":{"input_tokens":300,"output_tokens":80}},"planner_response":{"thinking":"Let us build.","response":"Running build.","tool_calls":[{"name":"run_command","arguments":"{\"CommandLine\":\"npm run build\",\"toolSummary\":\"Frontend build\"}"},{"name":"run_command","arguments":"{\"CommandLine\":\"npm run lint\",\"toolSummary\":\"Run linter\"}"}]}}
{"step_index":3,"type":"GENERIC","status":"DONE","timestamp":"2026-04-15T11:00:05Z","generic":{"output":"Command exited with code 0.\nBuild complete"}}
{"step_index":4,"type":"GENERIC","status":"ERROR","timestamp":"2026-04-15T11:00:07Z","generic":{"error":"Command exited with code 1: lint error"}}
`
	if err := os.WriteFile(filepath.Join(agyLogsDir, "transcript_full.jsonl"), []byte(agyTranscript), 0o644); err != nil {
		t.Fatal(err)
	}

	// 3. Seed Codex CLI session (unwraps /bin/zsh -lc command).
	codexDayDir := filepath.Join(codexRoot, "2026", "04", "15")
	if err := os.MkdirAll(codexDayDir, 0o755); err != nil {
		t.Fatal(err)
	}
	codexRollout := `{"timestamp":"2026-04-15T12:00:00Z","type":"session_meta","payload":{"id":"codex-sess-1","cwd":"/Users/dev/app","cli_version":"0.20.0"}}
{"timestamp":"2026-04-15T12:00:01Z","type":"turn_context","payload":{"cwd":"/Users/dev/app","model":"gpt-5-codex"}}
{"timestamp":"2026-04-15T12:00:02Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"List files"}]}}
{"timestamp":"2026-04-15T12:00:03Z","type":"response_item","payload":{"type":"function_call","call_id":"call_cx_1","name":"exec_command","arguments":"{\"cmd\":\"/bin/zsh -lc 'rg --files internal'\"}"}}
{"timestamp":"2026-04-15T12:00:04Z","type":"response_item","payload":{"type":"function_call_output","call_id":"call_cx_1","output":"Exit code: 0\nOutput:\ninternal/usage/api.go"}}
{"timestamp":"2026-04-15T12:00:05Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":200,"cached_input_tokens":50,"output_tokens":30}}}}
`
	if err := os.WriteFile(filepath.Join(codexDayDir, "rollout-2026-04-15-codex-sess-1.jsonl"), []byte(codexRollout), 0o644); err != nil {
		t.Fatal(err)
	}

	// 4. Seed a Custom Folder containing a Codex rollout (auto-detected via ClientAuto).
	if err := os.MkdirAll(customRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	customRollout := `{"timestamp":"2026-04-15T13:00:00Z","type":"session_meta","payload":{"id":"custom-sess-99","cwd":"/Users/dev/custom","cli_version":"0.20.0"}}
{"timestamp":"2026-04-15T13:00:01Z","type":"turn_context","payload":{"cwd":"/Users/dev/custom","model":"gpt-5-codex"}}
{"timestamp":"2026-04-15T13:00:02Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Debug custom folder"}]}}
{"timestamp":"2026-04-15T13:00:03Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":100,"output_tokens":25}}}}
`
	if err := os.WriteFile(filepath.Join(customRoot, "debug-trace.jsonl"), []byte(customRollout), 0o644); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 4, 16, 0, 0, 0, 0, time.UTC)
	store, err := db.Open(ctx, filepath.Join(tmp, "usage.sqlite"), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	svc, err := service.New(service.Config{
		Roots: []usage.SourceRoot{
			{ID: usage.DefaultRootID(usage.ClientClaude), Client: usage.ClientClaude, Kind: usage.RootDefault, Path: claudeRoot, Label: "~/.claude/projects", Enabled: true},
			{ID: usage.DefaultRootID(usage.ClientAntigravity), Client: usage.ClientAntigravity, Kind: usage.RootDefault, Path: agyRoot, Label: "~/.gemini/antigravity-cli/brain", Enabled: true},
			{ID: usage.DefaultRootID(usage.ClientCodex), Client: usage.ClientCodex, Kind: usage.RootDefault, Path: codexRoot, Label: "~/.codex/sessions", Enabled: true},
		},
		RootLabel: "~/.claude/projects",
		Store:     store,
		Scan:      provider.Scan,
		Timeline:  provider.Timeline,
		Evaluate:  insight.Evaluate,
		Now:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SetConsent(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := svc.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}

	// Verify Overview across all 3 default clients.
	qJSON := `{"range":{"from":"2026-04-10T00:00:00Z","until":"2026-04-16T00:00:00Z"}}`
	rawOv, err := svc.Handle(ctx, usage.MethodOverview, json.RawMessage(qJSON))
	if err != nil {
		t.Fatal(err)
	}
	var ov usage.Overview
	if err := json.Unmarshal(rawOv, &ov); err != nil {
		t.Fatal(err)
	}
	if ov.Sessions != 3 {
		t.Fatalf("Overview.Sessions = %d, want 3", ov.Sessions)
	}
	if ov.ToolPending != 1 {
		t.Fatalf("Overview.ToolPending = %d, want 1 (claude toolu_hung)", ov.ToolPending)
	}
	if ov.ToolErrors != 1 {
		t.Fatalf("Overview.ToolErrors = %d, want 1 (antigravity lint error)", ov.ToolErrors)
	}
	if len(ov.Clients) != 3 {
		t.Fatalf("Overview.Clients len = %d, want 3: %+v", len(ov.Clients), ov.Clients)
	}

	// Verify filtering Overview by ClientAntigravity.
	rawAgyOv, err := svc.Handle(ctx, usage.MethodOverview, json.RawMessage(`{"range":{"from":"2026-04-10T00:00:00Z","until":"2026-04-16T00:00:00Z"},"client":"antigravity"}`))
	if err != nil {
		t.Fatal(err)
	}
	var agyOv usage.Overview
	if err := json.Unmarshal(rawAgyOv, &agyOv); err != nil {
		t.Fatal(err)
	}
	if agyOv.Sessions != 1 || agyOv.ToolCalls != 2 || agyOv.ToolErrors != 1 {
		t.Fatalf("Antigravity Overview = %+v, want 1 session, 2 tool calls, 1 error", agyOv)
	}

	// Verify Timeline delivery state enrichment for Claude (delivered + pending) and Codex (unwrapped command).
	rawClaudeTL, err := svc.Handle(ctx, usage.MethodTimeline, json.RawMessage(`{"sessionId":"claude-sess-1"}`))
	if err != nil {
		t.Fatal(err)
	}
	var claudeTL usage.TimelinePage
	if err := json.Unmarshal(rawClaudeTL, &claudeTL); err != nil {
		t.Fatal(err)
	}
	deliveries := map[string]usage.DeliveryState{}
	for _, item := range claudeTL.Items {
		if item.Kind == usage.ItemToolCall && item.Tool != nil {
			deliveries[item.Tool.UseID] = item.Tool.Delivery
		}
	}
	if deliveries["toolu_ok"] != usage.DeliveryDelivered || deliveries["toolu_hung"] != usage.DeliveryPending {
		t.Fatalf("Claude timeline deliveries = %+v, want toolu_ok=delivered, toolu_hung=pending", deliveries)
	}

	rawCodexTL, err := svc.Handle(ctx, usage.MethodTimeline, json.RawMessage(`{"sessionId":"codex-sess-1"}`))
	if err != nil {
		t.Fatal(err)
	}
	var codexTL usage.TimelinePage
	if err := json.Unmarshal(rawCodexTL, &codexTL); err != nil {
		t.Fatal(err)
	}
	var unwrappedCmd string
	for _, item := range codexTL.Items {
		if item.Kind == usage.ItemToolCall && item.Tool != nil {
			unwrappedCmd = item.Tool.Command
		}
	}
	if unwrappedCmd != "rg --files internal" {
		t.Fatalf("Codex unwrapped command = %q, want %q", unwrappedCmd, "rg --files internal")
	}

	// Add Custom Root with ClientAuto and scan.
	st, err := svc.AddCustomRoot(ctx, customRoot, "~/custom-debug-dir", usage.ClientAuto)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Roots) != 4 {
		t.Fatalf("Status.Roots after AddCustomRoot = %d, want 4", len(st.Roots))
	}
	customID := st.Roots[3].ID
	if err := svc.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}

	rawOv4, err := svc.Handle(ctx, usage.MethodOverview, json.RawMessage(qJSON))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawOv4, &ov); err != nil {
		t.Fatal(err)
	}
	if ov.Sessions != 4 {
		t.Fatalf("Overview.Sessions after custom root scan = %d, want 4", ov.Sessions)
	}

	// Disable custom root via MethodSetRootEnabled -> session purged from aggregates!
	disablePayload, _ := json.Marshal(map[string]any{"rootId": customID, "enabled": false})
	if _, err := svc.Handle(ctx, usage.MethodSetRootEnabled, disablePayload); err != nil {
		t.Fatal(err)
	}
	rawOv3, err := svc.Handle(ctx, usage.MethodOverview, json.RawMessage(qJSON))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawOv3, &ov); err != nil {
		t.Fatal(err)
	}
	if ov.Sessions != 3 {
		t.Fatalf("Overview.Sessions after disabling custom root = %d, want 3", ov.Sessions)
	}

	// Remove custom root via MethodRemoveRoot -> back to 3 roots.
	removePayload, _ := json.Marshal(map[string]any{"rootId": customID})
	rawStAfterRemove, err := svc.Handle(ctx, usage.MethodRemoveRoot, removePayload)
	if err != nil {
		t.Fatal(err)
	}
	var stAfter usage.Status
	if err := json.Unmarshal(rawStAfterRemove, &stAfter); err != nil {
		t.Fatal(err)
	}
	if len(stAfter.Roots) != 3 {
		t.Fatalf("Status.Roots after removeCustomRoot = %d, want 3", len(stAfter.Roots))
	}
}
