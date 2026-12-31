package enforcement

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/revenium/revenium-go-sdk/core/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	skippedTeamID        = "skipped-team"
	uncheckedLimitMarker = "enforcement: this SDK version cannot fully apply a cost limit entry because "
	adviceTail           = ". Check for a newer SDK version: "

	sentenceUnreadable    = uncheckedLimitMarker + "it cannot be read" + adviceTail
	sentenceUnknownAction = uncheckedLimitMarker + "its action is not recognized" + adviceTail
	sentenceBlankAction   = uncheckedLimitMarker + "it has no action" + adviceTail
	sentenceUnknownFilter = uncheckedLimitMarker + "this SDK cannot check one of its filters" + adviceTail

	unreadableLimit     = `{"ruleId": 5, "name": "bad", "threshold": "lots", "action": "BLOCK", "breached": true}`
	departmentLimit     = `{"ruleId": 13, "name": "dept", "threshold": 500, "currentValue": 512, "action": "BLOCK", "breached": true, "groupBy": "DEPARTMENT", "departmentId": 174}`
	unreadableDeptLimit = `{"ruleId": 12, "name": "dept-bad", "threshold": "lots", "action": "BLOCK", "breached": true, "groupBy": "DEPARTMENT", "departmentId": 173}`

	deptLimitWithoutFlag = `{"ruleId": 12, "name": "dept-bad", "threshold": 500, "action": "BLOCK", "groupBy": "DEPARTMENT", "departmentId": 173}`
	limitWithoutID       = `{"name": "no-id", "threshold": 10, "action": "BLOCK", "breached": false}`
)

var gpt5Call = EvalContext{SubscriberEmail: "alice@example.com", Model: "gpt-5", Provider: "OPENAI"}

type ruleFeed struct {
	poller *poller
	serve  func(body string)
}

func newRuleFeed(t *testing.T) ruleFeed {
	t.Helper()
	server := testutil.NewMockRulesServer()
	t.Cleanup(server.Close)
	return ruleFeed{
		poller: newPoller(engineKey{baseURL: server.URL(), apiKey: "hak_test", teamID: skippedTeamID}),
		serve:  func(body string) { server.SetPayload(skippedTeamID, body) },
	}
}

type switchableAnswer struct {
	status int
	body   string
}

func newSwitchableFeed(t *testing.T) (ruleFeed, func()) {
	t.Helper()
	var answer atomic.Pointer[switchableAnswer]
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		current := answer.Load()
		w.WriteHeader(current.status)
		_, _ = w.Write([]byte(current.body))
	}))
	t.Cleanup(server.Close)
	feed := ruleFeed{
		poller: newPoller(engineKey{baseURL: server.URL, apiKey: "hak_test", teamID: skippedTeamID}),
		serve:  func(body string) { answer.Store(&switchableAnswer{status: http.StatusOK, body: body}) },
	}
	serveNoContent := func() {
		answer.Store(&switchableAnswer{status: http.StatusNoContent})
		feed.poller.refresh(context.Background(), "rule fetch failed")
	}
	return feed, serveNoContent
}

func (f ruleFeed) load(body string) {
	f.serve(body)
	f.poller.refresh(context.Background(), "rule fetch failed")
}

func (f ruleFeed) decide(call EvalContext) error {
	return evaluate(f.poller.cache.snapshot(), call)
}

func listing(limits ...string) string {
	return `{"rules": [` + strings.Join(limits, ",") + `]}`
}

func blockingDepartment(ruleID int, limits ...string) string {
	return fmt.Sprintf(`{"rules": [%s], "departmentBudgetBlocks": {"alice@example.com": %d}}`, strings.Join(limits, ","), ruleID)
}

func assertRefusedBy(t *testing.T, err error, ruleID string) {
	t.Helper()
	var refusal *ErrCostLimitExceeded
	require.True(t, errors.As(err, &refusal), "expected a refusal by rule %s, got %v", ruleID, err)
	assert.Equal(t, ruleID, refusal.RuleID)
}

func lineCount(log string) int {
	if log == "" {
		return 0
	}
	return len(strings.Split(log, "\n"))
}

