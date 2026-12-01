package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/0xmhha/trace-agent/internal/usage"
)

type codexAdapter struct{}

func (codexAdapter) Client() usage.AgentClient { return usage.ClientCodex }

type codexEnvelope struct {
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
	// Replay wrapper compatibility: {"stream":"...","seq":1,"record":{...}}
	Stream string         `json:"stream"`
	Seq    *int64         `json:"seq"`
	Record *codexEnvelope `json:"record"`
}

var (
	codexExitCodeRe = regexp.MustCompile(`Process exited with code (-?\d+)`)
	codexWallTimeRe = regexp.MustCompile(`Wall time:\s*([0-9]+(?:\.[0-9]+)?)\s*seconds`)
)

func unwrapCodexEnvelope(data []byte) (env codexEnvelope, ok bool) {
	if json.Unmarshal(data, &env) != nil {
		return codexEnvelope{}, false
	}
	if env.Record != nil && env.Record.Type != "" {
		rec := *env.Record
		if rec.Stream == "" {
			rec.Stream = env.Stream
		}
		return rec, true
	}
	if env.Type == "" {
		return codexEnvelope{}, false
	}
	return env, true
}

func (codexAdapter) Scan(r io.Reader, in usage.ScanInput) (usage.Batch, error) {
	sr := newStreamReader(r, in.Base, usage.MaxLineBytes)
	var (
		batch        usage.Batch
		session      = in.SessionID
		agentID      = in.AgentID
		agentType    string
		cwd          string
		title        string
		cliVersion   string
		gitBranch    string
		currentModel string
		first, last  time.Time
		hashSeed     []byte
	)
	ensureSession := func() string {
		if session == "" {
			session = fallbackSessionID("codex", hashSeed)
		}
		return session
	}

	for in.MaxBytes <= 0 || (sr.off-in.Base) < in.MaxBytes {
		ln, ok, err := sr.nextForScan()
		if err != nil {
			return finalizeCodexBatch(batch, in, sr.off, session, agentID, agentType, cwd, title, cliVersion, gitBranch, first, last, hashSeed), fmt.Errorf("read codex rollout: %w", err)
		}
		if !ok {
			break
		}
		batch.Lines++
		if ln.oversized {
			batch.Skipped++
			continue
		}
		trimmed := bytes.TrimSpace(ln.data)
		if len(trimmed) == 0 {
			continue
		}
		if len(hashSeed) == 0 {
			hashSeed = append([]byte(nil), trimmed...)
		}
		env, valid := unwrapCodexEnvelope(trimmed)
		if !valid {
			batch.Skipped++
			continue
		}
		at := parseTimestamp(env.Timestamp)
		if !at.IsZero() {
			if first.IsZero() || at.Before(first) {
				first = at
			}
			if at.After(last) {
				last = at
			}
		}
		lineKey := "cx-" + strconv.FormatInt(ln.start, 10)

		switch env.Type {
		case "session_meta":
			var meta struct {
				ID             string `json:"id"`
				ParentThreadID string `json:"parent_thread_id"`
				Cwd            string `json:"cwd"`
				CLIVersion     string `json:"cli_version"`
				Git            struct {
					Branch string `json:"branch"`
				} `json:"git"`
				Source struct {
					Subagent struct {
						ThreadSpawn struct {
							ParentThreadID string `json:"parent_thread_id"`
						} `json:"thread_spawn"`
					} `json:"subagent"`
				} `json:"source"`
			}
			if json.Unmarshal(env.Payload, &meta) != nil {
				batch.Skipped++
				continue
			}
			parent := meta.ParentThreadID
			if parent == "" {
				parent = meta.Source.Subagent.ThreadSpawn.ParentThreadID
			}
			if parent != "" && meta.ID != "" {
				session = usage.CutLabel(parent)
				agentID = usage.CutLabel(meta.ID)
				agentType = "codex-subagent"
			} else if meta.ID != "" && in.SessionID == "" {
				session = usage.CutLabel(meta.ID)
			}
			if meta.Cwd != "" {
				cwd = meta.Cwd
			}
			if meta.CLIVersion != "" {
				cliVersion = meta.CLIVersion
			}
			if meta.Git.Branch != "" {
				gitBranch = meta.Git.Branch
			}

		case "turn_context":
			var tc struct {
				Model string `json:"model"`
				Cwd   string `json:"cwd"`
			}
			if json.Unmarshal(env.Payload, &tc) == nil {
				if tc.Model != "" {
					currentModel = usage.CutLabel(tc.Model)
				}
				if tc.Cwd != "" {
					cwd = tc.Cwd
				}
			}

		case "event_msg":
			var ev struct {
				Type    string `json:"type"`
				TurnID  string `json:"turn_id"`
				Message string `json:"message"`
				Info    *struct {
					LastUsage *struct {
						Input     int64 `json:"input_tokens"`
						Cached    int64 `json:"cached_input_tokens"`
						Output    int64 `json:"output_tokens"`
						Reasoning int64 `json:"reasoning_output_tokens"`
					} `json:"last_token_usage"`
				} `json:"info"`
			}
			if json.Unmarshal(env.Payload, &ev) != nil {
				continue
			}
			sid := ensureSession()
			switch ev.Type {
			case "token_count":
				if ev.Info != nil && ev.Info.LastUsage != nil {
					u := ev.Info.LastUsage
					nonCachedInput := max(u.Input-u.Cached, 0)
					if u.Cached == 0 {
						nonCachedInput = max(u.Input, 0)
					}
					batch.ModelCalls = append(batch.ModelCalls, usage.ModelCall{
						Key:       lineKey,
						SessionID: sid,
						AgentID:   agentID,
						At:        at,
						Model:     currentModelOf(currentModel),
						Input:     nonCachedInput,
						CacheRead: max(u.Cached, 0),
						Output:    max(u.Output, 0),
						Thinking:  max(u.Reasoning, 0),
					})
				}
			case "task_complete", "turn_complete":
				if agentID == "" {
					key := lineKey
					if ev.TurnID != "" {
						key = "turn-" + usage.CutLabel(ev.TurnID)
					}
					batch.Turns = append(batch.Turns, usage.TurnEnd{
						Key:       key,
						SessionID: sid,
						At:        at,
					})
				}
			case "context_compacted":
				batch.Compactions = append(batch.Compactions, usage.Compaction{
					Key:       lineKey,
					SessionID: sid,
					AgentID:   agentID,
					At:        at,
					Trigger:   "auto",
				})
			}

		case "response_item":
			var item struct {
				Type      string          `json:"type"`
				ID        string          `json:"id"`
				CallID    string          `json:"call_id"`
				Name      string          `json:"name"`
				Namespace string          `json:"namespace"`
				Role      string          `json:"role"`
				Arguments json.RawMessage `json:"arguments"`
				Input     json.RawMessage `json:"input"`
				Action    json.RawMessage `json:"action"`
				Output    json.RawMessage `json:"output"`
				Content   json.RawMessage `json:"content"`
			}
			if json.Unmarshal(env.Payload, &item) != nil {
				batch.Skipped++
				continue
			}
			sid := ensureSession()
			switch item.Type {
			case "message":
				text := extractCodexContentText(item.Content)
				switch item.Role {
				case "user":
					if isCodexSystemContext(text) {
						continue
					}
					if title == "" {
						title = cleanPromptTitle(text)
					}
					if agentID == "" && strings.TrimSpace(text) != "" {
						pKey := lineKey
						if item.ID != "" {
							pKey = usage.CutLabel(item.ID)
						}
						batch.Prompts = append(batch.Prompts, usage.Prompt{
							Key:       pKey,
							SessionID: sid,
							AgentID:   agentID,
							At:        at,
							Source:    "user",
							Chars:     utf8.RuneCountInString(text),
						})
					}
				case "assistant":
					mKey := lineKey
					if item.ID != "" {
						mKey = usage.CutLabel(item.ID)
					}
					batch.ModelCalls = append(batch.ModelCalls, usage.ModelCall{
						Key:       mKey,
						SessionID: sid,
						AgentID:   agentID,
						At:        at,
						Model:     currentModelOf(currentModel),
					})
				}

			case "function_call", "custom_tool_call", "local_shell_call":
				callID := item.CallID
				if callID == "" {
					callID = item.ID
				}
				if callID == "" {
					callID = lineKey
				}
				toolName := codexToolName(item.Type, item.Name, item.Namespace)
				cmd, subType, _ := parseCodexToolCallArgs(toolName, item.Arguments, item.Input, item.Action)
				call := usage.ToolCall{
					Key:        usage.CutLabel(callID),
					SessionID:  sid,
					AgentID:    agentID,
					At:         at,
					MessageKey: lineKey,
				}
				usage.ClassifyTool(&call, toolName, "", subType, cmd)
				batch.ToolCalls = append(batch.ToolCalls, call)

			case "function_call_output", "custom_tool_call_output":
				callID := item.CallID
				if callID == "" {
					callID = item.ID
				}
				if callID == "" {
					continue
				}
				outStr := extractCodexOutputString(item.Output)
				isErr, durMs := parseCodexOutputMeta(outStr)
				batch.ToolResults = append(batch.ToolResults, usage.ToolResult{
					Key:        usage.CutLabel(callID),
					SessionID:  sid,
					At:         at,
					IsError:    isErr,
					DurationMs: durMs,
				})
			}
		}
	}
	return finalizeCodexBatch(batch, in, sr.off, session, agentID, agentType, cwd, title, cliVersion, gitBranch, first, last, hashSeed), nil
}

