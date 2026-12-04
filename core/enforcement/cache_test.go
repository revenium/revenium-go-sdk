package enforcement

import (
	"testing"
	"time"

	"github.com/revenium/revenium-go-sdk/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const documentedRuleExpiry = 5 * time.Minute

func TestCache_UpdateAndSnapshot(t *testing.T) {
	c := newCache()
	assert.Empty(t, c.snapshot().rules)

	rules := []Rule{
		{RuleID: 1, Action: ActionBlock, Threshold: 100, CurrentValue: 200, Breached: true},
		{RuleID: 2, Action: ActionWarnOnly, Threshold: 80, CurrentValue: 90, Breached: true},
	}
	c.update(ruleSet{rules: rules})

	snap := c.snapshot().rules
	assert.Len(t, snap, 2)
	assert.Equal(t, int64(1), snap[0].RuleID)
}

func TestCache_SnapshotIsCopy(t *testing.T) {
	c := newCache()
	c.update(ruleSet{rules: []Rule{{RuleID: 1, Name: "orig"}}})

	snap := c.snapshot().rules
	snap[0].Name = "mutated"

	snap2 := c.snapshot().rules
	assert.Equal(t, "orig", snap2[0].Name, "mutation of snapshot should not affect cache")
}

func TestCache_StaleRulesFailOpen(t *testing.T) {
	c := newCache()
	c.update(ruleSet{rules: []Rule{{RuleID: 1, Action: ActionBlock, Breached: true}}})

	c.mu.Lock()
	c.updatedAt = time.Now().Add(-ruleStaleAfter - time.Second)
	c.mu.Unlock()

	assert.Empty(t, c.snapshot().rules, "rules past the staleness bound must not keep deciding calls")

	c.update(ruleSet{rules: []Rule{{RuleID: 1, Action: ActionBlock, Breached: true}}})
	assert.Len(t, c.snapshot().rules, 1, "a fresh update restores enforcement")
}

func TestCache_RulesOutliveAShortPollInterval(t *testing.T) {
	t.Setenv(core.EnvCBPollIntervalSeconds, "5")
	p := newPoller(engineKey{teamID: "team-1"})
	require.Equal(t, 5*time.Second, p.interval)
	p.cache.update(ruleSet{rules: []Rule{{RuleID: 1, Action: ActionBlock, Breached: true}}})

	cases := []struct {
		age       time.Duration
		wantRules int
	}{
		{time.Minute, 1},
		{documentedRuleExpiry - time.Second, 1},
		{documentedRuleExpiry + time.Second, 0},
	}
	for _, c := range cases {
		p.cache.mu.Lock()
		p.cache.updatedAt = time.Now().Add(-c.age)
		p.cache.mu.Unlock()

		assert.Len(t, p.cache.snapshot().rules, c.wantRules, "rules %s after the last successful fetch", c.age)
	}
}
