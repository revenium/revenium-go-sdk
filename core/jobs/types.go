package jobs

import (
	"encoding/json"
	"strconv"
	"time"
)

type ExecutionStatus string

const (
	ExecutionStatusSuccess   ExecutionStatus = "SUCCESS"
	ExecutionStatusFailed    ExecutionStatus = "FAILED"
	ExecutionStatusCancelled ExecutionStatus = "CANCELLED"
)

type OutcomeType string

const (
	OutcomeConverted    OutcomeType = "CONVERTED"
	OutcomeEscalated    OutcomeType = "ESCALATED"
	OutcomeDeflected    OutcomeType = "DEFLECTED"
	OutcomeUnsuccessful OutcomeType = "UNSUCCESSFUL"
	OutcomeCustom       OutcomeType = "CUSTOM"
)

type OutcomeAlreadyReportedError struct {
	JobID          string
	ReportedAt     *string
	AmendmentCount int
	Message        string
}

func (e *OutcomeAlreadyReportedError) Error() string {
	return e.Message
}

type OutcomeNotReportedError struct {
	JobID   string
	Message string
}

func (e *OutcomeNotReportedError) Error() string {
	return e.Message
}

// OutcomeAmendConflictError means the outcome changed after the version the
// amendment expected, or another amendment landed at the same time.
// CurrentEntityVersion is the version Revenium holds when the answer names it;
// re-check the outcome and resend with that version, or read it with GetJob.
type OutcomeAmendConflictError struct {
	JobID                string
	Message              string
	CurrentEntityVersion *int64
}

func (e *OutcomeAmendConflictError) Error() string {
	return e.Message
}

// JobOutcomeAmendment changes a reported outcome. Reason explains the change
// itself; OutcomeReason is why the job failed or was cancelled (nil leaves the
// stored one, an empty string clears it). Set ExpectedEntityVersion to the
// EntityVersion you last read so a change made since then is refused with
// OutcomeAmendConflictError instead of overwritten.
type JobOutcomeAmendment struct {
	Reason                string          `json:"reason"`
	ExpectedEntityVersion *int64          `json:"expectedEntityVersion,omitempty"`
	ExecutionStatus       ExecutionStatus `json:"executionStatus,omitempty"`
	OutcomeType           OutcomeType     `json:"outcomeType,omitempty"`
	OutcomeValue          *float64        `json:"outcomeValue,omitempty"`
	OutcomeCurrency       string          `json:"outcomeCurrency,omitempty"`
	Metadata              string          `json:"metadata,omitempty"`
	OutcomeReason         *string         `json:"outcomeReason,omitempty"`
	Metrics               []OutcomeMetric `json:"metrics,omitempty"`
	// Deprecated: Revenium records the account that authenticated an
	// amendment (the API key owner's email) as its reporter and ignores any
	// reporter in the request, so this field is no longer sent. It may be
	// removed in a future major version.
	ReportedBy string `json:"-"`
}

type MetricProvenance string

const (
	MetricMeasured     MetricProvenance = "MEASURED"
	MetricSelfReported MetricProvenance = "SELF_REPORTED"
	MetricDerived      MetricProvenance = "DERIVED"
	MetricAttested     MetricProvenance = "ATTESTED"
)

// OutcomeMetric is one per-job metric value. Its Key must be declared on the
// job type with resolution PER_JOB, or Revenium refuses it. Fields left empty
// take Revenium's defaults: provenance SELF_REPORTED, the calling key as
// RecordedBy, source "api" and the time Revenium receives it. Reason is
// required when the value replaces an earlier one for the same key.
type OutcomeMetric struct {
	Key        string           `json:"key"`
	Value      float64          `json:"value"`
	Provenance MetricProvenance `json:"provenance,omitempty"`
	RecordedBy string           `json:"recordedBy,omitempty"`
	Source     string           `json:"source,omitempty"`
	Reason     string           `json:"reason,omitempty"`
	RecordedAt *time.Time       `json:"recordedAt,omitempty"`
}