func (codexAdapter) Timeline(r io.ReadSeeker, req usage.TimelineRequest) (usage.TimelinePage, error) {
	return readPagedTimeline(r, req, func(data []byte, start int64, st *pageState) ([]usage.TimelineItem, bool) {
		trimmed := bytes.TrimSpace(data)
		if len(trimmed) == 0 {
			return nil, true
		}
		env, valid := unwrapCodexEnvelope(trimmed)
		if !valid {
			return nil, false
		}
		at := parseTimestamp(env.Timestamp)
		base := "cx-" + strconv.FormatInt(start, 10)

		switch env.Type {
		case "turn_context":
			var tc struct {
				Model string `json:"model"`
			}
			if json.Unmarshal(env.Payload, &tc) == nil && tc.Model != "" {
				st.Model = usage.CutLabel(tc.Model)
			}
			return nil, true

		case "event_msg":
			var ev struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(env.Payload, &ev) != nil {
				return nil, true
			}
			switch ev.Type {
			case "task_complete", "turn_complete":
				sys := usage.TimelineSystem{Kind: usage.SystemTurnEnd}
				return []usage.TimelineItem{{
					ID:      itemID(base, start, 0),
					At:      at,
					Kind:    usage.ItemSystem,
					AgentID: req.AgentID,
					Label:   "Turn ended",
					System:  &sys,
				}}, true
			case "context_compacted":
				sys := usage.TimelineSystem{Kind: usage.SystemCompaction, Trigger: "auto"}
				return []usage.TimelineItem{{
					ID:      itemID(base, start, 0),
					At:      at,
					Kind:    usage.ItemSystem,
					AgentID: req.AgentID,
					Label:   "Context compacted (auto)",
					System:  &sys,
				}}, true
			}
			return nil, true

		case "response_item":
			var item struct {
				Type      string          `json:"type"`
				ID        string          `json:"id"`
				CallID    string          `json:"call_id"`
				Name      string          `json:"name"`
				Namespace string          `json:"namespace"`
				Role      string          `json:"role"`
				Arguments json.RawMessage `json:"arguments"`
				Input     json.RawMessage `json:"input"`
				Action    json.RawMessage `json:"action"`
				Output    json.RawMessage `json:"output"`
				Content   json.RawMessage `json:"content"`
			}
			if json.Unmarshal(env.Payload, &item) != nil {
				return nil, false
			}
			if item.ID != "" {
				base = item.ID
			}
			switch item.Type {
			case "reasoning":
				return []usage.TimelineItem{{
					ID:      itemID(base, start, 0),
					At:      at,
					Kind:    usage.ItemThinking,
					AgentID: req.AgentID,
					Model:   currentModelOf(st.Model),
				}}, true

			case "message":
				text := extractCodexContentText(item.Content)
				if strings.TrimSpace(text) == "" {
					return nil, true
				}
				switch item.Role {
				case "user":
					if isCodexSystemContext(text) {
						return nil, true
					}
					it := usage.TimelineItem{
						ID:      itemID(base, start, 0),
						At:      at,
						Kind:    usage.ItemPrompt,
						AgentID: req.AgentID,
					}
					it.Text, it.Truncated, it.Masked = displayText(text)
					return []usage.TimelineItem{it}, true
				case "assistant":
					it := usage.TimelineItem{
						ID:      itemID(base, start, 0),
						At:      at,
						Kind:    usage.ItemAssistant,
						AgentID: req.AgentID,
						Model:   currentModelOf(st.Model),
					}
					it.Text, it.Truncated, it.Masked = displayText(text)
					return []usage.TimelineItem{it}, true
				}
				return nil, true

			case "function_call", "custom_tool_call", "local_shell_call":
				callID := item.CallID
				if callID == "" {
					callID = item.ID
				}
				if callID == "" {
					callID = base
				}
				callID = usage.CutLabel(callID)
				toolName := usage.CutLabel(codexToolName(item.Type, item.Name, item.Namespace))
				cat := usage.CategoryOf(toolName)
				cmdRaw, _, rawArgs := parseCodexToolCallArgs(toolName, item.Arguments, item.Input, item.Action)
				maskedCmd := ""
				if usage.IsShellTool(toolName) {
					maskedCmd = usage.MaskCommand(cmdRaw)
				}
				inText, inTrunc, inMasked := maskJSONValue(rawArgs)
				it := usage.TimelineItem{
					ID:        itemID(base, start, 0),
					At:        at,
					Kind:      usage.ItemToolCall,
					AgentID:   req.AgentID,
					Model:     currentModelOf(st.Model),
					Truncated: inTrunc,
					Masked:    inMasked,
					Tool: &usage.TimelineTool{
						UseID:    callID,
						Name:     toolName,
						Category: cat,
						Command:  maskedCmd,
						Input:    inText,
					},
				}
				st.pushCall(openToolCall{
					ID:       callID,
					Name:     toolName,
					Category: cat,
					Command:  maskedCmd,
					AtMs:     at.UnixMilli(),
				})
				return []usage.TimelineItem{it}, true

			case "function_call_output", "custom_tool_call_output":
				callID := item.CallID
				if callID == "" {
					callID = item.ID
				}
				callID = usage.CutLabel(callID)
				outStr := extractCodexOutputString(item.Output)
				isErr, durMs := parseCodexOutputMeta(outStr)
				it := usage.TimelineItem{
					ID:      itemID(base, start, 0),
					At:      at,
					Kind:    usage.ItemToolResult,
					AgentID: req.AgentID,
				}
				it.Text, it.Truncated, it.Masked = displayText(outStr)
				call, known := st.popCall(callID)
				tool := &usage.TimelineTool{
					UseID:   callID,
					IsError: isErr,
				}
				if known {
					tool.Name = call.Name
					tool.Category = call.Category
					tool.Command = call.Command
				}
				switch {
				case durMs > 0:
					tool.DurationMs = &durMs
				case known && call.AtMs > 0 && !at.IsZero() && at.UnixMilli() >= call.AtMs:
					elapsed := at.UnixMilli() - call.AtMs
					tool.DurationMs = &elapsed
				}
				switch {
				case isErr:
					tool.Delivery = usage.DeliveryError
				case !known:
					tool.Delivery = usage.DeliveryOrphan
				case it.Truncated:
					tool.Delivery = usage.DeliveryTruncated
				default:
					tool.Delivery = usage.DeliveryDelivered
				}
				it.Tool = tool
				return []usage.TimelineItem{it}, true
			}
		}
		return nil, true
	})
}

