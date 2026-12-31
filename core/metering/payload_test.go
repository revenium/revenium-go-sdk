package metering

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewPayload_Defaults(t *testing.T) {
	p := NewPayload(OperationChat, "gpt-4", "OPENAI").Build()

	assert.Equal(t, "END", p.StopReason)
	assert.Equal(t, "AI", p.CostType)
	assert.Equal(t, "CHAT", p.OperationType)
	assert.Equal(t, "gpt-4", p.Model)
	assert.Equal(t, "OPENAI", p.Provider)
	assert.Equal(t, MiddlewareSource, p.MiddlewareSource)
	assert.NotEmpty(t, p.TransactionID)
	assert.NotEmpty(t, p.IdempotencyKey)
	assert.NotEqual(t, p.TransactionID, p.IdempotencyKey)
	assert.Equal(t, int64(0), p.InputTokenCount)
	assert.Equal(t, int64(0), p.OutputTokenCount)
	assert.Equal(t, int64(0), p.ReasoningTokenCount)
}

func TestPayloadBuilder_Chain(t *testing.T) {
	now := time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC)
	dur := 500 * time.Millisecond
	firstToken := now.Add(100 * time.Millisecond)

	p := NewPayload(OperationChat, "claude-3", "Anthropic").
		WithTiming(now, dur).
		WithTokens(100, 200, 300).
		WithReasoningTokens(50, 10, 20).
		WithStreaming(true, 100, &firstToken).
		WithStopReason("TOKEN_LIMIT").
		WithModelSource("ANTHROPIC").
		WithSystemFingerprint("fp_abc123").
		WithTemperature(0.7).
		Build()

	assert.Equal(t, "TOKEN_LIMIT", p.StopReason)
	assert.True(t, p.IsStreamed)
	assert.Equal(t, int64(100), p.InputTokenCount)
	assert.Equal(t, int64(200), p.OutputTokenCount)
	assert.Equal(t, int64(300), p.TotalTokenCount)
	assert.Equal(t, int64(50), p.ReasoningTokenCount)
	assert.Equal(t, int64(10), p.CacheCreationTokenCount)
	assert.Equal(t, int64(20), p.CacheReadTokenCount)
	assert.Equal(t, int64(100), p.TimeToFirstToken)
	assert.Equal(t, "fp_abc123", p.SystemFingerprint)
	assert.Equal(t, "ANTHROPIC", p.ModelSource)
	assert.Equal(t, 0.7, *p.Temperature)
	assert.Equal(t, "2025-01-01T12:00:00Z", p.RequestTime)
	assert.Equal(t, "2025-01-01T12:00:00Z", p.CompletionStartTime)
	assert.Equal(t, int64(500), p.RequestDuration)
}

func TestPayloadBuilder_WithError(t *testing.T) {
	p := NewPayload(OperationChat, "gpt-4", "OPENAI").
		WithError("connection timeout").
		Build()

	assert.Equal(t, "ERROR", p.StopReason)
	assert.Equal(t, "connection timeout", p.ErrorReason)
}

func TestPayloadBuilder_JSONWireFormat(t *testing.T) {
	p := NewPayload(OperationChat, "gpt-4", "OPENAI").
		WithTiming(time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC), time.Second).
		WithTokens(10, 20, 30).
		Build()

	data, err := json.Marshal(p)
	require.NoError(t, err)

	var m map[string]interface{}
	require.NoError(t, json.Unmarshal(data, &m))

	assert.Equal(t, "END", m["stopReason"])
	assert.Equal(t, "AI", m["costType"])
	assert.Equal(t, "CHAT", m["operationType"])
	assert.Equal(t, float64(10), m["inputTokenCount"])
	assert.Equal(t, float64(20), m["outputTokenCount"])
	assert.Equal(t, float64(0), m["reasoningTokenCount"])
	assert.Equal(t, float64(0), m["cacheCreationTokenCount"])
	assert.Equal(t, float64(0), m["cacheReadTokenCount"])
	assert.Equal(t, float64(30), m["totalTokenCount"])
	assert.Equal(t, "gpt-4", m["model"])
	assert.Equal(t, "revenium-go-sdk", m["middlewareSource"])
	assert.Equal(t, "2025-01-01T12:00:00Z", m["requestTime"])
	assert.Equal(t, float64(0), m["timeToFirstToken"])

	_, hasSystemFingerprint := m["systemFingerprint"]
	assert.False(t, hasSystemFingerprint, "empty systemFingerprint should be omitted")

	_, hasIdempotencyKey := m["idempotencyKey"]
	assert.False(t, hasIdempotencyKey, "idempotencyKey must not appear in JSON body")
}