// JobOutcomeMetricValue is one metric value recorded for a job. Active is
// false when a later value for the same key replaced it. Value is a float64
// like OutcomeMetric.Value, so a stored value with more than about 15
// significant digits reads back rounded; Holds and MarshalJSON compare and
// write the exact decimal Revenium sent instead once this value has been
// decoded from JSON, so editing Value after decoding does not change what
// either one reports.
type JobOutcomeMetricValue struct {
	Key        string           `json:"key"`
	Value      float64          `json:"value"`
	Provenance MetricProvenance `json:"provenance"`
	RecordedBy string           `json:"recordedBy"`
	Source     string           `json:"source"`
	Reason     *string          `json:"reason,omitempty"`
	RecordedAt time.Time        `json:"recordedAt"`
	Active     bool             `json:"active"`

	exactValue json.Number
	// decodedFromJSON is set by UnmarshalJSON so Holds can tell a row whose
	// JSON carried no value apart from one built directly in Go with a real
	// Value (from a cache, a test, or another decoder): only the former
	// cannot be told apart from an explicit zero and must never hold.
	decodedFromJSON bool
}

// UnmarshalJSON also keeps Value's exact decimal text, which a float64
// cannot always hold at the 10 places Revenium stores.
func (v *JobOutcomeMetricValue) UnmarshalJSON(data []byte) error {
	type plainJobOutcomeMetricValue JobOutcomeMetricValue
	var exact struct {
		Value json.Number `json:"value"`
	}
	if err := json.Unmarshal(data, (*plainJobOutcomeMetricValue)(v)); err != nil {
		return err
	}
	if err := json.Unmarshal(data, &exact); err != nil {
		return err
	}
	v.exactValue = exact.Value
	v.decodedFromJSON = true
	return nil
}

// MarshalJSON writes back a missing or null value as null, so a row cached
// to JSON and decoded again keeps failing Holds instead of reading back as
// a confirmed zero. An explicit zero, and a Value set directly in Go, are
// written as the number they are.
func (v JobOutcomeMetricValue) MarshalJSON() ([]byte, error) {
	type plainJobOutcomeMetricValue JobOutcomeMetricValue
	aux := struct {
		plainJobOutcomeMetricValue
		Value *json.Number `json:"value"`
	}{plainJobOutcomeMetricValue: plainJobOutcomeMetricValue(v)}
	switch {
	case v.decodedFromJSON && v.exactValue == "":
		aux.Value = nil
	case v.exactValue != "":
		exact := v.exactValue
		aux.Value = &exact
	default:
		exact := json.Number(strconv.FormatFloat(v.Value, 'f', -1, 64))
		aux.Value = &exact
	}
	return json.Marshal(aux)
}

// Holds reports whether this recorded value is the metric that was sent: the
// same Key and Reason, and the Value as Revenium stores it, rounded to 10
// decimal places half away from zero. A value decoded from JSON that arrived
// missing or null never holds anything, since Value alone cannot tell that
// apart from an explicit zero; a value built directly in Go, with no JSON
// decoding involved, is trusted on its exported Value.
func (v JobOutcomeMetricValue) Holds(sent OutcomeMetric) bool {
	stored := exactDecimal(v.exactValue, &v.Value)
	if v.decodedFromJSON {
		stored = exactDecimal(v.exactValue, nil)
	}
	return v.Key == sent.Key &&
		sameMetricReason(sent.Reason, v.Reason) &&
		sameOutcomeValue(&sent.Value, stored)
}

// JobOutcomeAmendmentEntry is one row of a job's outcome history: the
// initial report, then one row per amendment. Revenium does not return
// per-job metrics here or on JobResource; read them with ListOutcomeMetrics.
type JobOutcomeAmendmentEntry struct {
	AmendmentSequence int             `json:"sequence"`
	ExecutionStatus   ExecutionStatus `json:"executionStatus"`
	OutcomeType       *OutcomeType    `json:"outcomeType,omitempty"`
	OutcomeValue      *float64        `json:"outcomeValue,omitempty"`
	OutcomeCurrency   *string         `json:"outcomeCurrency,omitempty"`
	OutcomeMetadata   *string         `json:"outcomeMetadata,omitempty"`
	OutcomeReason     *string         `json:"outcomeReason,omitempty"`
	ReportedBy        *string         `json:"reportedBy,omitempty"`
	ReportedAt        string          `json:"reportedAt"`
	Reason            *string         `json:"reason,omitempty"`
}