func currentModelOf(m string) string {
	if m != "" {
		return m
	}
	return "codex-default"
}

func codexToolName(itemType, name, namespace string) string {
	if itemType == "local_shell_call" && name == "" {
		return usage.ToolNameLocalShell
	}
	if namespace == "multi_agent_v1" && name == "spawn_agent" {
		return usage.ToolNameSpawnAgentV1
	}
	if name == "" {
		return itemType
	}
	return name
}

func parseCodexToolCallArgs(toolName string, arguments, input, action json.RawMessage) (command, subagentType string, rawForDisplay json.RawMessage) {
	// Arguments in OpenAI/Codex function_call is usually a JSON-encoded string,
	// e.g. "{\"cmd\":\"git status\"}". Decode it into raw JSON when possible!
	resolved := arguments
	if len(resolved) == 0 {
		resolved = input
	}
	if len(resolved) == 0 {
		resolved = action
	}
	if len(resolved) > 0 && resolved[0] == '"' {
		var s string
		if json.Unmarshal(resolved, &s) == nil {
			trimmed := strings.TrimSpace(s)
			if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
				resolved = json.RawMessage(trimmed)
			} else {
				command = s
			}
		}
	}
	rawForDisplay = resolved
	if len(resolved) > 0 && resolved[0] == '{' {
		var m map[string]any
		if json.Unmarshal(resolved, &m) == nil {
			command = extractCommandFromMap(m)
			if st, ok := m["agent_type"].(string); ok && st != "" {
				subagentType = st
			} else if st, ok := m["role"].(string); ok && st != "" {
				subagentType = st
			}
		}
	}
	if usage.IsAgentTool(toolName) && subagentType == "" {
		subagentType = "codex-subagent"
	}
	return command, subagentType, rawForDisplay
}

