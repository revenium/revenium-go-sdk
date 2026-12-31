package enforcement

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEvaluate_EmptyRulesAllows(t *testing.T) {
	require.NoError(t, evaluate(ruleSet{}, EvalContext{SubscriberID: "sub1"}))
}

func TestEvaluate_NonBreachedIsSkipped(t *testing.T) {
	rules := []Rule{
		{
			RuleID: 1, Name: "not-breached", Filters: []Filter{isFilter(DimensionSubscriber, "sub1")},
			Threshold: 100, CurrentValue: 50,
			Action: ActionBlock, Breached: false,
		},
	}
	require.NoError(t, evaluate(rulesOf(rules...), EvalContext{SubscriberID: "sub1"}))
}

func TestEvaluate_BlockRuleReturnsStructuredError(t *testing.T) {
	rules := []Rule{
		{
			RuleID: 42, Name: "monthly-cap", Filters: []Filter{isFilter(DimensionSubscriber, "sub1")},
			Threshold: 100, CurrentValue: 150, PeriodType: "MONTHLY",
			Action: ActionBlock, Breached: true,
		},
	}
	err := evaluate(rulesOf(rules...), EvalContext{SubscriberID: "sub1"})
	require.Error(t, err)
	var ece *ErrCostLimitExceeded
	require.True(t, errors.As(err, &ece), "expected ErrCostLimitExceeded, got %T", err)
	assert.Equal(t, "42", ece.RuleID)
	assert.Equal(t, "monthly-cap", ece.RuleName)
	assert.Equal(t, 100.0, ece.Threshold)
	assert.Equal(t, 150.0, ece.CurrentValue)
	assert.Equal(t, "MONTHLY", ece.PeriodType)
	assert.Equal(t, ActionBlock, ece.Action)
	assert.Equal(t, "sub1", ece.Context.SubscriberID)
}