type JobOutcomeTimelineEntry struct {
	Timestamp  time.Time        `json:"timestamp"`
	Key        string           `json:"key"`
	Value      float64          `json:"value"`
	Provenance MetricProvenance `json:"provenance"`
	RecordedBy string           `json:"recordedBy"`
	Reason     *string          `json:"reason,omitempty"`
	Source     string           `json:"source"`
	Derived    bool             `json:"derived"`
	Superseded bool             `json:"superseded"`
	Formula    *JobFormula      `json:"formula,omitempty"`
}

type JobFormula struct {
	Expression      string            `json:"expression"`
	Inputs          []JobFormulaInput `json:"inputs"`
	BaselineVersion *int              `json:"baselineVersion,omitempty"`
}

type JobFormulaInput struct {
	Name       string  `json:"name"`
	Value      float64 `json:"value"`
	Unit       *string `json:"unit,omitempty"`
	Provenance string  `json:"provenance"`
}

// JobOutcome is a job's final result. OutcomeReason says why a job failed or
// was cancelled; keep it out of Metadata. Metrics records per-job metric
// values with the outcome; values that arrive later go through
// AppendOutcomeMetrics.
type JobOutcome struct {
	ExecutionStatus ExecutionStatus `json:"executionStatus"`
	OutcomeType     OutcomeType     `json:"outcomeType,omitempty"`
	OutcomeValue    *float64        `json:"outcomeValue,omitempty"`
	OutcomeCurrency string          `json:"outcomeCurrency,omitempty"`
	Metadata        string          `json:"metadata,omitempty"`
	OutcomeReason   string          `json:"outcomeReason,omitempty"`
	Metrics         []OutcomeMetric `json:"metrics,omitempty"`
	ReportedBy      string          `json:"reportedBy,omitempty"`
}

type JobAgent struct {
	ID           string `json:"id"`
	DisplayName  string `json:"displayName"`
	TelemetryKey string `json:"telemetryKey"`
}

type JobResource struct {
	ID                    string    `json:"id"`
	Label                 string    `json:"label"`
	ResourceType          string    `json:"resourceType"`
	Created               *string   `json:"created,omitempty"`
	Updated               *string   `json:"updated,omitempty"`
	AgenticJobID          string    `json:"agenticJobId"`
	Name                  *string   `json:"name,omitempty"`
	Type                  *string   `json:"type,omitempty"`
	Version               *string   `json:"version,omitempty"`
	Source                string    `json:"source"`
	ExecutionStatus       *string   `json:"executionStatus,omitempty"`
	OutcomeType           *string   `json:"outcomeType,omitempty"`
	OutcomeValue          *float64  `json:"outcomeValue,omitempty"`
	OutcomeCurrency       *string   `json:"outcomeCurrency,omitempty"`
	OutcomeReportedAt     *string   `json:"outcomeReportedAt,omitempty"`
	OutcomeMetadata       *string   `json:"outcomeMetadata,omitempty"`
	OutcomeReason         *string   `json:"outcomeReason,omitempty"`
	HasOutcome            bool      `json:"hasOutcome"`
	OutcomeAmendmentCount *int      `json:"outcomeUpdateCount,omitempty"`
	EntityVersion         *int64    `json:"entityVersion,omitempty"`
	OutcomeUpdatedAt      *string   `json:"outcomeUpdatedAt,omitempty"`
	OutcomeUpdatedBy      *string   `json:"outcomeUpdatedBy,omitempty"`
	Agent                 *JobAgent `json:"agent,omitempty"`

	exactOutcomeValue json.Number
}