func extractCommandFromMap(m map[string]any) string {
	for _, k := range []string{"cmd", "command", "CommandLine"} {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		switch x := v.(type) {
		case string:
			return x
		case []any:
			parts := make([]string, 0, len(x))
			for _, elem := range x {
				if s, ok := elem.(string); ok {
					parts = append(parts, shellQuoteIfNeeded(s))
				}
			}
			return strings.Join(parts, " ")
		}
	}
	return ""
}

func shellQuoteIfNeeded(s string) string {
	if s == "" || strings.ContainsAny(s, " \t\n\"'&;|<>") {
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	return s
}

func extractCodexContentText(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		_ = json.Unmarshal(trimmed, &s)
		return s
	}
	if trimmed[0] == '[' {
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(trimmed, &blocks) == nil {
			var parts []string
			for _, b := range blocks {
				switch b.Type {
				case "input_text", "output_text", "text":
					if b.Text != "" {
						parts = append(parts, b.Text)
					}
				}
			}
			return strings.Join(parts, "\n")
		}
	}
	return ""
}

func isCodexSystemContext(text string) bool {
	t := strings.TrimSpace(text)
	return strings.HasPrefix(t, "<environment_context>") ||
		strings.HasPrefix(t, "<permissions instructions>") ||
		strings.HasPrefix(t, "<INSTRUCTIONS>")
}

