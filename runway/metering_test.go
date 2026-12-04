package runway

import (
	"testing"
	"time"

	"github.com/revenium/revenium-go-sdk/core/metering"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func strPtr(s string) *string { return &s }

func TestBuildVideoMeteringPayload_StopReasonFollowsTheSDKsOwnReason(t *testing.T) {
	succeeded := buildVideoMeteringPayload(&VideoGenerationResult{ID: "task-1", Model: "gen4_turbo", Status: TaskStatusSucceeded}, metering.SubtypeGeneration, 5, nil, false, time.Now())
	assert.Equal(t, "END", succeeded.StopReason)
	assert.Empty(t, succeeded.ErrorReason)

	unfinished := buildVideoMeteringPayload(&VideoGenerationResult{ID: "task-1", Model: "gen4_turbo", Status: TaskStatusRunning, Error: strPtr("outcome unknown")}, metering.SubtypeGeneration, 5, nil, false, time.Now())
	assert.Equal(t, "ERROR", unfinished.StopReason)
	assert.Equal(t, "outcome unknown", unfinished.ErrorReason)
}

func TestBuildVideoMeteringPayload_BasicFields(t *testing.T) {
	result := &VideoGenerationResult{
		ID:       "task-1",
		Model:    "gen3a_turbo",
		Status:   TaskStatusSucceeded,
		Duration: 12 * time.Second,
		Metadata: map[string]interface{}{
			"duration":          float64(10),
			"requestedDuration": float64(10),
		},
		OutputURLs: []string{"https://x/out.mp4"},
	}
	payload := buildVideoMeteringPayload(result, metering.SubtypeGeneration, 10, nil, false, time.Now().Add(-12*time.Second))
	require.NotNil(t, payload)
	assert.Equal(t, "VIDEO", payload.OperationType)
	assert.Equal(t, "gen3a_turbo", payload.Model)
	assert.Equal(t, "RUNWAY", payload.ModelSource)
	assert.Equal(t, "task-1", payload.TransactionID)
	assert.Equal(t, "END", payload.StopReason)
	assert.Equal(t, metering.SubtypeGeneration, payload.OperationSubtype)
}

func TestBuildVideoMeteringPayload_AppliesUsageMetadata(t *testing.T) {
	result := &VideoGenerationResult{
		ID: "task-2", Model: "m", Status: TaskStatusSucceeded,
		Metadata: map[string]interface{}{},
	}
	md := &UsageMetadata{
		OrganizationName: "org-1",
		ProductName:      "prod-1",
		TraceID:          "trace-1",
	}
	payload := buildVideoMeteringPayload(result, metering.SubtypeEdit, 5, usageMetadataToMap(md), false, time.Now())
	require.NotNil(t, payload)
	assert.Equal(t, "org-1", payload.OrganizationName)
	assert.Equal(t, "prod-1", payload.ProductName)
	assert.Equal(t, "trace-1", payload.TraceID)
	assert.Equal(t, metering.SubtypeEdit, payload.OperationSubtype)
}

func TestBuildVideoMeteringPayload_CustomMetadataOverridesSubtype(t *testing.T) {
	result := &VideoGenerationResult{
		ID: "task-3", Model: "m", Status: TaskStatusSucceeded,
		Metadata: map[string]interface{}{},
	}
	md := &UsageMetadata{
		Custom: map[string]interface{}{"operationSubtype": "extend"},
	}
	payload := buildVideoMeteringPayload(result, metering.SubtypeGeneration, 5, usageMetadataToMap(md), false, time.Now())
	require.NotNil(t, payload)
	assert.Equal(t, metering.SubtypeExtend, payload.OperationSubtype)
}

func TestUsageMetadataToMap_NilReturnsNil(t *testing.T) {
	assert.Nil(t, usageMetadataToMap(nil))
}

func TestUsageMetadataToMap_PopulatesAllFields(t *testing.T) {
	retry := 2
	score := 0.95
	md := &UsageMetadata{
		OrganizationName:     "org",
		ProductName:          "prod",
		TaskType:             "video-gen",
		Agent:                "agent-x",
		SubscriptionID:       "sub-1",
		TraceID:              "trace-1",
		ParentTransactionID:  "parent-1",
		TraceType:            "type-x",
		TraceName:            "name-x",
		TicketID:             "FRONT-1544",
		Environment:          "prod",
		Region:               "us-east",
		RetryNumber:          &retry,
		CredentialAlias:      "creds-1",
		TaskID:               "task-1",
		ResponseQualityScore: &score,
		VideoJobID:           "vid-1",
		AudioJobID:           "aud-1",
		Custom:               map[string]interface{}{"customKey": "customVal"},
	}

	out := usageMetadataToMap(md)
	assert.Equal(t, "org", out["organizationName"])
	assert.Equal(t, "prod", out["productName"])
	assert.Equal(t, "video-gen", out["taskType"])
	assert.Equal(t, "trace-1", out["traceId"])
	assert.Equal(t, "name-x", out["traceName"])
	assert.Equal(t, "FRONT-1544", out["ticketId"])
	assert.Equal(t, "us-east", out["region"])
	assert.Equal(t, float64(2), out["retryNumber"])
	assert.Equal(t, 0.95, out["responseQualityScore"])
	assert.Equal(t, "vid-1", out["videoJobId"])
	assert.NotContains(t, out, "taskId")
	assert.NotContains(t, out, "audioJobId")
	assert.Equal(t, "customVal", out["customKey"])
}