func TestErrCostLimitExceeded_MessageUsesRuleUnit(t *testing.T) {
	const costMessage = "cost limit exceeded: $150.00 of $100.00 MONTHLY reached (rule 42)"
	cases := []struct {
		name string
		err  ErrCostLimitExceeded
		want string
	}{
		{
			name: "cost rule",
			err:  ErrCostLimitExceeded{RuleID: "42", MetricType: "TOTAL_COST", CurrentValue: 150, Threshold: 100, PeriodType: "MONTHLY"},
			want: costMessage,
		},
		{
			name: "rule without a metric",
			err:  ErrCostLimitExceeded{RuleID: "42", CurrentValue: 150, Threshold: 100, PeriodType: "MONTHLY"},
			want: costMessage,
		},
		{
			name: "token rule with a fractional limit",
			err:  ErrCostLimitExceeded{RuleID: "83302", MetricType: "TOKEN_COUNT", CurrentValue: 90, Threshold: 82.5, PeriodType: "DAILY"},
			want: "usage limit exceeded: 90 of 82.5 tokens DAILY reached (rule 83302)",
		},
		{
			name: "lowercase output token rule without a period",
			err:  ErrCostLimitExceeded{RuleID: "7", MetricType: "output_token_count ", CurrentValue: 1200, Threshold: 1000},
			want: "usage limit exceeded: 1200 of 1000 output tokens limit reached (rule 7)",
		},
		{
			name: "tool cost rule",
			err:  ErrCostLimitExceeded{RuleID: "42", MetricType: "TOOL_COST", CurrentValue: 150, Threshold: 100, PeriodType: "MONTHLY"},
			want: costMessage,
		},
		{
			name: "input token rule",
			err:  ErrCostLimitExceeded{RuleID: "8", MetricType: "INPUT_TOKEN_COUNT", CurrentValue: 30, Threshold: 20, PeriodType: "DAILY"},
			want: "usage limit exceeded: 30 of 20 input tokens DAILY reached (rule 8)",
		},
		{
			name: "cached token rule",
			err:  ErrCostLimitExceeded{RuleID: "8", MetricType: "CACHED_TOKEN_COUNT", CurrentValue: 30, Threshold: 20, PeriodType: "DAILY"},
			want: "usage limit exceeded: 30 of 20 cached tokens DAILY reached (rule 8)",
		},
		{
			name: "error rule",
			err:  ErrCostLimitExceeded{RuleID: "8", MetricType: "ERROR_COUNT", CurrentValue: 30, Threshold: 20, PeriodType: "DAILY"},
			want: "usage limit exceeded: 30 of 20 errors DAILY reached (rule 8)",
		},
		{
			name: "image rule",
			err:  ErrCostLimitExceeded{RuleID: "8", MetricType: "IMAGE_COUNT", CurrentValue: 30, Threshold: 20, PeriodType: "DAILY"},
			want: "usage limit exceeded: 30 of 20 images DAILY reached (rule 8)",
		},
		{
			name: "video rule",
			err:  ErrCostLimitExceeded{RuleID: "8", MetricType: "VIDEO_COUNT", CurrentValue: 30, Threshold: 20, PeriodType: "DAILY"},
			want: "usage limit exceeded: 30 of 20 videos DAILY reached (rule 8)",
		},
		{
			name: "audio rule",
			err:  ErrCostLimitExceeded{RuleID: "8", MetricType: "AUDIO_COUNT", CurrentValue: 30, Threshold: 20, PeriodType: "DAILY"},
			want: "usage limit exceeded: 30 of 20 audio files DAILY reached (rule 8)",
		},
		{
			name: "character rule",
			err:  ErrCostLimitExceeded{RuleID: "8", MetricType: "CHARACTER_COUNT", CurrentValue: 30, Threshold: 20, PeriodType: "DAILY"},
			want: "usage limit exceeded: 30 of 20 characters DAILY reached (rule 8)",
		},
		{
			name: "credits rule",
			err:  ErrCostLimitExceeded{RuleID: "8", MetricType: "CREDITS_CONSUMED", CurrentValue: 30, Threshold: 20, PeriodType: "DAILY"},
			want: "usage limit exceeded: 30 of 20 credits DAILY reached (rule 8)",
		},
		{
			name: "tool call rule",
			err:  ErrCostLimitExceeded{RuleID: "8", MetricType: "TOOL_CALL_COUNT", CurrentValue: 30, Threshold: 20, PeriodType: "DAILY"},
			want: "usage limit exceeded: 30 of 20 tool calls DAILY reached (rule 8)",
		},
		{
			name: "metric without a known unit",
			err:  ErrCostLimitExceeded{RuleID: "9", MetricType: "DURATION_SECONDS", CurrentValue: 3600, Threshold: 1800, PeriodType: "WEEKLY"},
			want: "usage limit exceeded: 3600 of 1800 duration seconds WEEKLY reached (rule 9)",
		},
		{
			name: "cost rule with an unknown limit",
			err:  ErrCostLimitExceeded{RuleID: "42", MetricType: "TOTAL_COST", CurrentValue: 150, ThresholdUnknown: true, PeriodType: "MONTHLY"},
			want: "cost limit exceeded: $150.00 MONTHLY reached (rule 42)",
		},
		{
			name: "token rule with an unknown limit",
			err:  ErrCostLimitExceeded{RuleID: "83302", MetricType: "TOKEN_COUNT", CurrentValue: 90, ThresholdUnknown: true, PeriodType: "DAILY"},
			want: "usage limit exceeded: 90 tokens DAILY reached (rule 83302)",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.err.Error())
		})
	}
}

