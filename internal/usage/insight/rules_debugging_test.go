package insight

import (
	"slices"
	"testing"

	"github.com/0xmhha/trace-agent/internal/usage"
)

func TestDebuggingAndHabitRules(t *testing.T) {
	t.Run("unanswered tool calls links affected sessions", func(t *testing.T) {
		runRuleCases(t, ruleUnansweredTools, []ruleCase{
			{
				name: "skipped when no tool calls",
				in:   usage.InsightInput{},
				want: outcomeSkipped,
			},
			{
				name: "passes when all tool calls answered",
				in:   usage.InsightInput{Overview: usage.Overview{ToolCalls: 20, ToolPending: 0}},
				want: outcomePassed,
			},
			{
				name: "warns and links sessions sorted by pending count",
				in: usage.InsightInput{
					Overview: usage.Overview{ToolCalls: 50, ToolPending: 3},
					Sessions: []usage.SessionRow{
						{ID: "sess-b", ToolPending: 1},
						{ID: "sess-a", ToolPending: 2},
					},
				},
				want: outcomeFired,
				items: []wantInsight{{
					id:         "unanswered-tool-calls",
					severity:   usage.SeverityWarn,
					evidence:   []usage.Evidence{evOf("응답 미전달 호출", 3, 50, koTimes), ev("영향받은 세션", 2, koItems)},
					recKind:    usage.RecommendHabit,
					sessionIDs: []string{"sess-a", "sess-b"},
				}},
			},
			{
				name: "critical when five or more calls are unanswered",
				in:   usage.InsightInput{Overview: usage.Overview{ToolCalls: 30, ToolPending: 5}},
				want: outcomeFired,
				items: []wantInsight{{
					id:       "unanswered-tool-calls",
					severity: usage.SeverityCritical,
					evidence: []usage.Evidence{evOf("응답 미전달 호출", 5, 30, koTimes)},
					recKind:  usage.RecommendHabit,
				}},
			},
		})
	})

	t.Run("high error session detects retry loops", func(t *testing.T) {
		runRuleCases(t, ruleHighErrorSession, []ruleCase{
			{
				name: "skipped when sessions have few tool calls",
				in:   usage.InsightInput{Sessions: []usage.SessionRow{{ID: "s-1", ToolCalls: 6, ToolErrors: 2}}},
				want: outcomeSkipped,
			},
			{
				name: "passes when error rate is below threshold",
				in:   usage.InsightInput{Sessions: []usage.SessionRow{{ID: "s-1", ToolCalls: 20, ToolErrors: 2}}},
				want: outcomePassed,
			},
			{
				name: "fires and orders sessions by error count",
				in: usage.InsightInput{
					Sessions: []usage.SessionRow{
						{ID: "s-low", ToolCalls: 12, ToolErrors: 4},
						{ID: "s-high", ToolCalls: 20, ToolErrors: 9},
						{ID: "s-clean", ToolCalls: 15, ToolErrors: 0},
					},
				},
				want: outcomeFired,
				items: []wantInsight{{
					id:         "high-error-session",
					severity:   usage.SeverityWarn,
					evidence:   []usage.Evidence{evOf("실패가 반복된 세션", 2, 3, koItems), ev("한 세션의 최대 도구 실패", 9, koTimes)},
					recKind:    usage.RecommendHabit,
					sessionIDs: []string{"s-high", "s-low"},
				}},
			},
		})
	})

	t.Run("broad prompt churn detects underspecified prompts", func(t *testing.T) {
		runRuleCases(t, ruleBroadPromptChurn, []ruleCase{
			{
				name: "skipped when sessions are tiny",
				in:   usage.InsightInput{Sessions: []usage.SessionRow{{ID: "s-1", Prompts: 2, ToolCalls: 6}}},
				want: outcomeSkipped,
			},
			{
				name: "passes when prompts are well scoped",
				in:   usage.InsightInput{Sessions: []usage.SessionRow{{ID: "s-1", Prompts: 4, ToolCalls: 28}}},
				want: outcomePassed,
			},
			{
				name: "fires when tool calls per prompt exceed threshold",
				in: usage.InsightInput{
					Sessions: []usage.SessionRow{
						{ID: "s-vibe", Prompts: 2, ToolCalls: 64},
						{ID: "s-tidy", Prompts: 5, ToolCalls: 20},
					},
				},
				want: outcomeFired,
				items: []wantInsight{{
					id:         "broad-prompt-churn",
					severity:   usage.SeverityInfo,
					evidence:   []usage.Evidence{evOf("과다 탐색 세션", 1, 2, koItems), ev("프롬프트당 최대 도구 호출", 32, koTimes)},
					recKind:    usage.RecommendHabit,
					sessionIDs: []string{"s-vibe"},
				}},
			},
		})
	})

	t.Run("tool and shell rules attach session IDs across clients", func(t *testing.T) {
		in := usage.InsightInput{
			Tools: usage.Tools{
				Tools:    []usage.ToolUsage{builtin(usage.ToolNameRunCommand, 60, 15)},
				Programs: []usage.GroupUsage{program("cat", 35), program("grep", 20)},
			},
			ToolSessions: map[string][]string{
				usage.ToolNameRunCommand: {"agy-sess-1", "agy-sess-2"},
			},
			ProgramSessions: map[string][]string{
				"cat":  {"agy-sess-1"},
				"grep": {"agy-sess-2"},
			},
		}
		report := Evaluate(in, fixedNow())
		byID := map[string]usage.Insight{}
		for _, it := range report.Items {
			byID[it.ID] = it
		}
		runCmdInsight, ok := byID["tool-error-rate:run_command"]
		if !ok {
			t.Fatalf("expected tool-error-rate:run_command to fire, got %v", itemIDs(report.Items))
		}
		if !slices.Equal(runCmdInsight.SessionIDs, []string{"agy-sess-1", "agy-sess-2"}) {
			t.Fatalf("run_command SessionIDs = %v", runCmdInsight.SessionIDs)
		}
		bashOverTools, ok := byID["bash-instead-of-tools"]
		if !ok {
			t.Fatalf("expected bash-instead-of-tools to fire for run_command, got %v", itemIDs(report.Items))
		}
		if !slices.Equal(bashOverTools.SessionIDs, []string{"agy-sess-1", "agy-sess-2"}) {
			t.Fatalf("bash-instead-of-tools SessionIDs = %v", bashOverTools.SessionIDs)
		}
	})
}