func TestRefresh_SkipsAnUnreadableLimitAndEnforcesTheRest(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		named    string
		badValue string
	}{
		{"threshold is not an amount", listing(unreadableLimit, breachedModelRule), `rule=5 name="bad"`, "lots"},
		{"id is not a number", listing(`{"ruleId": "abc", "name": "bad", "action": "BLOCK", "breached": true}`, breachedModelRule), `rule=unknown name="bad"`, "abc"},
		{"a filter value is a number", listing(`{"ruleId": 5, "name": "bad", "action": "BLOCK", "breached": true, "filters": [{"dimension": "MODEL", "operator": "IS", "value": 987654}]}`, breachedModelRule), `rule=5 name="bad"`, "987654"},
		{"one person has a bad balance", listing(`{"ruleId": 5, "name": "bad", "action": "BLOCK", "breached": true, "groupBy": "SUBSCRIBER", "groupBreakdown": [{"groupValue": "alice@example.com", "currentValue": "oops", "breached": true}]}`, breachedModelRule), `rule=5 name="bad"`, "oops"},
		{"an entry is a string", listing(`"stray-entry"`, breachedModelRule), `rule=unknown name=""`, "stray-entry"},
		{"an entry is null", listing(`null`, breachedModelRule), `rule=unknown name=""`, ""},
		{"a bare array reply", `[` + unreadableLimit + `,` + breachedModelRule + `]`, `rule=5 name="bad"`, "lots"},
		{"threshold is an empty text", listing(`{"ruleId": 5, "name": "bad", "threshold": "", "action": "BLOCK", "breached": true}`, breachedModelRule), `rule=5 name="bad"`, ""},
		{"threshold is not a number", listing(`{"ruleId": 5, "name": "bad", "threshold": "NaN", "action": "BLOCK", "breached": true}`, breachedModelRule), `rule=5 name="bad"`, "NaN"},
		{"threshold is infinite", listing(`{"ruleId": 5, "name": "bad", "threshold": "Infinity", "action": "BLOCK", "breached": true}`, breachedModelRule), `rule=5 name="bad"`, "Infinity"},
		{"current value is an empty text", listing(`{"ruleId": 5, "name": "bad", "currentValue": "", "action": "BLOCK", "breached": true}`, breachedModelRule), `rule=5 name="bad"`, ""},
		{"one person's balance is not a number", listing(`{"ruleId": 5, "name": "bad", "action": "BLOCK", "breached": true, "groupBy": "SUBSCRIBER", "groupBreakdown": [{"groupValue": "alice@example.com", "currentValue": "NaN", "breached": true}]}`, breachedModelRule), `rule=5 name="bad"`, "NaN"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := recordLogs(t)
			feed := newRuleFeed(t)

			feed.load(tc.body)

			assertRefusedBy(t, feed.decide(gpt5Call), "2")
			assert.Equal(t, 1, lineCount(logs.warnings()))
			assert.Contains(t, logs.warnings(), sentenceUnreadable)
			assert.Contains(t, logs.warnings(), tc.named)
			assert.Empty(t, logs.errors())
			if tc.badValue != "" {
				assert.NotContains(t, logs.warnings(), tc.badValue)
			}
		})
	}
}

func TestRefresh_WarnsOnceWhileALimitStaysUnreadable(t *testing.T) {
	logs := recordLogs(t)
	feed, serveNoContent := newSwitchableFeed(t)
	warnings := func() int { return strings.Count(logs.warnings(), uncheckedLimitMarker) }

	for _, body := range []string{listing(unreadableLimit), `null`, listing(unreadableLimit), listing(unreadableLimit)} {
		feed.load(body)
	}
	assert.Equal(t, 1, warnings(), "a failed refresh does not start the record over")

	feed.load(listing(breachedModelRule))
	feed.load(listing(unreadableLimit))
	assert.Equal(t, 2, warnings(), "a limit that was readable in between warns again")

	serveNoContent()
	feed.load(listing(unreadableLimit))
	assert.Equal(t, 3, warnings(), "a limit that was removed in between warns again")
}

func TestRefresh_KeepsLoadedLimitsWhenTheAnswerHoldsNoList(t *testing.T) {
	cases := []struct{ name, body string }{
		{"null", `null`},
		{"an empty object", `{}`},
		{"a null list", `{"rules": null}`},
		{"a string", `"text"`},
		{"an empty body", ``},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := recordLogs(t)
			feed := newRuleFeed(t)
			feed.load(listing(breachedModelRule))

			feed.load(tc.body)

			assertRefusedBy(t, feed.decide(gpt5Call), "2")
			assert.Equal(t, 1, lineCount(logs.errors()))
		})
	}
}