func TestEvaluate_BlockReportsTheLimitThatAppliesToTheCaller(t *testing.T) {
	payload := func(rule, aliceRow string) string {
		return `{"rules": [{"ruleId": 7, "name": "per-dev", "metricType": "TOTAL_COST", "currentValue": 61,
			"periodType": "MONTHLY", "shadowMode": false, "action": "BLOCK", "groupBy": "SUBSCRIBER", ` + rule + `,
			"groupBreakdown": [{"groupValue": "alice@example.com", "currentValue": 61, "breached": true` + aliceRow + `}]}]}`
	}
	cases := []struct {
		name          string
		rule          string
		aliceRow      string
		wantThreshold float64
		wantUnknown   bool
		wantMessage   string
	}{
		{
			name:          "the caller's own limit on their row, not the rule's threshold",
			rule:          `"threshold": 100, "breached": true`,
			aliceRow:      `, "limit": 25`,
			wantThreshold: 25,
			wantMessage:   "cost limit exceeded: $61.00 of $25.00 MONTHLY reached (rule 7)",
		},
		{
			name:          "a row without a limit keeps the rule's threshold",
			rule:          `"threshold": 100, "breached": true`,
			wantThreshold: 100,
			wantMessage:   "cost limit exceeded: $61.00 of $100.00 MONTHLY reached (rule 7)",
		},
		{
			name:        "an own-numbers budget whose limit is not published reports it unknown, not $0",
			rule:        `"threshold": 0, "breached": false, "ownNumbersOnly": true`,
			wantUnknown: true,
			wantMessage: "cost limit exceeded: $61.00 MONTHLY reached (rule 7)",
		},
		{
			name:          "an own-numbers budget takes the limit published on the caller's row",
			rule:          `"threshold": 0, "breached": false, "ownNumbersOnly": true`,
			aliceRow:      `, "limit": 25`,
			wantThreshold: 25,
			wantMessage:   "cost limit exceeded: $61.00 of $25.00 MONTHLY reached (rule 7)",
		},
		{
			name:          "a published zero limit is a real limit",
			rule:          `"threshold": 100, "breached": true`,
			aliceRow:      `, "limit": 0`,
			wantThreshold: 0,
			wantMessage:   "cost limit exceeded: $61.00 of $0.00 MONTHLY reached (rule 7)",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			set, err := decodeRuleSet([]byte(payload(tc.rule, tc.aliceRow)))
			require.NoError(t, err)
			blockErr := evaluate(set, alice)
			var ece *ErrCostLimitExceeded
			require.True(t, errors.As(blockErr, &ece), "expected ErrCostLimitExceeded, got %T", blockErr)
			assert.Equal(t, tc.wantThreshold, ece.Threshold)
			assert.Equal(t, tc.wantUnknown, ece.ThresholdUnknown)
			assert.Equal(t, tc.wantMessage, ece.Error())
		})
	}
}

func TestEvaluate_OwnNumbersBudgetWithoutBreakdownReportsAnUnknownLimit(t *testing.T) {
	set, err := decodeRuleSet([]byte(`{"rules": [{"ruleId": 8, "metricType": "TOKEN_COUNT", "threshold": 0,
		"currentValue": 90, "periodType": "DAILY", "breached": true, "shadowMode": false, "action": "BLOCK",
		"groupBy": "SUBSCRIBER", "ownNumbersOnly": true}]}`))
	require.NoError(t, err)
	var ece *ErrCostLimitExceeded
	require.True(t, errors.As(evaluate(set, alice), &ece))
	assert.True(t, ece.ThresholdUnknown)
	assert.Equal(t, "usage limit exceeded: 90 tokens DAILY reached (rule 8)", ece.Error())
}

