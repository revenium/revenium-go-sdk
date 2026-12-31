package enforcement

import (
	"encoding/json"
	"strconv"
	"strings"
	"sync"

	"github.com/revenium/revenium-go-sdk/core"
)

type uncheckedReason string

const (
	reasonUnreadableLimit    uncheckedReason = "it cannot be read"
	reasonUnrecognizedAction uncheckedReason = "its action is not recognized"
	reasonBlankAction        uncheckedReason = "it has no action"
	reasonUnrecognizedFilter uncheckedReason = "this SDK cannot check one of its filters"
)

type limitEntry struct {
	rule    *Rule
	skipped skippedLimit
}

func (e *limitEntry) UnmarshalJSON(data []byte) error {
	*e = limitEntry{}
	if string(data) == "null" {
		return nil
	}
	var rule Rule
	if err := rule.UnmarshalJSON(data); err != nil || rule.incomplete {
		e.skipped = identifySkipped(data)
		return nil
	}
	e.rule = &rule
	return nil
}

type skippedLimit struct {
	ruleID   int64
	name     string
	isObject bool
}

func identifySkipped(data []byte) skippedLimit {
	var raw struct {
		RuleID json.RawMessage `json:"ruleId"`
		Name   json.RawMessage `json:"name"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return skippedLimit{}
	}
	ruleID, _ := parseRuleID(raw.RuleID)
	return skippedLimit{ruleID: ruleID, name: stringOrEmpty(raw.Name), isObject: true}
}

func stringOrEmpty(value json.RawMessage) string {
	var text string
	if err := json.Unmarshal(value, &text); err != nil {
		return ""
	}
	return text
}

func (s skippedLimit) mayBe(ruleID int64) bool {
	return s.isObject && (s.ruleID == 0 || s.ruleID == ruleID)
}

func newRuleSet(entries []limitEntry) ruleSet {
	set := ruleSet{rules: make([]Rule, 0, len(entries)), warned: &sync.Map{}}
	for _, entry := range entries {
		if entry.rule == nil {
			set.skipped = append(set.skipped, entry.skipped)
			continue
		}
		set.rules = append(set.rules, *entry.rule)
	}
	return set
}

func (rs ruleSet) skippedRule(ruleID int64) bool {
	if len(rs.skipped) == 0 || rs.ruleByID(ruleID) != nil {
		return false
	}
	for _, s := range rs.skipped {
		if s.mayBe(ruleID) {
			return true
		}
	}
	return false
}

type uncheckedLimit struct {
	reason uncheckedReason
	ruleID int64
	name   string
}

func (rs ruleSet) uncheckedLimits() []uncheckedLimit {
	var unchecked []uncheckedLimit
	for _, s := range rs.skipped {
		unchecked = append(unchecked, uncheckedLimit{reason: reasonUnreadableLimit, ruleID: s.ruleID, name: s.name})
	}
	for i := range rs.rules {
		r := &rs.rules[i]
		if reason, found := r.uncheckedReason(); found {
			unchecked = append(unchecked, uncheckedLimit{reason: reason, ruleID: r.RuleID, name: r.Name})
		}
	}
	return unchecked
}

func (r *Rule) uncheckedReason() (uncheckedReason, bool) {
	switch {
	case r.isObservationOnly():
		return "", false
	case r.hasUnrecognizedAction() && r.normalizedAction() == "":
		return reasonBlankAction, true
	case r.hasUnrecognizedAction():
		return reasonUnrecognizedAction, true
	case r.hasUnrecognizedFilter():
		return reasonUnrecognizedFilter, true
	}
	return "", false
}

func (u uncheckedLimit) identity() uncheckedLimit {
	if u.ruleID > 0 {
		u.name = ""
	}
	return u
}

func (u uncheckedLimit) warn() {
	core.Warn("enforcement: this SDK version cannot fully apply a cost limit entry because %s. Check for a newer SDK version: rule=%s name=%q",
		u.reason, u.idLabel(), u.nameLabel())
}

func (u uncheckedLimit) idLabel() string {
	if u.ruleID <= 0 {
		return "unknown"
	}
	return strconv.FormatInt(u.ruleID, 10)
}

func (u uncheckedLimit) nameLabel() string {
	if strings.Contains(u.name, "@") {
		return "(withheld)"
	}
	return u.name
}

type uncheckedLimitLog struct {
	mu       sync.RWMutex
	reported map[uncheckedLimit]struct{}
}

func (l *uncheckedLimitLog) report(current []uncheckedLimit) {
	for _, limit := range l.replace(current) {
		limit.warn()
	}
}

func (l *uncheckedLimitLog) replace(current []uncheckedLimit) []uncheckedLimit {
	l.mu.Lock()
	defer l.mu.Unlock()
	next := make(map[uncheckedLimit]struct{}, len(current))
	var unreported []uncheckedLimit
	for _, limit := range current {
		key := limit.identity()
		if _, listed := next[key]; listed {
			continue
		}
		next[key] = struct{}{}
		if _, seen := l.reported[key]; !seen {
			unreported = append(unreported, limit)
		}
	}
	l.reported = next
	return unreported
}
