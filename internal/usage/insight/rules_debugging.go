package insight

import (
	"cmp"
	"slices"

	"github.com/0xmhha/trace-agent/internal/usage"
)

// Unanswered tool calls: tool invocations recorded without a matching tool
// result, indicating a hung shell command, disconnected MCP server, or a turn
// interrupted before tool delivery completed.
const (
	unansweredMinCalls  int64 = 1
	unansweredCritCalls int64 = 5
	unansweredCritPct   int64 = 20
)

type unansweredToolsText struct {
	title, detail          text
	pendingCalls, sessions text
	advice                 advice
}

func unansweredToolsMessages() unansweredToolsText {
	return unansweredToolsText{
		title: text{
			usage.LocaleEnglish: "%s tool calls received no response",
			usage.LocaleKorean:  "도구 호출 %s건에 응답이 전달되지 않았습니다",
		},
		detail: text{
			usage.LocaleEnglish: "%s tool calls ended without a tool result. A shell command may have hung, an MCP server may have disconnected, or the session stopped mid-turn.",
			usage.LocaleKorean:  "도구 호출 %s건이 결과 없이 끝났습니다. 셸 명령이 멈췄거나 MCP 서버 연결이 끊겼거나 턴 도중 세션이 중단됐을 수 있습니다.",
		},
		pendingCalls: text{
			usage.LocaleEnglish: "Calls without a response",
			usage.LocaleKorean:  "응답 미전달 호출",
		},
		sessions: text{
			usage.LocaleEnglish: "Affected sessions",
			usage.LocaleKorean:  "영향받은 세션",
		},
		advice: advice{
			title: text{
				usage.LocaleEnglish: "Inspect unanswered calls in the timeline",
				usage.LocaleKorean:  "타임라인에서 응답 미전달 호출 점검",
			},
			action: text{
				usage.LocaleEnglish: "Open the linked sessions and filter for pending calls to check command timeouts and MCP server health.",
				usage.LocaleKorean:  "연결된 세션을 열고 미전달 호출 필터로 명령 제한 시간과 MCP 서버 상태를 점검합니다.",
			},
		},
	}
}

func evalUnansweredTools(in usage.InsightInput) verdict {
	totalCalls := in.Overview.ToolCalls
	var toolRowCalls int64
	for _, t := range in.Tools.Tools {
		toolRowCalls += max(t.Calls, 0)
	}
	totalCalls = max(totalCalls, toolRowCalls)

	var (
		sessionPending int64
		affected       []usage.SessionRow
	)
	for _, s := range in.Sessions {
		if s.ToolPending > 0 {
			sessionPending += s.ToolPending
			affected = append(affected, s)
		}
	}
	pending := max(in.Overview.ToolPending, sessionPending)
	if totalCalls == 0 && pending == 0 {
		return verdict{}
	}
	if pending < unansweredMinCalls {
		return verdict{judged: true}
	}

	slices.SortStableFunc(affected, func(a, b usage.SessionRow) int {
		return cmp.Or(cmp.Compare(b.ToolPending, a.ToolPending), cmp.Compare(a.ID, b.ID))
	})
	var ids []string
	if len(affected) > 0 {
		ids = make([]string, 0, len(affected))
		for _, s := range affected {
			ids = append(ids, s.ID)
		}
	}

	denom := max(totalCalls, pending)
	sev := usage.SeverityWarn
	if pending >= unansweredCritCalls || atLeastPercent(pending, denom, unansweredCritPct) {
		sev = usage.SeverityCritical
	}

	w, m := newWriter(in.Locale), unansweredToolsMessages()
	evidence := []usage.Evidence{
		w.countOf(w.say(m.pendingCalls), pending, denom, unitCalls),
	}
	if len(affected) > 0 {
		evidence = append(evidence, w.count(w.say(m.sessions), int64(len(affected)), unitSessions))
	}
	cntText := formatCount(pending)
	return verdict{judged: true, findings: []finding{{
		severity:       sev,
		title:          w.say(m.title, cntText),
		detail:         w.say(m.detail, cntText),
		evidence:       evidence,
		sessionIDs:     ids,
		recommendation: w.recommend(usage.RecommendHabit, m.advice, ""),
	}}}
}

