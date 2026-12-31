package enforcement

import (
	"fmt"
	"strconv"
	"strings"
)

// ErrCostLimitExceeded is returned by Engine.Check when a request is blocked
// by an enforcement rule. The struct mirrors the Node SDK's CostLimitExceeded
// class so customers moving between SDKs see the same field surface. Callers
// recover the structured fields with errors.As:
//
//	var ece *enforcement.ErrCostLimitExceeded
//	if errors.As(err, &ece) {
//	    // use ece.Threshold, ece.CurrentValue, etc.
//	}
type ErrCostLimitExceeded struct {
	// RuleID is the server-side rule identifier. Stringified from the numeric
	// ruleId in the API response for consistency with the Node SDK contract.
	RuleID string
	// RuleName is the human-readable rule name when the server provides one.
	RuleName string
	// Threshold is the limit that applies to the caller: their own limit under
	// a per-person budget when Revenium publishes one, the rule's configured
	// limit otherwise. It is not a limit when ThresholdUnknown is set.
	Threshold        float64
	ThresholdUnknown bool
	// CurrentValue is the subscriber's metered value at the moment of the block.
	CurrentValue float64
	// PeriodType is the rule's billing window (DAILY / WEEKLY / MONTHLY /
	// QUARTERLY). Empty when the server omits it.
	PeriodType string
	// Action is the rule action that triggered the block (always BLOCK today,
	// but retained for forward compatibility with future hard-stop actions).
	Action Action
	// Context carries the request identifiers the rule was evaluated against —
	// every EvalContext dimension (subscriber, product, model, provider, agent,
	// organization, task type, job type, credential). Surfaced so callers can
	// log or surface which call was rejected.
	Context EvalContext
	// MetricType is what the rule measures (TOTAL_COST, TOKEN_COUNT, ...), as
	// Error and isMoneyMetric read it. Empty means a cost rule, the same as
	// TOTAL_COST.
	MetricType string
}

// Error implements the error interface.
func (e *ErrCostLimitExceeded) Error() string {
	period := e.PeriodType
	if period == "" {
		period = "limit"
	}
	kind, format, unit := "cost", formatDollars, ""
	if !isMoneyMetric(e.MetricType) {
		kind, format, unit = "usage", formatQuantity, " "+metricUnit(e.MetricType)
	}
	reached := format(e.CurrentValue)
	if !e.ThresholdUnknown {
		reached += " of " + format(e.Threshold)
	}
	return fmt.Sprintf("%s limit exceeded: %s%s %s reached (rule %s)", kind, reached, unit, period, e.RuleID)
}

func formatDollars(value float64) string {
	return fmt.Sprintf("$%.2f", value)
}

func formatQuantity(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

var metricUnits = map[string]string{
	"TOKEN_COUNT":        "tokens",
	"INPUT_TOKEN_COUNT":  "input tokens",
	"OUTPUT_TOKEN_COUNT": "output tokens",
	"CACHED_TOKEN_COUNT": "cached tokens",
	"ERROR_COUNT":        "errors",
	"IMAGE_COUNT":        "images",
	"VIDEO_COUNT":        "videos",
	"AUDIO_COUNT":        "audio files",
	"CHARACTER_COUNT":    "characters",
	"CREDITS_CONSUMED":   "credits",
	"TOOL_CALL_COUNT":    "tool calls",
}

// isMoneyMetric reports whether a rule's values are dollars. TOOL_COST is
// dollars, although expectsGroupBreakdown deliberately leaves it out (see
// there): that function is about whether a per-subscriber breakdown is
// guaranteed, not about units.
func isMoneyMetric(metricType string) bool {
	switch normalizedMetric(metricType) {
	case "", metricTotalCost, metricToolCost:
		return true
	}
	return false
}

func metricUnit(metricType string) string {
	metric := normalizedMetric(metricType)
	if unit, ok := metricUnits[metric]; ok {
		return unit
	}
	return strings.ReplaceAll(strings.ToLower(metric), "_", " ")
}

// Is lets callers match with errors.Is against a package-level sentinel if
// they don't need the structured fields.
func (e *ErrCostLimitExceeded) Is(target error) bool {
	_, ok := target.(*ErrCostLimitExceeded)
	return ok
}