func TestRefresh_ASkippedLimitNamedByADepartmentVerdictNeverRefuses(t *testing.T) {
	cases := []struct {
		name      string
		body      string
		refusedBy string
	}{
		{"the block slot names a skipped limit", blockingDepartment(12, unreadableDeptLimit), ""},
		{
			"a skipped candidate is followed by a readable one",
			fmt.Sprintf(`{"rules": [%s, %s], "departmentBudgetCandidates": {"alice@example.com": [{"ruleId": 12, "tier": "BLOCK"}, {"ruleId": 13, "tier": "BLOCK"}]}}`,
				unreadableDeptLimit, departmentLimit),
			"13",
		},
		{"the skipped limit has an unreadable id", blockingDepartment(12, `{"ruleId": "abc", "name": "dept-bad"}`), ""},
		{"an absent limit beside a skipped one with a known id", blockingDepartment(99, unreadableDeptLimit), "99"},
		{"an absent limit beside a null entry", blockingDepartment(99, `null`), "99"},
		{"the block slot names a limit without its flag", blockingDepartment(12, deptLimitWithoutFlag), ""},
		{"an absent limit beside a limit without its id", blockingDepartment(99, limitWithoutID), ""},
		{
			"an absent candidate is passed over beside a limit without its id",
			fmt.Sprintf(`{"rules": [%s, %s], "departmentBudgetCandidates": {"alice@example.com": [{"ruleId": 99, "tier": "WARN"}, {"ruleId": 13, "tier": "BLOCK"}]}}`,
				limitWithoutID, departmentLimit),
			"13",
		},
		{
			"a candidate without its flag is passed over for an absent one",
			fmt.Sprintf(`{"rules": [%s], "departmentBudgetCandidates": {"alice@example.com": [{"ruleId": 12, "tier": "WARN"}, {"ruleId": 99, "tier": "BLOCK"}]}}`,
				deptLimitWithoutFlag),
			"99",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recordLogs(t)
			feed := newRuleFeed(t)

			feed.load(tc.body)

			if tc.refusedBy == "" {
				assert.NoError(t, feed.decide(alice))
				return
			}
			assertRefusedBy(t, feed.decide(alice), tc.refusedBy)
		})
	}
}

func TestRefresh_WarnsOnceAboutALimitWithAnUnknownActionOrFilter(t *testing.T) {
	const unknownFilter = `"filters": [{"dimension": "REGION", "operator": "IS", "value": "eu"}]`
	cases := []struct {
		name     string
		body     string
		sentence string
	}{
		{"unknown action", listing(watchedRule(`"action": "PAUSE"`, false)), sentenceUnknownAction},
		{"blank action", listing(watchedRule(`"action": ""`, false)), sentenceBlankAction},
		{"missing action", listing(watchedRule(`"shadowMode": false`, false)), sentenceBlankAction},
		{"unknown filter", listing(watchedRule(`"action": "BLOCK", `+unknownFilter, false)), sentenceUnknownFilter},
		{"unknown action and filter", listing(watchedRule(`"action": "PAUSE", `+unknownFilter, false)), sentenceUnknownAction},
		{"department limit over with an unknown action", blockingDepartment(123456, watchedRule(`"action": "PAUSE", "departmentId": 173`, true)), sentenceUnknownAction},
		{"own-numbers limit over with a blank action", listing(watchedRule(`"action": "", "ownNumbersOnly": true`, true)), sentenceBlankAction},
		{"own-numbers limit with an unknown filter", listing(watchedRule(`"action": "BLOCK", "ownNumbersOnly": true, `+unknownFilter, false)), sentenceUnknownFilter},
		{"department limit with an unknown filter", listing(watchedRule(`"action": "BLOCK", "departmentId": 173, `+unknownFilter, false)), ""},
		{"department limit with a blank action", listing(watchedRule(`"action": "", "departmentId": 173`, false)), ""},
		{"shadow limit with an unknown action", listing(watchedRule(`"action": "PAUSE", "shadowMode": true`, false)), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := recordLogs(t)
			feed := newRuleFeed(t)

			for refresh := 0; refresh < 2; refresh++ {
				feed.load(tc.body)
				assert.NoError(t, feed.decide(alice))
			}

			if tc.sentence == "" {
				assert.Empty(t, logs.warnings())
				return
			}
			assert.Equal(t, 1, lineCount(logs.warnings()))
			assert.Contains(t, logs.warnings(), tc.sentence)
			assert.Contains(t, logs.warnings(), `rule=123456 name="watch"`)
		})
	}
}