func TestEvaluate_ObservationLogStatesTheLimitThatAppliesToTheCaller(t *testing.T) {
	cases := []struct {
		name     string
		rule     string
		aliceRow string
		want     string
	}{
		{name: "the caller's own limit", rule: `"threshold": 100`, aliceRow: `, "limit": 25`, want: "threshold=25.0000 "},
		{name: "the rule's limit", rule: `"threshold": 100`, want: "threshold=100.0000 "},
		{name: "an unpublished own-numbers limit", rule: `"threshold": 0, "ownNumbersOnly": true`, want: "threshold=unknown "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := recordLogs(t)
			set, err := decodeRuleSet([]byte(`{"rules": [{"ruleId": 7, "metricType": "TOTAL_COST", "currentValue": 61,
				"shadowMode": true, "action": "BLOCK", "breached": true, "groupBy": "SUBSCRIBER", ` + tc.rule + `,
				"groupBreakdown": [{"groupValue": "alice@example.com", "currentValue": 61, "breached": true` + tc.aliceRow + `}]}]}`))
			require.NoError(t, err)
			require.NoError(t, evaluate(set, alice))
			assert.Contains(t, logs.warnings(), tc.want)
		})
	}
}

func TestEvaluate_TokenRuleBlockCarriesMetric(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		want    string
	}{
		{
			name: "pooled token rule",
			payload: `{"rules": [{"ruleId": 83302, "metricType": "TOKEN_COUNT", "threshold": 82.5, "currentValue": 90,
				"periodType": "DAILY", "breached": true, "shadowMode": false, "action": "BLOCK"}]}`,
			want: "usage limit exceeded: 90 of 82.5 tokens DAILY reached (rule 83302)",
		},
		{
			name: "department token budget",
			payload: `{"rules": [{"ruleId": 12, "metricType": "TOKEN_COUNT", "threshold": 500, "currentValue": 512,
				"breached": true, "shadowMode": false, "action": "BLOCK", "groupBy": "DEPARTMENT", "departmentId": 173}],
				"departmentBudgetBlocks": {"alice@example.com": 12},
				"departmentBudgetBlockBalances": {"alice@example.com": 512}}`,
			want: "usage limit exceeded: 512 of 500 tokens limit reached (rule 12)",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			set, err := decodeRuleSet([]byte(tc.payload))
			require.NoError(t, err)
			blockErr := evaluate(set, alice)
			var ece *ErrCostLimitExceeded
			require.True(t, errors.As(blockErr, &ece), "expected ErrCostLimitExceeded, got %T", blockErr)
			assert.Equal(t, "TOKEN_COUNT", ece.MetricType)
			assert.Equal(t, tc.want, blockErr.Error())
		})
	}
}

func TestEvaluate_ShadowModeNeverBlocks(t *testing.T) {
	rules := []Rule{
		{
			RuleID: 1, Name: "shadow", Filters: []Filter{isFilter(DimensionSubscriber, "sub1")},
			Threshold: 100, CurrentValue: 200,
			Action: ActionBlock, Breached: true, ShadowMode: true,
		},
	}
	require.NoError(t, evaluate(rulesOf(rules...), EvalContext{SubscriberID: "sub1"}),
		"shadowMode rules must never throw — even with action=BLOCK and breached=true")
}

func TestEvaluate_WarnOnlyDoesNotBlock(t *testing.T) {
	rules := []Rule{
		{
			RuleID: 1, Filters: []Filter{isFilter(DimensionSubscriber, "sub1")},
			Threshold: 100, CurrentValue: 200,
			Action: ActionWarnOnly, Breached: true,
		},
	}
	require.NoError(t, evaluate(rulesOf(rules...), EvalContext{SubscriberID: "sub1"}))
}

func TestEvaluate_ThrottleDoesNotBlock(t *testing.T) {
	rules := []Rule{
		{
			RuleID: 1, Filters: []Filter{isFilter(DimensionSubscriber, "sub1")},
			Threshold: 100, CurrentValue: 200,
			Action: ActionThrottle, Breached: true,
		},
	}
	require.NoError(t, evaluate(rulesOf(rules...), EvalContext{SubscriberID: "sub1"}))
}

