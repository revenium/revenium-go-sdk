package enforcement

import (
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/revenium/revenium-go-sdk/core"
	"github.com/revenium/revenium-go-sdk/core/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPollIntervalFromEnv(t *testing.T) {
	t.Setenv(core.EnvCBPollIntervalSeconds, "10")
	assert.Equal(t, 10*time.Second, newPoller(engineKey{teamID: "team-1"}).interval)

	require.NoError(t, os.Unsetenv(core.EnvCBPollIntervalSeconds))
	assert.Equal(t, 30*time.Second, newPoller(engineKey{teamID: "team-1"}).interval)
}

func TestPollIntervalFromEnv_ParsesWholeSecondsOnly(t *testing.T) {
	cases := []struct {
		raw  string
		want time.Duration
	}{
		{"10", 10 * time.Second},
		{" 10 ", 10 * time.Second},
		{"0010", 10 * time.Second},
		{"garbage", 30 * time.Second},
		{"0", 30 * time.Second},
		{"00", 30 * time.Second},
		{"-5", 30 * time.Second},
		{"+10", 30 * time.Second},
		{"", 30 * time.Second},
		{"1.5", 30 * time.Second},
		{"10s", 30 * time.Second},
		{"3", 5 * time.Second},
		{"5", 5 * time.Second},
		{"285", 285 * time.Second},
		{"286", 285 * time.Second},
		{"3600", 285 * time.Second},
		{"99999999999999999999", 285 * time.Second},
		{"99999999999999999999x", 30 * time.Second},
		{"99999999999999999999.5", 30 * time.Second},
	}
	for _, c := range cases {
		t.Run(c.raw, func(t *testing.T) {
			t.Setenv(core.EnvCBPollIntervalSeconds, c.raw)

			assert.Equal(t, c.want, newPoller(engineKey{teamID: "team-1"}).interval)
		})
	}
}

func TestPollIntervalFromEnv_KeepsLoadedRulesAliveUntilTheNextFetch(t *testing.T) {
	assert.LessOrEqual(t, maxPollInterval+maxJitter+fetchTimeout, ruleStaleAfter)
}

func TestPollIntervalFromEnv_WarnsOnceOutsideTheAcceptedRangeOnly(t *testing.T) {
	pollIntervalBelowMinimumWarning = sync.Once{}
	pollIntervalAboveMaximumWarning = sync.Once{}
	t.Cleanup(func() {
		pollIntervalBelowMinimumWarning = sync.Once{}
		pollIntervalAboveMaximumWarning = sync.Once{}
	})
	logger := &recordingLogger{}
	previous := core.GetLogger()
	core.SetLogger(logger)
	t.Cleanup(func() { core.SetLogger(previous) })

	t.Setenv(core.EnvCBPollIntervalSeconds, "garbage")
	newPoller(engineKey{teamID: "team-1"})
	assert.Empty(t, logger.warnings(), "an invalid value falls back to the default without a warning")

	t.Setenv(core.EnvCBPollIntervalSeconds, "3")
	newPoller(engineKey{teamID: "team-2"})
	newPoller(engineKey{teamID: "team-3"})
	assert.Equal(t, 1, strings.Count(logger.warnings(), core.EnvCBPollIntervalSeconds), "a value below the minimum warns once per process")

	t.Setenv(core.EnvCBPollIntervalSeconds, "600")
	newPoller(engineKey{teamID: "team-4"})
	newPoller(engineKey{teamID: "team-5"})
	assert.Equal(t, 2, strings.Count(logger.warnings(), core.EnvCBPollIntervalSeconds), "a value above the maximum warns once per process")
	assert.Contains(t, logger.warnings(), "above the maximum; using 4m45s")
}

func TestPoller_RefreshesAtTheConfiguredInterval(t *testing.T) {
	rules := testutil.NewMockRulesServer()
	defer rules.Close()
	rules.SetPayload("team-1", `{"rules": []}`)

	p := newPoller(engineKey{baseURL: rules.URL(), apiKey: "key", teamID: "team-1"})
	p.interval = -maxJitter
	p.boot()
	defer p.stop()

	assert.Eventually(t, func() bool { return rules.Fetches("team-1") >= 4 }, 2*time.Second, 5*time.Millisecond)
}

type panicOnceTransport struct {
	next     http.RoundTripper
	panicked atomic.Bool
}

func (t *panicOnceTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if t.panicked.CompareAndSwap(false, true) {
		panic("rule fetch transport failure")
	}
	return t.next.RoundTrip(r)
}

func TestPoller_KeepsPollingAfterTheFirstRuleFetchPanics(t *testing.T) {
	rules := testutil.NewMockRulesServer()
	defer rules.Close()
	rules.SetPayload("team-1", `{"rules": []}`)

	p := newPoller(engineKey{baseURL: rules.URL(), apiKey: "key", teamID: "team-1"})
	p.client.Transport = &panicOnceTransport{next: p.client.Transport}
	p.interval = -maxJitter
	p.boot()
	defer p.stop()

	assert.Eventually(t, func() bool { return rules.Fetches("team-1") >= 1 }, 2*time.Second, 5*time.Millisecond,
		"a panic in the first rule fetch must not end the poll")
}