func TestPayloadBuilder_ImageBilling(t *testing.T) {
	p := NewPayload(OperationImage, "flux/dev", "fal_ai").
		WithImageBilling(4, 4).
		Build()

	assert.Equal(t, "IMAGE", p.OperationType)
	assert.Equal(t, 4, *p.ActualImageCount)
	assert.Equal(t, 4, *p.RequestedImageCount)
}

func TestPayloadBuilder_VideoDuration(t *testing.T) {
	p := NewPayload(OperationVideo, "gen3a_turbo", "runway").
		WithVideoDuration(5.0, 10.0).
		Build()

	assert.Equal(t, "VIDEO", p.OperationType)
	assert.Equal(t, 5.0, *p.DurationSeconds)
	assert.Equal(t, 10.0, *p.RequestedDurationSeconds)
}

func TestPayloadBuilder_IdempotencyKeyOverride(t *testing.T) {
	p := NewPayload(OperationChat, "gpt-4", "OPENAI").
		WithIdempotencyKey("my-custom-key").
		Build()
	assert.Equal(t, "my-custom-key", p.IdempotencyKey)
}

func TestPayloadBuilder_EmptyIdempotencyKeyIgnored(t *testing.T) {
	p := NewPayload(OperationChat, "gpt-4", "OPENAI").
		WithIdempotencyKey("").
		Build()
	assert.NotEmpty(t, p.IdempotencyKey)
}

func TestApplyMetadata_IdempotencyKey(t *testing.T) {
	p := NewPayload(OperationChat, "gpt-4", "OPENAI").Build()
	ApplyMetadata(p, map[string]interface{}{
		"idempotencyKey": "meta-key-456",
	})
	assert.Equal(t, "meta-key-456", p.IdempotencyKey)
}

func TestPayloadBuilder_AgenticJobWireFormat(t *testing.T) {
	agenticJobKeys := []string{"agenticJobId", "agenticJobName", "agenticJobType", "agenticJobVersion"}

	tests := []struct {
		name string
		set  func(*MeteringPayload)
		// want maps a JSON key to its expected value. Any key in
		// agenticJobKeys absent from want must be absent from the JSON body.
		want map[string]string
	}{
		{
			name: "all four set",
			set: func(p *MeteringPayload) {
				p.AgenticJobID = "job-abc.123_x"
				p.AgenticJobName = "nightly summarization"
				p.AgenticJobType = "batch-summarize"
				p.AgenticJobVersion = "v2.1.0"
			},
			want: map[string]string{
				"agenticJobId":      "job-abc.123_x",
				"agenticJobName":    "nightly summarization",
				"agenticJobType":    "batch-summarize",
				"agenticJobVersion": "v2.1.0",
			},
		},
		{
			name: "none set",
			set:  func(p *MeteringPayload) {},
			want: map[string]string{},
		},
		{
			name: "id only",
			set: func(p *MeteringPayload) {
				p.AgenticJobID = "job-solo"
			},
			want: map[string]string{"agenticJobId": "job-solo"},
		},
		{
			name: "type preserved verbatim - the backend lowercases on ingest",
			set: func(p *MeteringPayload) {
				p.AgenticJobID = "job-mixed"
				p.AgenticJobType = "Batch-Summarize"
			},
			want: map[string]string{
				"agenticJobId":   "job-mixed",
				"agenticJobType": "Batch-Summarize",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPayload(OperationChat, "gpt-4", "OPENAI").Build()
			tt.set(p)

			data, err := json.Marshal(p)
			require.NoError(t, err)

			var m map[string]interface{}
			require.NoError(t, json.Unmarshal(data, &m))

			for _, key := range agenticJobKeys {
				if want, ok := tt.want[key]; ok {
					assert.Equal(t, want, m[key], "%s should serialize verbatim", key)
					continue
				}
				_, present := m[key]
				assert.False(t, present, "unset %s must be absent from the body, not an empty string", key)
			}
		})
	}
}