func TestEvaluate_ActionIsNormalizedBeforeComparison(t *testing.T) {
	ruleWith := func(action Action) ruleSet {
		return rulesOf(Rule{
			RuleID: 1, Filters: []Filter{isFilter(DimensionSubscriber, "sub1")},
			Threshold: 100, CurrentValue: 200,
			Action: action, Breached: true,
		})
	}
	caller := EvalContext{SubscriberID: "sub1"}

	for _, action := range []Action{"block", " BLOCK ", "Block"} {
		err := evaluate(ruleWith(action), caller)
		var ece *ErrCostLimitExceeded
		require.True(t, errors.As(err, &ece), "action %q should block, got %v", action, err)
	}
	for _, action := range []Action{"warn_only", " Throttle "} {
		require.NoError(t, evaluate(ruleWith(action), caller), "action %q is observation only", action)
	}
}

func TestEvaluate_UnrecognizedActionDoesNotBlock(t *testing.T) {
	rules := []Rule{
		{
			RuleID: 1, Filters: []Filter{isFilter(DimensionSubscriber, "sub1")},
			Threshold: 100, CurrentValue: 200,
			Action: "PAUSE", Breached: true,
		},
	}
	require.NoError(t, evaluate(rulesOf(rules...), EvalContext{SubscriberID: "sub1"}))
}

func TestEvaluate_NonMatchingSubscriberIsSkipped(t *testing.T) {
	rules := []Rule{
		{
			RuleID: 1, Filters: []Filter{isFilter(DimensionSubscriber, "other")},
			Threshold: 100, CurrentValue: 200,
			Action: ActionBlock, Breached: true,
		},
	}
	require.NoError(t, evaluate(rulesOf(rules...), EvalContext{SubscriberID: "sub1"}))
}

func TestEvaluate_UnfilteredTeamWideRuleBlocksEveryone(t *testing.T) {
	rules := []Rule{
		{RuleID: 1, Threshold: 100, CurrentValue: 200, Action: ActionBlock, Breached: true},
	}
	for _, ec := range []EvalContext{
		{SubscriberEmail: "alice@example.com", Model: "gpt-4.1-nano", Provider: "OPENAI"},
		{SubscriberID: "sub_bob"},
		{},
	} {
		err := evaluate(rulesOf(rules...), ec)
		var ece *ErrCostLimitExceeded
		require.True(t, errors.As(err, &ece), "caller %+v", ec)
		assert.Equal(t, "1", ece.RuleID)
	}
}

func TestEvaluate_PartialScopeMatchesAnyWithinDimension(t *testing.T) {
	rules := []Rule{
		{
			RuleID: 1, Filters: []Filter{isFilter(DimensionModel, "gpt-4o-mini")},
			Threshold: 100, CurrentValue: 200,
			Action: ActionBlock, Breached: true,
		},
	}
	err := evaluate(rulesOf(rules...), EvalContext{SubscriberID: "any-sub", Model: "gpt-4o-mini", Provider: "OPENAI"})
	require.Error(t, err)
	var ece *ErrCostLimitExceeded
	require.True(t, errors.As(err, &ece))
}

func TestEvaluate_FirstMatchingBlockWins(t *testing.T) {
	rules := []Rule{
		{RuleID: 1, Filters: []Filter{isFilter(DimensionSubscriber, "sub1")}, Threshold: 100, CurrentValue: 200,
			Action: ActionBlock, Breached: true, Name: "first"},
		{RuleID: 2, Filters: []Filter{isFilter(DimensionSubscriber, "sub1")}, Threshold: 50, CurrentValue: 150,
			Action: ActionBlock, Breached: true, Name: "second"},
	}
	err := evaluate(rulesOf(rules...), EvalContext{SubscriberID: "sub1"})
	var ece *ErrCostLimitExceeded
	require.True(t, errors.As(err, &ece))
	assert.Equal(t, "1", ece.RuleID, "first matching rule should win")
}

const observationOnlyBreachLog = "cost limit rule breached (observation only)"

