package enforcement

import (
	"strconv"

	"github.com/revenium/revenium-go-sdk/core"
)

const departmentBudgetFallbackName = "Department budget"

// evaluate applies a rule set to the request and returns
// ErrCostLimitExceeded when a BLOCK rule fires for this caller. It follows
// the platform's own order: the server's department verdict first, then
// every other rule whose filters cover the request, each judged on the
// caller's own balance when the rule is a per-person cap. Rules configured
// as observation-only (shadowMode / WARN_ONLY / THROTTLE) only log. A nil
// return means "allow".
//
// Callers should propagate the error without wrapping so consumers can use
// errors.As to recover the structured ErrCostLimitExceeded fields.
func evaluate(rs ruleSet, ec EvalContext) error {
	if err := rs.departmentBlock(ec); err != nil {
		return err
	}
	for i := range rs.rules {
		r := &rs.rules[i]
		if r.isDepartmentRule() || !r.covers(ec) {
			continue
		}
		balance, breached := r.breachFor(ec)
		if !breached {
			continue
		}
		if r.isObservationOnly() {
			rs.warnObservationOnlyBreachOnce(r, balance)
			continue
		}
		if r.normalizedAction() == ActionBlock {
			return r.costLimitError(balance, ec)
		}
	}
	return nil
}

func (rs ruleSet) warnObservationOnlyBreachOnce(r *Rule, balance callerBalance) {
	if rs.claimWarning(observationOnlyBreachKey{r.RuleID}) {
		core.Warn("enforcement: cost limit rule breached (observation only) — rule=%d name=%q action=%s shadowMode=%v threshold=%s currentValue=%.4f",
			r.RuleID, r.Name, r.Action, r.ShadowMode, r.limitLabel(balance.ownLimit), balance.value)
	}
}

type callerBalance struct {
	value    float64
	ownLimit *float64
}

// breachFor reports whether the rule is breached for this caller and the
// balance it was judged on. A per-person cap is judged only on the
// caller's own breakdown entry; when the payload carries no breakdown for
// a cost cap the SDK cannot tell whose balance is over, so it leaves the
// decision to the platform rather than block everyone.
func (r *Rule) breachFor(ec EvalContext) (callerBalance, bool) {
	if !r.groupedBy(DimensionSubscriber) {
		return callerBalance{value: r.CurrentValue}, r.Breached
	}
	if len(r.GroupBreakdown) > 0 {
		entry := r.groupEntryFor(ec)
		if entry == nil || !entry.Breached {
			return callerBalance{}, false
		}
		return callerBalance{value: entry.CurrentValue, ownLimit: entry.Limit}, true
	}
	if r.expectsGroupBreakdown() {
		return callerBalance{}, false
	}
	return callerBalance{value: r.CurrentValue}, r.Breached
}

func (r *Rule) groupEntryFor(ec EvalContext) *GroupEntry {
	for _, key := range ec.groupKeys() {
		for i := range r.GroupBreakdown {
			if r.GroupBreakdown[i].GroupValue == key {
				return &r.GroupBreakdown[i]
			}
		}
	}
	return nil
}

// departmentBlock applies the server's department verdict for the caller.
// The block map is the whole verdict: a hit naming a rule missing from the
// payload still blocks, because the server publishes the map only for
// departments it has already found over budget. When the server also lists
// the caller's candidate caps, the first one covering this call decides
// instead; a single slot cannot say whether a second, covering cap is hidden
// behind it, so it is never narrowed to the call. A rule the SDK skipped as
// unreadable is not a missing rule. A skipped limit whose id could not be read
// may be any absent rule, so while one is present no missing rule blocks.
func (rs ruleSet) departmentBlock(ec EvalContext) error {
	email := normalizeEmail(ec.SubscriberEmail)
	if candidates, listed := rs.departmentCandidates[email]; listed {
		return rs.departmentCandidateVerdict(candidates, ec)
	}
	ruleID, blocked := rs.departmentBlocks[email]
	if !blocked || rs.skippedRule(ruleID) {
		return nil
	}
	balance, hasBalance := rs.departmentBalances[email]
	return rs.departmentBudgetVerdict(departmentCandidate{ruleID: ruleID, balance: balance, hasBalance: hasBalance}, ec)
}