// High-error session: individual sessions where a high share of tool calls
// failed repeatedly, signaling blind retry loops.
const (
	highErrorMinCalls  int64 = 8
	highErrorMinErrors int64 = 4
	highErrorRatePct   int64 = 30
	highErrorCritCount int   = 3
)

type highErrorSessionText struct {
	title, detail         text
	sessions, worstErrors text
	advice                advice
}

func highErrorSessionMessages() highErrorSessionText {
	return highErrorSessionText{
		title: text{
			usage.LocaleEnglish: "%d sessions repeated failing tool calls",
			usage.LocaleKorean:  "도구 실패가 되풀이된 세션이 %d개입니다",
		},
		detail: text{
			usage.LocaleEnglish: "In these sessions at least %[1]d%% of tool calls failed, up to %[2]s errors in a single session. Repeated retries waste tokens without fixing the root cause.",
			usage.LocaleKorean:  "이 세션들에서는 도구 호출의 %[1]d%% 이상이 실패했고 한 세션에서 최대 %[2]s회 오류가 났습니다. 원인 파악 없는 재시도는 토큰만 소모합니다.",
		},
		sessions: text{
			usage.LocaleEnglish: "Sessions with repeated failures",
			usage.LocaleKorean:  "실패가 반복된 세션",
		},
		worstErrors: text{
			usage.LocaleEnglish: "Most tool errors in one session",
			usage.LocaleKorean:  "한 세션의 최대 도구 실패",
		},
		advice: advice{
			title: text{
				usage.LocaleEnglish: "Interrupt retry loops and clarify constraints",
				usage.LocaleKorean:  "반복 재시도 중단 및 제약 조건 명시",
			},
			action: text{
				usage.LocaleEnglish: "When an agent hits the same tool error twice, pause the turn and supply the exact command, path or environment constraint in your prompt.",
				usage.LocaleKorean:  "에이전트가 같은 도구 오류를 두 번 이상 겪으면 턴을 멈추고 정확한 명령이나 경로, 환경 제약을 프롬프트에 명시합니다.",
			},
		},
	}
}

func evalHighErrorSession(in usage.InsightInput) verdict {
	var (
		eligible int
		failing  []usage.SessionRow
	)
	for _, s := range in.Sessions {
		if s.ToolCalls < highErrorMinCalls {
			continue
		}
		eligible++
		if s.ToolErrors >= highErrorMinErrors && atLeastPercent(s.ToolErrors, s.ToolCalls, highErrorRatePct) {
			failing = append(failing, s)
		}
	}
	if eligible == 0 {
		return verdict{}
	}
	if len(failing) == 0 {
		return verdict{judged: true}
	}

	slices.SortStableFunc(failing, func(a, b usage.SessionRow) int {
		return cmp.Or(cmp.Compare(b.ToolErrors, a.ToolErrors), cmp.Compare(a.ID, b.ID))
	})
	ids := make([]string, 0, len(failing))
	for _, s := range failing {
		ids = append(ids, s.ID)
	}
	sev := usage.SeverityWarn
	if len(failing) >= highErrorCritCount {
		sev = usage.SeverityCritical
	}

	w, m := newWriter(in.Locale), highErrorSessionMessages()
	return verdict{judged: true, findings: []finding{{
		severity: sev,
		title:    w.say(m.title, len(failing)),
		detail:   w.say(m.detail, highErrorRatePct, formatCount(failing[0].ToolErrors)),
		evidence: []usage.Evidence{
			w.countOf(w.say(m.sessions), int64(len(failing)), int64(len(in.Sessions)), unitSessions),
			w.count(w.say(m.worstErrors), failing[0].ToolErrors, unitCalls),
		},
		sessionIDs:     ids,
		recommendation: w.recommend(usage.RecommendHabit, m.advice, ""),
	}}}
}