func watchedRule(attributes string, breached bool) string {
	return fmt.Sprintf(`{"ruleId": 123456, "name": "watch", "threshold": 10, "currentValue": 25, "breached": %t, %s}`, breached, attributes)
}

func TestEvaluate_ObservationOnlyBreachIsLoggedOncePerRulePerPayload(t *testing.T) {
	inEnvelope := func(rule string) string { return `{"rules": [` + rule + `]}` }
	inArray := func(rule string) string { return `[` + rule + `]` }
	cases := []struct {
		name       string
		attributes string
		wrap       func(string) string
		marker     string
	}{
		{"shadow mode BLOCK rule in an envelope", `"shadowMode": true, "action": "BLOCK"`, inEnvelope, observationOnlyBreachLog},
		{"WARN_ONLY rule in an envelope", `"shadowMode": false, "action": "WARN_ONLY"`, inEnvelope, observationOnlyBreachLog},
		{"THROTTLE rule in a bare array", `"shadowMode": false, "action": "THROTTLE"`, inArray, observationOnlyBreachLog},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := recordLogs(t)
			decode := func(breached bool) ruleSet {
				set, err := decodeRuleSet([]byte(tc.wrap(watchedRule(tc.attributes, breached))))
				require.NoError(t, err)
				return set
			}
			lines := func() int { return strings.Count(logs.warnings(), tc.marker) }

			breached := decode(true)
			for i := 0; i < 10000; i++ {
				require.NoError(t, evaluate(breached, alice))
			}
			assert.Equal(t, 1, lines(), "repeated calls on one payload log the breach once")
			assert.Contains(t, logs.warnings(), "rule=123456 ")
			assert.Contains(t, logs.warnings(), "threshold=10.0000 currentValue=25.0000")

			require.NoError(t, evaluate(decode(true), alice))
			assert.Equal(t, 2, lines(), "a refreshed payload still over its limit logs again")

			require.NoError(t, evaluate(decode(false), alice))
			assert.Equal(t, 2, lines(), "a payload under its limit logs nothing")

			require.NoError(t, evaluate(decode(true), alice))
			assert.Equal(t, 3, lines(), "a payload over its limit again logs again")
		})
	}
	t.Run("concurrent calls on one payload", func(t *testing.T) {
		logs := recordLogs(t)
		set, err := decodeRuleSet([]byte(inEnvelope(watchedRule(`"shadowMode": true, "action": "BLOCK"`, true))))
		require.NoError(t, err)
		var callers sync.WaitGroup
		for g := 0; g < 50; g++ {
			callers.Add(1)
			go func() {
				defer callers.Done()
				for i := 0; i < 200; i++ {
					assert.NoError(t, evaluate(set, alice))
				}
			}()
		}
		callers.Wait()
		assert.Equal(t, 1, strings.Count(logs.warnings(), observationOnlyBreachLog))
	})
	t.Run("a rule set built without a warning record logs every breach", func(t *testing.T) {
		logs := recordLogs(t)
		set := ruleSet{rules: []Rule{{RuleID: 123456, Threshold: 10, CurrentValue: 25, Breached: true, ShadowMode: true, Action: ActionBlock}}}
		require.NotPanics(t, func() {
			require.NoError(t, evaluate(set, alice))
			require.NoError(t, evaluate(set, alice))
		})
		assert.Equal(t, 2, strings.Count(logs.warnings(), observationOnlyBreachLog))
	})
}

func BenchmarkEvaluate_BreachedObservationOnlyRule(b *testing.B) {
	recordLogs(b)
	set, err := decodeRuleSet([]byte(`{"rules": [` + watchedRule(`"shadowMode": true, "action": "BLOCK"`, true) + `]}`))
	require.NoError(b, err)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = evaluate(set, alice)
	}
}

func rulesOf(rules ...Rule) ruleSet {
	return ruleSet{rules: rules, warned: &sync.Map{}}
}