func TestRefresh_AWarnedLimitNamedByTheReplyRefusesUnlessItsActionIsUnknown(t *testing.T) {
	namings := []struct{ name, field string }{
		{"department map", `"departmentBudgetBlocks": {"alice@example.com": 123456}`},
		{"candidate list", `"departmentBudgetCandidates": {"alice@example.com": [{"ruleId": 123456, "tier": "BLOCK"}]}`},
	}
	forms := []struct {
		name       string
		attributes string
		sentence   string
		refused    bool
	}{
		{"blank action", `"action": ""`, sentenceBlankAction, true},
		{"missing action", `"shadowMode": false`, sentenceBlankAction, true},
		{"unknown dimension", `"action": "BLOCK", "filters": [{"dimension": "REGION", "operator": "IS", "value": "eu"}]`, sentenceUnknownFilter, true},
		{"unknown operator", `"action": "BLOCK", "filters": [{"dimension": "MODEL", "operator": "MATCHES", "value": "gpt"}]`, sentenceUnknownFilter, true},
		{"unknown action", `"action": "PAUSE"`, sentenceUnknownAction, false},
	}
	for _, naming := range namings {
		for _, form := range forms {
			t.Run(naming.name+" with "+form.name, func(t *testing.T) {
				logs := recordLogs(t)
				feed := newRuleFeed(t)

				feed.load(fmt.Sprintf(`{"rules": [%s], %s}`, watchedRule(form.attributes, false), naming.field))

				assert.Contains(t, logs.warnings(), form.sentence)
				if !form.refused {
					assert.NoError(t, feed.decide(alice))
					return
				}
				assertRefusedBy(t, feed.decide(alice), "123456")
			})
		}
	}
}

func TestRefresh_AnUnreadableLimitStopsApplyingAtThatRefresh(t *testing.T) {
	modelLimit := func(name, threshold string, breached bool) string {
		return fmt.Sprintf(`{"ruleId": 5, "name": %s, "threshold": %s, "action": "BLOCK", "breached": %t,
			"filters": [{"dimension": "MODEL", "operator": "IS", "value": "gpt-5"}]}`, name, threshold, breached)
	}
	perPerson := func(bobBalance string) string {
		return fmt.Sprintf(`{"ruleId": 7, "name": "per-dev", "threshold": 50, "action": "BLOCK", "breached": true,
			"groupBy": "SUBSCRIBER", "groupBreakdown": [
				{"groupValue": "alice@example.com", "currentValue": 61, "breached": true},
				{"groupValue": "bob@example.com", "currentValue": %s, "breached": false}]}`, bobBalance)
	}
	readable := modelLimit(`"cap"`, `10`, true)
	cases := []struct{ name, before, after string }{
		{"a loaded limit turns unreadable", listing(readable), listing(modelLimit(`"cap"`, `"lots"`, true))},
		{"a readable neighbour is raised in the same reply", listing(breachedModelRule), listing(unreadableLimit, strings.Replace(breachedModelRule, `"breached": true`, `"breached": false`, 1))},
		{"one person's row is bad", listing(perPerson(`3`)), listing(perPerson(`"oops"`))},
		{"only the name is bad", listing(readable), listing(modelLimit(`7`, `10`, true))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recordLogs(t)
			feed := newRuleFeed(t)
			feed.load(tc.before)
			require.Error(t, feed.decide(gpt5Call))

			feed.load(tc.after)

			assert.NoError(t, feed.decide(gpt5Call))
		})
	}
}

func TestRefresh_LoadedLimitsStopWhenNoLimitInTheListCanBeRead(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		warnings int
	}{
		{"two unreadable limits", listing(unreadableLimit, unreadableDeptLimit), 2},
		{"a bare array of strings", `["a"]`, 1},
		{"a list of numbers", `{"rules": [1]}`, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := recordLogs(t)
			feed := newRuleFeed(t)
			feed.load(listing(breachedModelRule))

			feed.load(tc.body)

			assert.NoError(t, feed.decide(gpt5Call))
			assert.Empty(t, logs.errors())
			assert.Equal(t, tc.warnings, strings.Count(logs.warnings(), uncheckedLimitMarker))
			assert.NotContains(t, logs.warnings(), "still apply")
		})
	}
}