func (rs ruleSet) departmentCandidateVerdict(candidates []departmentCandidate, ec EvalContext) error {
	call := ec.caseFolded()
	for _, c := range candidates {
		if rs.skippedRule(c.ruleID) {
			continue
		}
		r := rs.ruleByID(c.ruleID)
		if r != nil && !r.coversFoldedCallScope(call) {
			continue
		}
		if c.tier == candidateTierWarn {
			rs.warnNearLimitOnce(normalizeEmail(ec.SubscriberEmail), c.ruleID)
			return nil
		}
		return rs.departmentBudgetVerdict(c, ec)
	}
	return nil
}

func (rs ruleSet) warnNearLimitOnce(email string, ruleID int64) {
	if rs.claimWarning(nearLimitKey{email, ruleID}) {
		core.Warn("enforcement: department budget rule near its limit — rule=%d", ruleID)
	}
}

func (rs ruleSet) warnDepartmentBreachOnce(r *Rule) {
	if rs.claimWarning(departmentBreachKey{r.RuleID}) {
		core.Warn("enforcement: department budget rule breached (observation only) — rule=%d name=%q action=%s shadowMode=%v",
			r.RuleID, r.Name, r.Action, r.ShadowMode)
	}
}

func (rs ruleSet) claimWarning(key any) bool {
	if rs.warned == nil {
		return true
	}
	_, seen := rs.warned.LoadOrStore(key, struct{}{})
	return !seen
}

type nearLimitKey struct {
	email  string
	ruleID int64
}

type observationOnlyBreachKey struct {
	ruleID int64
}

type departmentBreachKey struct {
	ruleID int64
}

func (rs ruleSet) departmentBudgetVerdict(c departmentCandidate, ec EvalContext) error {
	r := rs.ruleByID(c.ruleID)
	if r == nil {
		return missingDepartmentRule(c.ruleID).costLimitError(callerBalance{value: c.balance, ownLimit: c.ownLimit}, ec)
	}
	if !r.blocksAsDepartmentBudget() {
		if r.isObservationOnly() {
			rs.warnDepartmentBreachOnce(r)
		}
		return nil
	}
	balance := c.balance
	if !c.hasBalance {
		balance = r.CurrentValue
	}
	return r.costLimitError(callerBalance{value: balance, ownLimit: r.publishedLimitFor(c.ownLimit, ec)}, ec)
}

func (r *Rule) publishedLimitFor(candidateLimit *float64, ec EvalContext) *float64 {
	if candidateLimit != nil || !r.groupedBy(DimensionSubscriber) {
		return candidateLimit
	}
	if entry := r.groupEntryFor(ec); entry != nil {
		return entry.Limit
	}
	return nil
}

func missingDepartmentRule(ruleID int64) *Rule {
	return &Rule{RuleID: ruleID, Name: departmentBudgetFallbackName, thresholdUnknown: true}
}

// blocksAsDepartmentBudget treats a missing action as BLOCK: the map entry
// is already the server's blocking decision.
func (r *Rule) blocksAsDepartmentBudget() bool {
	action := r.normalizedAction()
	return !r.ShadowMode && (action == "" || action == ActionBlock)
}

func (r *Rule) costLimitError(balance callerBalance, ec EvalContext) *ErrCostLimitExceeded {
	threshold, known := r.limitFor(balance.ownLimit)
	return &ErrCostLimitExceeded{
		RuleID:           strconv.FormatInt(r.RuleID, 10),
		RuleName:         r.Name,
		Threshold:        threshold,
		ThresholdUnknown: !known,
		CurrentValue:     balance.value,
		PeriodType:       r.PeriodType,
		Action:           ActionBlock,
		Context:          ec,
		MetricType:       r.MetricType,
	}
}

func (r *Rule) limitLabel(own *float64) string {
	limit, known := r.limitFor(own)
	if !known {
		return "unknown"
	}
	return strconv.FormatFloat(limit, 'f', 4, 64)
}