// UnmarshalJSON also keeps OutcomeValue's exact decimal text, which a
// float64 cannot always hold at the 10 places Revenium stores.
func (r *JobResource) UnmarshalJSON(data []byte) error {
	type plainJobResource JobResource
	var exact struct {
		OutcomeValue json.Number `json:"outcomeValue"`
	}
	if err := json.Unmarshal(data, (*plainJobResource)(r)); err != nil {
		return err
	}
	if err := json.Unmarshal(data, &exact); err != nil {
		return err
	}
	r.exactOutcomeValue = exact.OutcomeValue
	return nil
}

type JobROIResource struct {
	AgenticJobID     string   `json:"agenticJobId"`
	AgenticJobName   *string  `json:"agenticJobName,omitempty"`
	AgenticJobType   *string  `json:"agenticJobType,omitempty"`
	TotalCost        float64  `json:"totalCost"`
	OutcomeValue     *float64 `json:"outcomeValue,omitempty"`
	OutcomeCurrency  *string  `json:"outcomeCurrency,omitempty"`
	ROI              *float64 `json:"roi,omitempty"`
	ExecutionStatus  *string  `json:"executionStatus,omitempty"`
	OutcomeType      *string  `json:"outcomeType,omitempty"`
	HasOutcome       bool     `json:"hasOutcome"`
	TransactionCount int64    `json:"transactionCount"`
	InputTokens      int64    `json:"inputTokens"`
	OutputTokens     int64    `json:"outputTokens"`
	TotalTokens      int64    `json:"totalTokens"`
}

type JobTimelineEvent struct {
	TransactionID string   `json:"transactionId"`
	Timestamp     string   `json:"timestamp"`
	Agent         *string  `json:"agent,omitempty"`
	Model         *string  `json:"model,omitempty"`
	Provider      *string  `json:"provider,omitempty"`
	Duration      *int64   `json:"duration,omitempty"`
	Cost          *float64 `json:"cost,omitempty"`
	InputTokens   *int64   `json:"inputTokens,omitempty"`
	OutputTokens  *int64   `json:"outputTokens,omitempty"`
	TotalTokens   *int64   `json:"totalTokens,omitempty"`
	Status        *string  `json:"status,omitempty"`
}

type JobTimelineResource struct {
	Transactions []JobTimelineEvent `json:"transactions"`
	HasMore      bool               `json:"hasMore"`
	Cursor       *string            `json:"cursor"`
	// Deprecated: the API no longer sends the total. Use
	// JobROIResource.TransactionCount, returned by GetJobROI.
	TotalCount int `json:"totalCount"`
}

type ConversionFunnelResource struct {
	TotalJobs      int     `json:"totalJobs"`
	SuccessfulJobs int     `json:"successfulJobs"`
	ConvertedJobs  int     `json:"convertedJobs"`
	SuccessRate    float64 `json:"successRate"`
	ConversionRate float64 `json:"conversionRate"`
}

type PageInfo struct {
	Size          int `json:"size"`
	TotalElements int `json:"totalElements"`
	TotalPages    int `json:"totalPages"`
	Number        int `json:"number"`
}

type PagedResponse[T any] struct {
	Content []T      `json:"content"`
	Page    PageInfo `json:"page"`
}

type ListJobsParams struct {
	Type            string          `json:"type,omitempty"`
	ExecutionStatus ExecutionStatus `json:"executionStatus,omitempty"`
	OutcomeType     OutcomeType     `json:"outcomeType,omitempty"`
	StartDate       string          `json:"startDate,omitempty"`
	EndDate         string          `json:"endDate,omitempty"`
	Page            *int            `json:"page,omitempty"`
	Size            *int            `json:"size,omitempty"`
	Sort            string          `json:"sort,omitempty"`
}

type JobTransactionsParams struct {
	Cursor string `json:"cursor,omitempty"`
	Size   *int   `json:"size,omitempty"`
}

type ListOutcomeMetricsParams struct {
	Page *int `json:"page,omitempty"`
	Size *int `json:"size,omitempty"`
}

type ConversionFunnelParams struct {
	StartDate string `json:"startDate,omitempty"`
	EndDate   string `json:"endDate,omitempty"`
	JobType   string `json:"jobType,omitempty"`
}