func extractCodexOutputString(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return s
		}
	}
	return string(trimmed)
}

func parseCodexOutputMeta(out string) (isError bool, durationMs int64) {
	if m := codexExitCodeRe.FindStringSubmatch(out); len(m) == 2 {
		if code, err := strconv.Atoi(m[1]); err == nil && code != 0 {
			isError = true
		}
	}
	if m := codexWallTimeRe.FindStringSubmatch(out); len(m) == 2 {
		if secs, err := strconv.ParseFloat(m[1], 64); err == nil && secs > 0 {
			durationMs = int64(math.Round(secs * 1000))
		}
	}
	trimmed := strings.TrimSpace(out)
	if strings.HasPrefix(trimmed, "{") {
		var obj struct {
			TimedOut *bool  `json:"timed_out"`
			Error    string `json:"error"`
			ExitCode *int   `json:"exit_code"`
			Metadata *struct {
				ExitCode    *int     `json:"exit_code"`
				DurationSec *float64 `json:"duration_seconds"`
			} `json:"metadata"`
		}
		if json.Unmarshal([]byte(trimmed), &obj) == nil {
			if obj.TimedOut != nil && *obj.TimedOut {
				isError = true
			}
			if obj.Error != "" {
				isError = true
			}
			if obj.ExitCode != nil && *obj.ExitCode != 0 {
				isError = true
			}
			if obj.Metadata != nil {
				if obj.Metadata.ExitCode != nil && *obj.Metadata.ExitCode != 0 {
					isError = true
				}
				if obj.Metadata.DurationSec != nil && *obj.Metadata.DurationSec > 0 && durationMs == 0 {
					durationMs = int64(math.Round(*obj.Metadata.DurationSec * 1000))
				}
			}
		}
	}
	return isError, durationMs
}

func finalizeCodexBatch(batch usage.Batch, in usage.ScanInput, nextOff int64, session, agentID, agentType, cwd, title, version, branch string, first, last time.Time, seed []byte) usage.Batch {
	if session == "" && batch.Lines > 0 {
		session = fallbackSessionID("codex", seed)
	}
	batch.BaseOffset = in.Base
	batch.NextOffset = nextOff
	batch.Session = usage.SessionPatch{
		Client:        usage.ClientCodex,
		RootID:        in.RootID,
		SessionID:     usage.CutLabel(session),
		AgentID:       usage.CutLabel(agentID),
		AgentType:     usage.CutLabel(agentType),
		ProjectPath:   usage.CutLabel(cwd),
		Title:         usage.CutLabel(title),
		Entrypoint:    "codex-cli",
		ClientVersion: usage.CutLabel(version),
		GitBranch:     usage.CutLabel(branch),
		FirstAt:       first,
		LastAt:        last,
	}
	return batch
}