func TestRefresh_ARepeatedListNeverKeepsAnEarlierLimit(t *testing.T) {
	cases := []struct{ name, later string }{
		{"an unreadable entry", unreadableLimit},
		{"null", `null`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := recordLogs(t)
			feed := newRuleFeed(t)

			feed.load(fmt.Sprintf(`{"rules": [%s], "rules": [%s]}`, breachedModelRule, tc.later))

			assert.NoError(t, feed.decide(gpt5Call))
			assert.Equal(t, 1, strings.Count(logs.warnings(), uncheckedLimitMarker))
		})
	}
}

func TestRefresh_ARenamedUnreadableLimitDoesNotWarnAgain(t *testing.T) {
	logs := recordLogs(t)
	feed := newRuleFeed(t)

	feed.load(listing(unreadableLimit))
	feed.load(listing(strings.Replace(unreadableLimit, `"name": "bad"`, `"name": "renamed"`, 1)))

	assert.Equal(t, 1, strings.Count(logs.warnings(), uncheckedLimitMarker))
}

func TestRefresh_AReadableEntryDecidesAnIDThatIsAlsoUnreadable(t *testing.T) {
	logs := recordLogs(t)
	feed := newRuleFeed(t)
	unreadableTwin := strings.Replace(departmentLimit, `"threshold": 500`, `"threshold": "lots"`, 1)

	feed.load(blockingDepartment(13, unreadableTwin, departmentLimit))

	assertRefusedBy(t, feed.decide(alice), "13")
	assert.Contains(t, logs.warnings(), sentenceUnreadable)
}

func TestRefresh_AnEmptyListClearsLoadedLimits(t *testing.T) {
	for _, body := range []string{`[]`, `{"rules": []}`} {
		t.Run(body, func(t *testing.T) {
			logs := recordLogs(t)
			feed := newRuleFeed(t)
			feed.load(listing(breachedModelRule))

			feed.load(body)

			assert.NoError(t, feed.decide(gpt5Call))
			assert.Empty(t, logs.errors())
		})
	}
}

func TestRefresh_ADepartmentMapOfTheWrongTypeKeepsLoadedLimits(t *testing.T) {
	logs := recordLogs(t)
	feed := newRuleFeed(t)
	feed.load(blockingDepartment(13, departmentLimit))

	feed.load(`{"rules": [], "departmentBudgetBlocks": []}`)

	assertRefusedBy(t, feed.decide(alice), "13")
	assert.Equal(t, 1, lineCount(logs.errors()))
}

func TestRefresh_ALimitWithAnUnknownPeriodStillBlocks(t *testing.T) {
	logs := recordLogs(t)
	feed := newRuleFeed(t)

	feed.load(listing(watchedRule(`"action": "BLOCK", "periodType": "FORTNIGHTLY"`, true)))

	assertRefusedBy(t, feed.decide(alice), "123456")
	assert.Empty(t, logs.warnings())
}