// Broad prompt churn: sessions where each user prompt triggers an unusually
// large number of tool calls, indicating overly broad or underspecified vibe
// coding prompts.
const (
	churnJudgeMinCalls  int64 = 10
	churnMinCalls       int64 = 25
	churnCallsPerPrompt int64 = 25
)

type broadPromptChurnText struct {
	title, detail       text
	sessions, peakRatio text
	advice              advice
}

func broadPromptChurnMessages() broadPromptChurnText {
	return broadPromptChurnText{
		title: text{
			usage.LocaleEnglish: "%d sessions ran %d or more tool calls per prompt",
			usage.LocaleKorean:  "프롬프트당 도구 호출이 %[2]d회 이상인 세션이 %[1]d개입니다",
		},
		detail: text{
			usage.LocaleEnglish: "One session averaged %s tool calls per prompt. Broad or underspecified prompts force the agent to search and retry across the workspace on its own.",
			usage.LocaleKorean:  "한 세션에서 프롬프트당 평균 %s회의 도구를 호출했습니다. 범위가 넓거나 모호한 프롬프트는 에이전트가 작업 공간 전체를 스스로 탐색하고 재시도하게 만듭니다.",
		},
		sessions: text{
			usage.LocaleEnglish: "High-churn sessions",
			usage.LocaleKorean:  "과다 탐색 세션",
		},
		peakRatio: text{
			usage.LocaleEnglish: "Highest tool calls per prompt",
			usage.LocaleKorean:  "프롬프트당 최대 도구 호출",
		},
		advice: advice{
			title: text{
				usage.LocaleEnglish: "Scope prompts to target files and steps",
				usage.LocaleKorean:  "프롬프트에 대상 파일과 단계 지정",
			},
			action: text{
				usage.LocaleEnglish: "Name the target files or modules in your prompt and agree on a short plan before running large edits.",
				usage.LocaleKorean:  "프롬프트에 대상 파일이나 모듈을 짚어 주고 큰 수정 전에는 짧은 계획을 먼저 확정한 뒤 실행합니다.",
			},
		},
	}
}

func evalBroadPromptChurn(in usage.InsightInput) verdict {
	var (
		eligible int
		churned  []usage.SessionRow
	)
	for _, s := range in.Sessions {
		if s.Prompts < 1 || s.ToolCalls < churnJudgeMinCalls {
			continue
		}
		eligible++
		if s.ToolCalls >= churnMinCalls && s.ToolCalls >= s.Prompts*churnCallsPerPrompt {
			churned = append(churned, s)
		}
	}
	if eligible == 0 {
		return verdict{}
	}
	if len(churned) == 0 {
		return verdict{judged: true}
	}

	slices.SortStableFunc(churned, func(a, b usage.SessionRow) int {
		ra := a.ToolCalls / max(a.Prompts, 1)
		rb := b.ToolCalls / max(b.Prompts, 1)
		return cmp.Or(cmp.Compare(rb, ra), cmp.Compare(b.ToolCalls, a.ToolCalls), cmp.Compare(a.ID, b.ID))
	})
	ids := make([]string, 0, len(churned))
	for _, s := range churned {
		ids = append(ids, s.ID)
	}
	peak := churned[0].ToolCalls / max(churned[0].Prompts, 1)
	w, m := newWriter(in.Locale), broadPromptChurnMessages()
	return verdict{judged: true, findings: []finding{{
		severity: usage.SeverityInfo,
		title:    w.say(m.title, len(churned), churnCallsPerPrompt),
		detail:   w.say(m.detail, formatCount(peak)),
		evidence: []usage.Evidence{
			w.countOf(w.say(m.sessions), int64(len(churned)), int64(len(in.Sessions)), unitSessions),
			w.count(w.say(m.peakRatio), peak, unitCalls),
		},
		sessionIDs:     ids,
		recommendation: w.recommend(usage.RecommendHabit, m.advice, ""),
	}}}
}