func TestPayloadBuilder_OperationSubtype(t *testing.T) {
	tests := []struct {
		name string
		op   OperationType
		set  string
		want string
	}{
		{"image generation", OperationImage, SubtypeGeneration, "generation"},
		{"audio tts", OperationAudio, SubtypeTTS, "tts"},
		{"video extend", OperationVideo, SubtypeExtend, "extend"},
		{"normalized case and whitespace", OperationImage, "  Edit ", "edit"},
		{"empty is a no-op", OperationAudio, "", ""},
		{"value outside the modality vocabulary is dropped", OperationAudio, "speech_synthesis", ""},
		{"image value on a video payload is dropped", OperationVideo, SubtypeVariation, ""},
		{"chat never carries a subtype", OperationChat, SubtypeGeneration, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPayload(tt.op, "m", "PROVIDER").WithOperationSubtype(tt.set).Build()
			assert.Equal(t, tt.want, p.OperationSubtype)

			data, err := json.Marshal(p)
			require.NoError(t, err)
			var m map[string]interface{}
			require.NoError(t, json.Unmarshal(data, &m))
			got, present := m["operationSubtype"]
			if tt.want == "" {
				assert.False(t, present, "empty operationSubtype must be omitted from the wire body")
				return
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestPayloadBuilder_CacheCreationByTTLWireFormat(t *testing.T) {
	fiveMinute, oneHour := int64(0), int64(12603)
	p := NewPayload(OperationChat, "claude-haiku-4-5", "Anthropic").
		WithReasoningTokens(0, 12603, 0).
		WithCacheCreationByTTL(&fiveMinute, &oneHour).
		Build()

	data, err := json.Marshal(p)
	require.NoError(t, err)

	var m map[string]interface{}
	require.NoError(t, json.Unmarshal(data, &m))

	assert.Equal(t, float64(12603), m["cacheCreationTokenCount"])
	assert.Equal(t, float64(12603), m["cacheCreation1hTokenCount"])
	assert.Equal(t, float64(0), m["cacheCreation5mTokenCount"], "a reported zero bucket is real data and must be sent")
}

func TestPayloadBuilder_CacheCreationByTTLOmitsUnreportedBuckets(t *testing.T) {
	fiveMinute := int64(200)
	p := NewPayload(OperationChat, "claude-haiku-4-5", "Anthropic").
		WithCacheCreationByTTL(&fiveMinute, nil).
		Build()

	data, err := json.Marshal(p)
	require.NoError(t, err)

	var m map[string]interface{}
	require.NoError(t, json.Unmarshal(data, &m))

	assert.Equal(t, float64(200), m["cacheCreation5mTokenCount"])
	assert.NotContains(t, m, "cacheCreation1hTokenCount")
}

func TestNewPayload_OmitsCacheCreationByTTLByDefault(t *testing.T) {
	data, err := json.Marshal(NewPayload(OperationChat, "gpt-4", "OPENAI").Build())
	require.NoError(t, err)

	var m map[string]interface{}
	require.NoError(t, json.Unmarshal(data, &m))

	assert.NotContains(t, m, "cacheCreation5mTokenCount")
	assert.NotContains(t, m, "cacheCreation1hTokenCount")
	assert.NotContains(t, m, "cacheCreation12hTokenCount")
}

func TestPayloadBuilder_InferenceGeoThePlatformWouldRefuseIsLeftOff(t *testing.T) {
	data, err := json.Marshal(NewPayload(OperationChat, "claude-haiku-4-5", "Anthropic").WithInferenceGeo("us east").Build())
	require.NoError(t, err)

	var m map[string]interface{}
	require.NoError(t, json.Unmarshal(data, &m))

	assert.NotContains(t, m, "inferenceGeo")
}

func TestPayloadBuilder_InferenceGeoReachesCompletionRecordsOnly(t *testing.T) {
	for op, want := range map[OperationType]interface{}{
		OperationChat:  "us",
		OperationImage: nil,
		OperationAudio: nil,
		OperationVideo: nil,
	} {
		data, err := json.Marshal(NewPayload(op, "model", "Provider").WithInferenceGeo("us").Build())
		require.NoError(t, err)

		var m map[string]interface{}
		require.NoError(t, json.Unmarshal(data, &m))

		assert.Equal(t, want, m["inferenceGeo"], op)
	}
}

func TestTwelveHourShareOfCacheWrite(t *testing.T) {
	count := func(n int64) *int64 { return &n }

	for name, tc := range map[string]struct {
		share   *int64
		written int64
		want    *int64
	}{
		"part of the write":       {share: count(1000), written: 1500, want: count(1000)},
		"none of the write":       {share: count(0), written: 1500, want: count(0)},
		"the whole write":         {share: count(1500), written: 1500, want: count(1500)},
		"not reported":            {written: 1500},
		"larger than the write":   {share: count(1501), written: 1500},
		"negative":                {share: count(-1), written: 1500},
		"zero, nothing written":   {share: count(0)},
		"share, nothing written":  {share: count(1000)},
		"zero, negative write":    {share: count(0), written: -1},
		"negative on both counts": {share: count(-2), written: -1},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, TwelveHourShareOfCacheWrite(tc.share, tc.written))
		})
	}
}