func TestRefresh_SkipsALimitWithoutItsIDOrFlag(t *testing.T) {
	cases := []struct{ name, limit, named string }{
		{"the id is missing", `{"name": "bad", "threshold": 10, "action": "BLOCK", "breached": true}`, `rule=unknown name="bad"`},
		{"the id is null", `{"ruleId": null, "name": "bad", "threshold": 10, "action": "BLOCK", "breached": true}`, `rule=unknown name="bad"`},
		{"the flag is missing", `{"ruleId": 5, "name": "bad", "threshold": 10, "action": "BLOCK"}`, `rule=5 name="bad"`},
		{"the flag is null", `{"ruleId": 5, "name": "bad", "threshold": 10, "action": "BLOCK", "breached": null}`, `rule=5 name="bad"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := recordLogs(t)
			feed := newRuleFeed(t)

			for refresh := 0; refresh < 2; refresh++ {
				feed.load(listing(tc.limit, breachedModelRule))
				assertRefusedBy(t, feed.decide(gpt5Call), "2")
			}

			assert.Equal(t, 1, lineCount(logs.warnings()))
			assert.Contains(t, logs.warnings(), sentenceUnreadable)
			assert.Contains(t, logs.warnings(), tc.named)
			assert.Empty(t, logs.errors())
		})
	}
}

func TestRefresh_WarnsAgainWhenALimitLosesItsFlagAgain(t *testing.T) {
	logs := recordLogs(t)
	feed := newRuleFeed(t)
	warnings := func() int { return strings.Count(logs.warnings(), uncheckedLimitMarker) }
	withoutFlag := listing(`{"ruleId": 5, "name": "bad", "threshold": 10, "action": "BLOCK"}`)
	withFlag := listing(`{"ruleId": 5, "name": "bad", "threshold": 10, "action": "BLOCK", "breached": false}`)

	feed.load(withoutFlag)
	feed.load(withoutFlag)
	assert.Equal(t, 1, warnings())

	feed.load(withFlag)
	feed.load(withoutFlag)
	assert.Equal(t, 2, warnings())
}

func TestRefresh_FieldsStillReadAsBefore(t *testing.T) {
	limit := func(fields string) string {
		return listing(`{"name": "cap", "action": "BLOCK", ` + fields + `}`)
	}
	perPerson := func(row string) string {
		return limit(`"ruleId": 7, "threshold": 50, "breached": true, "groupBy": "SUBSCRIBER", "groupBreakdown": [` + row + `]`)
	}
	cases := []struct {
		name         string
		body         string
		refusedBy    string
		threshold    float64
		currentValue float64
		warnings     int
	}{
		{"threshold is missing", limit(`"ruleId": 5, "currentValue": 120, "breached": true`), "5", 0, 120, 0},
		{"threshold is null", limit(`"ruleId": 5, "threshold": null, "currentValue": 120, "breached": true`), "5", 0, 120, 0},
		{"current value is missing", limit(`"ruleId": 5, "threshold": 100, "breached": true`), "5", 100, 0, 0},
		{"current value is null", limit(`"ruleId": 5, "threshold": 100, "currentValue": null, "breached": true`), "5", 100, 0, 0},
		{"a person's current value is missing", perPerson(`{"groupValue": "alice@example.com", "breached": true}`), "7", 50, 0, 0},
		{"a person's current value is null", perPerson(`{"groupValue": "alice@example.com", "currentValue": null, "breached": true}`), "7", 50, 0, 0},
		{"a row has no person", perPerson(`{"currentValue": 61, "breached": true}`), "", 0, 0, 0},
		{"a row has no flag", perPerson(`{"groupValue": "alice@example.com", "currentValue": 61}`), "", 0, 0, 0},
		{"a row's flag is null", perPerson(`{"groupValue": "alice@example.com", "currentValue": 61, "breached": null}`), "", 0, 0, 0},
		{"the id is text", limit(`"ruleId": "5", "threshold": 10, "breached": true`), "", 0, 0, 1},
		{"the flag is text", limit(`"ruleId": 5, "threshold": 10, "breached": "true"`), "", 0, 0, 1},
		{"the id is zero", limit(`"ruleId": 0, "threshold": 10, "currentValue": 25, "breached": true`), "0", 10, 25, 0},
		{"the id is negative", limit(`"ruleId": -3, "threshold": 10, "currentValue": 25, "breached": true`), "-3", 10, 25, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := recordLogs(t)
			feed := newRuleFeed(t)

			feed.load(tc.body)
			err := feed.decide(gpt5Call)

			assert.Equal(t, tc.warnings, lineCount(logs.warnings()))
			if tc.refusedBy == "" {
				assert.NoError(t, err)
				return
			}
			var refusal *ErrCostLimitExceeded
			require.ErrorAs(t, err, &refusal)
			assert.Equal(t, tc.refusedBy, refusal.RuleID)
			assert.Equal(t, tc.threshold, refusal.Threshold)
			assert.Equal(t, tc.currentValue, refusal.CurrentValue)
		})
	}
}

func TestRefresh_TheUncheckedLimitWarningCarriesNoEmail(t *testing.T) {
	logs := recordLogs(t)
	feed := newRuleFeed(t)

	feed.load(listing(`{"ruleId": 5, "name": "cap for dana@example.com", "threshold": "lots"}`, `"erin@example.com"`))

	assert.Contains(t, logs.warnings(), `rule=5 name="(withheld)"`)
	assert.Equal(t, 2, strings.Count(logs.warnings(), uncheckedLimitMarker))
	assert.NotContains(t, logs.warnings(), "@")
}

func TestRefresh_AnObservationOnlyLimitWithAnUnknownFilterIsNotReportedUnchecked(t *testing.T) {
	namings := []struct {
		name             string
		field            string
		observationLines int
	}{
		{"not named", `"departmentBudgetBlocks": {}`, 0},
		{"named by the department map", `"departmentBudgetBlocks": {"alice@example.com": 123456}`, 1},
		{"named by the candidate list", `"departmentBudgetCandidates": {"alice@example.com": [{"ruleId": 123456, "tier": "BLOCK"}]}`, 1},
	}
	kinds := []struct{ name, attributes string }{
		{"shadow", `"action": "BLOCK", "shadowMode": true`},
		{"warn only", `"action": "WARN_ONLY"`},
		{"throttle", `"action": "THROTTLE"`},
	}
	filters := []struct{ name, filter string }{
		{"unknown dimension", `"filters": [{"dimension": "REGION", "operator": "IS", "value": "eu"}]`},
		{"unknown operator", `"filters": [{"dimension": "MODEL", "operator": "MATCHES", "value": "gpt"}]`},
	}
	for _, naming := range namings {
		for _, kind := range kinds {
			for _, filter := range filters {
				t.Run(naming.name+", "+kind.name+" with "+filter.name, func(t *testing.T) {
					logs := recordLogs(t)
					feed := newRuleFeed(t)

					feed.load(fmt.Sprintf(`{"rules": [%s], %s}`, watchedRule(kind.attributes+", "+filter.filter, true), naming.field))

					assert.NoError(t, feed.decide(alice))
					assert.NoError(t, feed.decide(alice))
					assert.NotContains(t, logs.warnings(), uncheckedLimitMarker)
					assert.Equal(t, naming.observationLines, strings.Count(logs.warnings(), "(observation only)"))
				})
			}
		}
	}
}

func TestRefresh_ABlockingLimitWithAnUnknownFilterIsStillReportedUnchecked(t *testing.T) {
	logs := recordLogs(t)
	feed := newRuleFeed(t)

	feed.load(listing(watchedRule(`"action": "BLOCK", "filters": [{"dimension": "REGION", "operator": "IS", "value": "eu"}]`, true)))

	assert.NoError(t, feed.decide(alice))
	assert.Contains(t, logs.warnings(), sentenceUnknownFilter)
}

func TestRefresh_ADepartmentFilterWithoutADepartmentIDIsReportedOnceAndRefusesNothing(t *testing.T) {
	for _, dimension := range []Dimension{DimensionDepartment, DimensionOrgUnit} {
		t.Run(string(dimension), func(t *testing.T) {
			logs := recordLogs(t)
			feed := newRuleFeed(t)
			filter := fmt.Sprintf(`"filters": [{"dimension": %q, "operator": "IS", "value": "173"}]`, dimension)

			for refresh := 0; refresh < 2; refresh++ {
				feed.load(listing(watchedRule(`"action": "BLOCK", `+filter, true)))
				assert.NoError(t, feed.decide(alice))
			}

			assert.Equal(t, 1, lineCount(logs.warnings()))
			assert.Contains(t, logs.warnings(), sentenceUnknownFilter)
		})
	}
}

func TestRefresh_AmountsSentAsTextApplyLikeNumbers(t *testing.T) {
	plain := func(ruleID int, model, threshold, currentValue string) string {
		return fmt.Sprintf(`{"ruleId": %d, "name": "cap", "periodType": "MONTHLY", "threshold": %s, "currentValue": %s,
			"action": "BLOCK", "breached": true, "filters": [{"dimension": "MODEL", "operator": "IS", "value": %q}]}`,
			ruleID, threshold, currentValue, model)
	}
	perPerson := func(threshold, currentValue string) string {
		return fmt.Sprintf(`{"ruleId": 7, "name": "per-dev", "periodType": "MONTHLY", "threshold": %s, "action": "BLOCK",
			"breached": true, "groupBy": "SUBSCRIBER",
			"groupBreakdown": [{"groupValue": "alice@example.com", "currentValue": %s, "breached": true}]}`,
			threshold, currentValue)
	}
	type expected struct {
		model, ruleID, ruleName string
		threshold, currentValue float64
		message                 string
	}
	capRefusal := expected{"gpt-5", "5", "cap", 100, 120, "cost limit exceeded: $120.00 of $100.00 MONTHLY reached (rule 5)"}
	cases := []struct {
		name     string
		numbers  string
		texts    string
		refusals []expected
	}{
		{
			"a plain limit",
			listing(plain(5, "gpt-5", `100`, `120`)),
			listing(plain(5, "gpt-5", `"100"`, `"120"`)),
			[]expected{capRefusal},
		},
		{
			"a balance in the caller's row",
			listing(perPerson(`50`, `61`)),
			listing(perPerson(`50`, `"61"`)),
			[]expected{{"gpt-5", "7", "per-dev", 50, 61, "cost limit exceeded: $61.00 of $50.00 MONTHLY reached (rule 7)"}},
		},
		{
			"every limit in the reply",
			listing(plain(5, "gpt-5", `100`, `120`), plain(6, "gpt-4.1", `10`, `11.5`), plain(8, "o3", `1`, `2`)),
			listing(plain(5, "gpt-5", `"100"`, `"120"`), plain(6, "gpt-4.1", `"10.00"`, `"11.5"`), plain(8, "o3", `"1"`, `"2"`)),
			[]expected{
				capRefusal,
				{"gpt-4.1", "6", "cap", 10, 11.5, "cost limit exceeded: $11.50 of $10.00 MONTHLY reached (rule 6)"},
				{"o3", "8", "cap", 1, 2, "cost limit exceeded: $2.00 of $1.00 MONTHLY reached (rule 8)"},
			},
		},
		{
			"a bare array reply",
			`[` + plain(5, "gpt-5", `100`, `120`) + `]`,
			`[` + plain(5, "gpt-5", `"100"`, `"120"`) + `]`,
			[]expected{capRefusal},
		},
	}
	for _, tc := range cases {
		for form, body := range map[string]string{"numbers": tc.numbers, "text": tc.texts} {
			t.Run(tc.name+" as "+form, func(t *testing.T) {
				logs := recordLogs(t)
				feed := newRuleFeed(t)

				feed.load(body)

				for _, want := range tc.refusals {
					call := gpt5Call
					call.Model = want.model
					var refusal *ErrCostLimitExceeded
					require.ErrorAs(t, feed.decide(call), &refusal)
					assert.Equal(t, want.ruleID, refusal.RuleID)
					assert.Equal(t, want.ruleName, refusal.RuleName)
					assert.Equal(t, want.threshold, refusal.Threshold)
					assert.Equal(t, want.currentValue, refusal.CurrentValue)
					assert.Equal(t, "MONTHLY", refusal.PeriodType)
					assert.Equal(t, ActionBlock, refusal.Action)
					assert.EqualError(t, refusal, want.message)
				}
				assert.Empty(t, logs.warnings())
			})
		}
	}
}

func TestRefresh_AmountTextsTheSDKReads(t *testing.T) {
	threshold := func(text string) string {
		return `{"ruleId": 5, "name": "cap", "threshold": ` + text + `, "action": "BLOCK", "breached": true}`
	}
	personRow := `{"ruleId": 5, "name": "cap", "threshold": 50, "action": "BLOCK", "breached": true, "groupBy": "SUBSCRIBER",
		"groupBreakdown": [{"groupValue": "alice@example.com", "currentValue": "1_000", "breached": true}]}`
	cases := []struct {
		name  string
		limit string
		read  float64
	}{
		{"an exponent with a plus sign", threshold(`"1E+2"`), 100},
		{"spaces around the number", threshold(`" 100 "`), 100},
		{"an underscore", threshold(`"1_000"`), 0},
		{"an underscore in a person's row", personRow, 0},
		{"a hexadecimal float", threshold(`"0x1p4"`), 0},
		{"a number quoted twice", threshold(`"\"100\""`), 0},
		{"a hexadecimal integer", threshold(`"0x10"`), 0},
		{"a binary integer", threshold(`"0b1"`), 0},
		{"too large a number", threshold(`"1e400"`), 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := recordLogs(t)
			feed := newRuleFeed(t)

			feed.load(listing(tc.limit))
			err := feed.decide(gpt5Call)

			if tc.read == 0 {
				assert.NoError(t, err)
				assert.Equal(t, 1, lineCount(logs.warnings()))
				assert.Contains(t, logs.warnings(), sentenceUnreadable)
				return
			}
			var refusal *ErrCostLimitExceeded
			require.ErrorAs(t, err, &refusal)
			assert.Equal(t, tc.read, refusal.Threshold)
			assert.Empty(t, logs.warnings())
		})
	}
}
