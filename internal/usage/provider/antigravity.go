package provider

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/0xmhha/trace-agent/internal/usage"
)

type antigravityAdapter struct{}

func (antigravityAdapter) Client() usage.AgentClient { return usage.ClientAntigravity }

type agyStep struct {
	StepIndex       *int            `json:"step_index"`
	Source          string          `json:"source"`
	Type            string          `json:"type"`
	Status          string          `json:"status"`
	CreatedAt       string          `json:"created_at"`
	Timestamp       string          `json:"timestamp"`
	ConversationID  string          `json:"conversation_id"`
	SessionID       string          `json:"session_id"`
	AgentID         string          `json:"agent_id"`
	Cwd             string          `json:"cwd"`
	Workspace       string          `json:"workspace"`
	Model           string          `json:"model"`
	InputTokens     int64           `json:"input_tokens"`
	CacheReadTokens int64           `json:"cache_read_tokens"`
	CacheCreate     int64           `json:"cache_creation_tokens"`
	OutputTokens    int64           `json:"output_tokens"`
	ThinkingTokens  int64           `json:"thinking_tokens"`
	Thinking        string          `json:"thinking"`
	Content         string          `json:"content"`
	ToolCallID      string          `json:"tool_call_id"`
	ToolCalls       []agyToolCall   `json:"tool_calls"`
	TruncatedFields []string        `json:"truncated_fields"`
	Metadata        *agyMetadata    `json:"metadata"`
	UserInput       *agyUserInput   `json:"user_input"`
	PlannerResponse *agyPlannerResp `json:"planner_response"`
	Generic         *agyGeneric     `json:"generic"`
}

type agyMetadata struct {
	CreatedAt      string          `json:"created_at"`
	CompletedAt    string          `json:"completed_at"`
	Source         string          `json:"source"`
	GeneratorModel string          `json:"generator_model"`
	TokenUsage     *agyTokenCounts `json:"token_usage"`
}

type agyTokenCounts struct {
	InputTokens     int64 `json:"input_tokens"`
	CacheReadTokens int64 `json:"cache_read_tokens"`
	CacheCreate     int64 `json:"cache_creation_tokens"`
	OutputTokens    int64 `json:"output_tokens"`
	ThinkingTokens  int64 `json:"thinking_tokens"`
}

type agyUserInput struct {
	Items         []struct{ Text string `json:"text"` } `json:"items"`
	WorkspaceURIs []string                              `json:"workspace_uris"`
}

type agyPlannerResp struct {
	Thinking  string        `json:"thinking"`
	Response  string        `json:"response"`
	ToolCalls []agyToolCall `json:"tool_calls"`
}

type agyGeneric struct {
	Output string `json:"output"`
	Error  string `json:"error"`
}

type agyToolCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Args      json.RawMessage `json:"args"`
	Arguments json.RawMessage `json:"arguments"`
}

func normalizeAgyStep(s *agyStep) {
	if m := s.Metadata; m != nil {
		if s.CreatedAt == "" && m.CreatedAt != "" {
			s.CreatedAt = m.CreatedAt
		}
		if s.Source == "" && m.Source != "" {
			s.Source = m.Source
		}
		if s.Model == "" && m.GeneratorModel != "" {
			s.Model = m.GeneratorModel
		}
		if tu := m.TokenUsage; tu != nil {
			if s.InputTokens == 0 {
				s.InputTokens = tu.InputTokens
			}
			if s.CacheReadTokens == 0 {
				s.CacheReadTokens = tu.CacheReadTokens
			}
			if s.CacheCreate == 0 {
				s.CacheCreate = tu.CacheCreate
			}
			if s.OutputTokens == 0 {
				s.OutputTokens = tu.OutputTokens
			}
			if s.ThinkingTokens == 0 {
				s.ThinkingTokens = tu.ThinkingTokens
			}
		}
	}
	if ui := s.UserInput; ui != nil {
		if s.Content == "" {
			var parts []string
			for _, it := range ui.Items {
				if t := strings.TrimSpace(it.Text); t != "" {
					parts = append(parts, t)
				}
			}
			s.Content = strings.Join(parts, "\n")
		}
		if s.Workspace == "" && len(ui.WorkspaceURIs) > 0 {
			s.Workspace = strings.TrimPrefix(ui.WorkspaceURIs[0], "file://")
		}
	}
	if pr := s.PlannerResponse; pr != nil {
		if s.Thinking == "" {
			s.Thinking = pr.Thinking
		}
		if s.Content == "" {
			s.Content = pr.Response
		}
		if len(s.ToolCalls) == 0 && len(pr.ToolCalls) > 0 {
			s.ToolCalls = pr.ToolCalls
		}
	}
	if g := s.Generic; g != nil && s.Content == "" {
		if g.Error != "" {
			s.Content = g.Error
		} else {
			s.Content = g.Output
		}
	}
	for i := range s.ToolCalls {
		tc := &s.ToolCalls[i]
		if len(tc.Args) == 0 && len(tc.Arguments) > 0 {
			if tc.Arguments[0] == '"' {
				var unq string
				if json.Unmarshal(tc.Arguments, &unq) == nil {
					tc.Args = json.RawMessage(unq)
				}
			} else {
				tc.Args = tc.Arguments
			}
		}
	}
}

var (
	agyExitCodeRe  = regexp.MustCompile(`Command exited with code (-?\d+)`)
	agyCreatedAtRe = regexp.MustCompile(`Created At:\s*([^\r\n]+)`)
	agyDoneAtRe    = regexp.MustCompile(`Completed At:\s*([^\r\n]+)`)
)

func (antigravityAdapter) Scan(r io.Reader, in usage.ScanInput) (usage.Batch, error) {
	sr := newStreamReader(r, in.Base, usage.MaxLineBytes)
	var (
		batch   usage.Batch
		session = in.SessionID
		cwd     string
		title   string
		first   time.Time
		last    time.Time
		hashSeed []byte
	)
	for in.MaxBytes <= 0 || (sr.off-in.Base) < in.MaxBytes {
		ln, ok, err := sr.nextForScan()
		if err != nil {
			return finalizeAgyBatch(batch, in, sr.off, session, cwd, title, first, last, hashSeed), fmt.Errorf("read antigravity transcript: %w", err)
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
		var step agyStep
		if json.Unmarshal(trimmed, &step) != nil {
			batch.Skipped++
			continue
		}
		normalizeAgyStep(&step)
		lineSession := step.ConversationID
		if lineSession == "" {
			lineSession = step.SessionID
		}
		if in.SessionID != "" && lineSession != "" && lineSession != in.SessionID {
			batch.Foreign++
			continue
		}
		if session == "" && lineSession != "" {
			session = usage.CutLabel(lineSession)
		}
		if step.Cwd != "" {
			cwd = step.Cwd
		} else if step.Workspace != "" {
			cwd = step.Workspace
		}
		at := parseTimestamp(step.CreatedAt)
		if at.IsZero() {
			at = parseTimestamp(step.Timestamp)
		}
		if !at.IsZero() {
			if first.IsZero() || at.Before(first) {
				first = at
			}
			if at.After(last) {
				last = at
			}
		}
		if session == "" {
			session = fallbackSessionID("agy", hashSeed)
		}
		stepIdx := -1
		if step.StepIndex != nil {
			stepIdx = *step.StepIndex
		}
		stepKey := agyStepKey(stepIdx, ln.start)

		switch {
		case isAgyUserPrompt(step):
			if title == "" {
				title = cleanPromptTitle(step.Content)
			}
			if in.AgentID == "" {
				batch.Prompts = append(batch.Prompts, usage.Prompt{
					Key:       stepKey,
					SessionID: session,
					AgentID:   in.AgentID,
					At:        at,
					Source:    "user",
					Chars:     utf8.RuneCountInString(step.Content),
				})
			}

		case isAgyModelStep(step):
			thinkTok := step.ThinkingTokens
			if thinkTok == 0 && step.Thinking != "" {
				// Preserve non-zero indicator only when reported; do not fabricate tokens.
				thinkTok = 0
			}
			batch.ModelCalls = append(batch.ModelCalls, usage.ModelCall{
				Key:         stepKey,
				SessionID:   session,
				AgentID:     in.AgentID,
				At:          at,
				Model:       usage.CutLabel(step.Model),
				Input:       max(step.InputTokens, 0),
				Output:      max(step.OutputTokens, 0),
				CacheRead:   max(step.CacheReadTokens, 0),
				CacheCreate: max(step.CacheCreate, 0),
				Thinking:    max(thinkTok, 0),
				StopReason:  strings.ToLower(usage.CutLabel(step.Status)),
			})
			for i, tc := range step.ToolCalls {
				if tc.Name == "" {
					continue
				}
				callKey := agyToolCallKey(tc.ID, stepIdx, i, ln.start)
				call := usage.ToolCall{
					Key:        callKey,
					SessionID:  session,
					AgentID:    in.AgentID,
					At:         at,
					MessageKey: stepKey,
				}
				cmd, skill, subType, _ := parseAgyToolArgs(tc.Name, tc.Args)
				usage.ClassifyTool(&call, tc.Name, skill, subType, cmd)
				batch.ToolCalls = append(batch.ToolCalls, call)
			}

		case isAgyToolResponse(step):
			resKey := agyToolResponseKey(step.ToolCallID, stepIdx, ln.start)
			isErr, durMs := parseAgyResultMeta(step)
			batch.ToolResults = append(batch.ToolResults, usage.ToolResult{
				Key:        resKey,
				SessionID:  session,
				At:         at,
				IsError:    isErr,
				DurationMs: durMs,
			})
		}
	}
	return finalizeAgyBatch(batch, in, sr.off, session, cwd, title, first, last, hashSeed), nil
}

func (antigravityAdapter) Timeline(r io.ReadSeeker, req usage.TimelineRequest) (usage.TimelinePage, error) {
	return readPagedTimeline(r, req, func(data []byte, start int64, st *pageState) ([]usage.TimelineItem, bool) {
		trimmed := bytes.TrimSpace(data)
		if len(trimmed) == 0 {
			return nil, true
		}
		var step agyStep
		if json.Unmarshal(trimmed, &step) != nil {
			return nil, false
		}
		normalizeAgyStep(&step)
		lineSession := step.ConversationID
		if lineSession == "" {
			lineSession = step.SessionID
		}
		if req.SessionID != "" && lineSession != "" && lineSession != req.SessionID {
			return nil, true
		}
		at := parseTimestamp(step.CreatedAt)
		if at.IsZero() {
			at = parseTimestamp(step.Timestamp)
		}
		agentID := req.AgentID
		if step.AgentID != "" {
			agentID = usage.CutLabel(step.AgentID)
		}
		stepIdx := -1
		if step.StepIndex != nil {
			stepIdx = *step.StepIndex
		}
		base := agyStepKey(stepIdx, start)
		var items []usage.TimelineItem
		nextIdx := 0

		switch {
		case isAgyUserPrompt(step):
			it := usage.TimelineItem{
				ID:      itemID(base, start, nextIdx),
				At:      at,
				Kind:    usage.ItemPrompt,
				AgentID: agentID,
			}
			it.Text, it.Truncated, it.Masked = displayText(extractHumanPromptText(step.Content))
			if len(step.TruncatedFields) > 0 {
				it.Truncated = true
			}
			items = append(items, it)

		case isAgyModelStep(step):
			model := usage.CutLabel(step.Model)
			if model != "" {
				st.Model = model
			} else {
				model = st.Model
			}
			attachedUsage := false
			attach := func(it *usage.TimelineItem) {
				if attachedUsage {
					return
				}
				attachedUsage = true
				it.Model = model
				if step.InputTokens+step.OutputTokens+step.CacheReadTokens+step.CacheCreate > 0 {
					it.Tokens = &usage.TokenTotals{
						Input:       step.InputTokens,
						Output:      step.OutputTokens,
						CacheRead:   step.CacheReadTokens,
						CacheCreate: step.CacheCreate,
					}
				}
			}
			if step.Thinking != "" || step.ThinkingTokens > 0 {
				it := usage.TimelineItem{
					ID:      itemID(base, start, nextIdx),
					At:      at,
					Kind:    usage.ItemThinking,
					AgentID: agentID,
					Model:   model,
				}
				if step.ThinkingTokens > 0 {
					it.Tokens = &usage.TokenTotals{Output: step.ThinkingTokens}
				}
				nextIdx++
				items = append(items, it)
			}
			if strings.TrimSpace(step.Content) != "" {
				it := usage.TimelineItem{
					ID:      itemID(base, start, nextIdx),
					At:      at,
					Kind:    usage.ItemAssistant,
					AgentID: agentID,
				}
				it.Text, it.Truncated, it.Masked = displayText(step.Content)
				if len(step.TruncatedFields) > 0 {
					it.Truncated = true
				}
				attach(&it)
				nextIdx++
				items = append(items, it)
			}
			for i, tc := range step.ToolCalls {
				if tc.Name == "" {
					continue
				}
				callID := agyToolCallKey(tc.ID, stepIdx, i, start)
				name := usage.CutLabel(tc.Name)
				cat := usage.CategoryOf(name)
				cmdRaw, _, _, summary := parseAgyToolArgs(tc.Name, tc.Args)
				maskedCmd := ""
				if usage.IsShellTool(tc.Name) {
					maskedCmd = usage.MaskCommand(cmdRaw)
				}
				inText, inTrunc, inMasked := maskJSONValue(tc.Args)
				it := usage.TimelineItem{
					ID:        itemID(base, start, nextIdx),
					At:        at,
					Kind:      usage.ItemToolCall,
					AgentID:   agentID,
					Truncated: inTrunc || len(step.TruncatedFields) > 0,
					Masked:    inMasked,
					Tool: &usage.TimelineTool{
						UseID:    callID,
						Name:     name,
						Category: cat,
						Command:  maskedCmd,
						Summary:  summary,
						Input:    inText,
					},
				}
				attach(&it)
				st.pushCall(openToolCall{
					ID:       callID,
					Name:     name,
					Category: cat,
					Command:  maskedCmd,
					AtMs:     at.UnixMilli(),
				})
				nextIdx++
				items = append(items, it)
			}

		case isAgyToolResponse(step):
			resID := agyToolResponseKey(step.ToolCallID, stepIdx, start)
			isErr, durMs := parseAgyResultMeta(step)
			it := usage.TimelineItem{
				ID:      itemID(base, start, 0),
				At:      at,
				Kind:    usage.ItemToolResult,
				AgentID: agentID,
			}
			it.Text, it.Truncated, it.Masked = displayText(step.Content)
			if len(step.TruncatedFields) > 0 || strings.Contains(step.Content, "output was truncated") {
				it.Truncated = true
			}
			call, known := st.popCall(resID)
			tool := &usage.TimelineTool{
				UseID:   resID,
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
			items = append(items, it)
		}
		return items, true
	})
}

func isAgyUserPrompt(s agyStep) bool {
	return s.Type == "USER_INPUT" || (s.Source == "USER_EXPLICIT" && strings.TrimSpace(s.Content) != "")
}

func isAgyModelStep(s agyStep) bool {
	switch s.Type {
	case "PLANNER_RESPONSE", "FINAL_RESPONSE", "MODEL_RESPONSE", "ASSISTANT_RESPONSE":
		return true
	}
	return s.Source == "MODEL" && (s.Model != "" || len(s.ToolCalls) > 0)
}

func isAgyToolResponse(s agyStep) bool {
	switch s.Type {
	case "GENERIC", "TOOL_RESPONSE", "TOOL_RESULT":
		return true
	}
	return false
}

func agyStepKey(stepIdx int, offset int64) string {
	if stepIdx >= 0 {
		return "agy-s-" + strconv.Itoa(stepIdx)
	}
	return "agy-o-" + strconv.FormatInt(offset, 10)
}

func agyToolCallKey(explicitID string, stepIdx, callIndex int, offset int64) string {
	if explicitID != "" {
		return usage.CutLabel(explicitID)
	}
	if stepIdx >= 0 {
		// In Antigravity CLI transcripts, the i-th tool call of step S receives
		// its GENERIC response on step S + 1 + i.
		return "agy-step-" + strconv.Itoa(stepIdx+1+callIndex)
	}
	return fmt.Sprintf("agy-call-%d-%d", offset, callIndex)
}

func agyToolResponseKey(explicitID string, stepIdx int, offset int64) string {
	if explicitID != "" {
		return usage.CutLabel(explicitID)
	}
	if stepIdx >= 0 {
		return "agy-step-" + strconv.Itoa(stepIdx)
	}
	return fmt.Sprintf("agy-call-%d-0", offset)
}

// parseAgyToolArgs extracts shell command, skill, subagent type and display
// summary from Antigravity CLI tool arguments. Note that in compact
// transcript.jsonl, string values inside args may be double-quoted JSON strings.
func parseAgyToolArgs(toolName string, raw json.RawMessage) (command, skill, subagentType, summary string) {
	if len(raw) == 0 || raw[0] != '{' {
		return "", "", "", ""
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return "", "", "", ""
	}
	str := func(keys ...string) string {
		for _, k := range keys {
			v, ok := m[k]
			if !ok || v == nil {
				continue
			}
			s, ok := v.(string)
			if !ok || s == "" {
				continue
			}
			// Unquote double-encoded strings found in compact transcript.jsonl.
			if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
				var unq string
				if json.Unmarshal([]byte(s), &unq) == nil {
					s = unq
				}
			}
			return s
		}
		return ""
	}
	command = str("CommandLine", "command", "cmd")
	skill = str("skill", "Skill")
	subagentType = str("TypeName", "subagent_type", "Role")
	cand := str("toolSummary", "Description", "description", "Path", "file_path", "query", "Query", "Role")
	if cand != "" {
		masked, _ := usage.Mask(usage.CutRunes(cand, 2*usage.MaxLabelLen))
		summary = usage.CutLabel(masked)
	}
	if toolName == "read_file" && strings.Contains(command+cand, "SKILL.md") && skill == "" {
		// Detect skill loading in Antigravity CLI!
		skill = extractSkillNameFromPath(str("Path"))
	}
	return command, skill, subagentType, summary
}

func extractSkillNameFromPath(p string) string {
	if !strings.HasSuffix(p, "/SKILL.md") {
		return ""
	}
	dir := strings.TrimSuffix(p, "/SKILL.md")
	idx := strings.LastIndexByte(dir, '/')
	if idx >= 0 && idx+1 < len(dir) {
		return dir[idx+1:]
	}
	return ""
}

func parseAgyResultMeta(step agyStep) (isError bool, durationMs int64) {
	status := strings.ToUpper(step.Status)
	if status == "ERROR" || status == "FAILED" || status == "CANCELLED" {
		isError = true
	}
	if step.Generic != nil && step.Generic.Error != "" {
		isError = true
	}
	if strings.Contains(step.Content, "Encountered error in tool execution:") {
		isError = true
	}
	if m := agyExitCodeRe.FindStringSubmatch(step.Content); len(m) == 2 {
		if code, err := strconv.Atoi(m[1]); err == nil && code != 0 {
			isError = true
		}
	}
	var startAt, endAt time.Time
	if m := agyCreatedAtRe.FindStringSubmatch(step.Content); len(m) == 2 {
		startAt = parseTimestamp(m[1])
	}
	if m := agyDoneAtRe.FindStringSubmatch(step.Content); len(m) == 2 {
		endAt = parseTimestamp(m[1])
	}
	if !startAt.IsZero() && !endAt.IsZero() && !endAt.Before(startAt) {
		durationMs = endAt.Sub(startAt).Milliseconds()
	}
	return isError, durationMs
}

func extractHumanPromptText(raw string) string {
	s := strings.TrimSpace(raw)
	if start := strings.Index(s, "<USER_REQUEST>"); start >= 0 {
		body := s[start+len("<USER_REQUEST>"):]
		if end := strings.Index(body, "</USER_REQUEST>"); end >= 0 {
			return strings.TrimSpace(body[:end])
		}
	}
	return s
}

func finalizeAgyBatch(batch usage.Batch, in usage.ScanInput, nextOff int64, session, cwd, title string, first, last time.Time, seed []byte) usage.Batch {
	if session == "" && batch.Lines > 0 {
		session = fallbackSessionID("agy", seed)
	}
	batch.BaseOffset = in.Base
	batch.NextOffset = nextOff
	batch.Session = usage.SessionPatch{
		Client:      usage.ClientAntigravity,
		RootID:      in.RootID,
		SessionID:   usage.CutLabel(session),
		AgentID:     in.AgentID,
		ProjectPath: usage.CutLabel(cwd),
		Title:       usage.CutLabel(title),
		Entrypoint:  "agy-cli",
		FirstAt:     first,
		LastAt:      last,
	}
	return batch
}

func fallbackSessionID(prefix string, seed []byte) string {
	if len(seed) == 0 {
		return prefix + "-unknown"
	}
	sum := sha256.Sum256(seed)
	return prefix + "-" + hex.EncodeToString(sum[:8])
}
