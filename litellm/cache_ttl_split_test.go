package litellm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/revenium/revenium-go-sdk/core/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func claudeResponseWithUsage(usage string) string {
	return `{
		"id": "chatcmpl-litellm-ttl",
		"object": "chat.completion",
		"created": 1700000000,
		"model": "anthropic/claude-sonnet-4-20250514",
		"choices": [{"index": 0, "message": {"role": "assistant", "content": "ok"}, "finish_reason": "stop"}],
		"usage": ` + usage + `
	}`
}

func meterOneClaudeCall(t *testing.T, usage string) map[string]interface{} {
	t.Helper()
	proxy := newJSONProxy(t, "/chat/completions", claudeResponseWithUsage(usage))
	defer proxy.Close()
	mock := testutil.NewMockMeteringServer()
	defer mock.Close()
	r := newTestLiteLLM(t, proxy.URL, mock.URL())
	defer r.Close()

	_, err := r.Chat().Completions().New(context.Background(), ChatCompletionRequest{
		Model:    "anthropic/claude-sonnet-4-20250514",
		Messages: []ChatMessage{{Role: "user", Content: "hello"}},
	})
	require.NoError(t, err)
	return singlePayload(t, r, mock)
}

func TestCompletionsSendsClaudeCacheWriteSplitByTTL(t *testing.T) {
	payload := meterOneClaudeCall(t, `{
		"prompt_tokens": 5120, "completion_tokens": 128, "total_tokens": 5248,
		"cache_creation_input_tokens": 4096,
		"prompt_tokens_details": {
			"cached_tokens": 768,
			"cache_creation_tokens": 4096,
			"cache_creation_token_details": {"ephemeral_5m_input_tokens": 1024, "ephemeral_1h_input_tokens": 3072}
		}
	}`)

	assert.Equal(t, float64(4096), payload["cacheCreationTokenCount"])
	assert.Equal(t, float64(1024), payload["cacheCreation5mTokenCount"])
	assert.Equal(t, float64(3072), payload["cacheCreation1hTokenCount"])
}

func TestCompletionsLeavesOutTheTTLBucketLiteLLMDidNotReport(t *testing.T) {
	payload := meterOneClaudeCall(t, `{
		"prompt_tokens": 5120, "completion_tokens": 128, "total_tokens": 5248,
		"prompt_tokens_details": {
			"cache_creation_tokens": 4096,
			"cache_creation_token_details": {"ephemeral_1h_input_tokens": 4096}
		}
	}`)

	assert.Equal(t, float64(4096), payload["cacheCreation1hTokenCount"])
	assert.NotContains(t, payload, "cacheCreation5mTokenCount")
}

func TestCompletionsSendsAReportedZeroBucketAsZero(t *testing.T) {
	payload := meterOneClaudeCall(t, `{
		"prompt_tokens": 5120, "completion_tokens": 128, "total_tokens": 5248,
		"prompt_tokens_details": {
			"cache_creation_tokens": 4096,
			"cache_creation_token_details": {"ephemeral_5m_input_tokens": 0, "ephemeral_1h_input_tokens": 4096}
		}
	}`)

	assert.Equal(t, float64(0), payload["cacheCreation5mTokenCount"])
	assert.Equal(t, float64(4096), payload["cacheCreation1hTokenCount"])
}

func TestCompletionsWithoutTheSplitSendsOnlyTheTotal(t *testing.T) {
	payload := meterOneClaudeCall(t, `{
		"prompt_tokens": 5120, "completion_tokens": 128, "total_tokens": 5248,
		"prompt_tokens_details": {"cache_creation_tokens": 4096}
	}`)

	assert.Equal(t, float64(4096), payload["cacheCreationTokenCount"])
	assert.NotContains(t, payload, "cacheCreation5mTokenCount")
	assert.NotContains(t, payload, "cacheCreation1hTokenCount")
}

func TestStreamingSendsClaudeCacheWriteSplitByTTL(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, err := w.Write([]byte(
			"data: {\"id\":\"resp-stream-ttl\",\"model\":\"anthropic/claude-sonnet-4-20250514\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\n" +
				"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":5120,\"completion_tokens\":128,\"total_tokens\":5248," +
				"\"prompt_tokens_details\":{\"cache_creation_tokens\":4096,\"cache_creation_token_details\":{\"ephemeral_5m_input_tokens\":96,\"ephemeral_1h_input_tokens\":4000}}}}\n\n" +
				"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":5120,\"completion_tokens\":128,\"total_tokens\":5248}}\n\n" +
				"data: [DONE]\n\n"))
		assert.NoError(t, err)
	}))
	defer proxy.Close()
	mock := testutil.NewMockMeteringServer()
	defer mock.Close()
	r := newTestLiteLLM(t, proxy.URL, mock.URL())
	defer r.Close()

	stream, err := r.Chat().Completions().NewStreaming(context.Background(), ChatCompletionRequest{
		Model:    "anthropic/claude-sonnet-4-20250514",
		Messages: []ChatMessage{{Role: "user", Content: "hello"}},
	})
	require.NoError(t, err)
	for stream.Next() {
	}
	require.NoError(t, stream.Err())
	require.NoError(t, stream.Close())

	payload := singlePayload(t, r, mock)
	assert.Equal(t, float64(4096), payload["cacheCreationTokenCount"])
	assert.Equal(t, float64(96), payload["cacheCreation5mTokenCount"])
	assert.Equal(t, float64(4000), payload["cacheCreation1hTokenCount"])
}

const bridgedModel = "gpt-6.1-sol"

func bridgedUsageJSON(splitByTTL, extra string) string {
	details := `"cached_tokens":0,"cache_write_tokens":1500,"cache_creation_tokens":1500`
	if splitByTTL != "" {
		details += `,"cache_creation_token_details":` + splitByTTL
	}
	return `{"prompt_tokens":2000,"completion_tokens":10,"total_tokens":2010,` +
		`"completion_tokens_details":{"reasoning_tokens":0},"prompt_tokens_details":{` + details + `}` + extra + `}`
}

func twelveHourSplit(twelveHour int) string {
	return fmt.Sprintf(`{"ephemeral_30m_input_tokens":500,"ephemeral_12h_input_tokens":%d}`, twelveHour)
}

func bridgedCounts(overrides map[string]interface{}) map[string]interface{} {
	counts := map[string]interface{}{
		"inputTokenCount":         float64(500),
		"outputTokenCount":        float64(10),
		"totalTokenCount":         float64(2010),
		"reasoningTokenCount":     float64(0),
		"cacheReadTokenCount":     float64(0),
		"cacheCreationTokenCount": float64(1500),
	}
	for name, count := range overrides {
		counts[name] = count
	}
	return counts
}

func tokenCountsOf(payload map[string]interface{}) map[string]interface{} {
	counts := map[string]interface{}{}
	for name, value := range payload {
		if strings.HasSuffix(name, "TokenCount") {
			counts[name] = value
		}
	}
	return counts
}

func meterOneBridgedCall(t *testing.T, usage string) map[string]interface{} {
	t.Helper()
	proxy := newJSONProxy(t, "/chat/completions", `{"id":"chatcmpl-bridge","object":"chat.completion","created":1700000000,"model":"`+bridgedModel+`",`+
		`"choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],"usage":`+usage+`}`)
	defer proxy.Close()
	mock := testutil.NewMockMeteringServer()
	defer mock.Close()
	r := newTestLiteLLM(t, proxy.URL, mock.URL())
	defer r.Close()

	_, err := r.Chat().Completions().New(context.Background(), ChatCompletionRequest{
		Model:    bridgedModel,
		Messages: []ChatMessage{{Role: "user", Content: "hello"}},
	})
	require.NoError(t, err)
	return singlePayload(t, r, mock)
}

func meterOneBridgedStream(t *testing.T, usages ...string) map[string]interface{} {
	t.Helper()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		events := `data: {"id":"chatcmpl-bridge","model":"` + bridgedModel + `","choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":"stop"}]}` + "\n\n"
		for _, usage := range usages {
			events += `data: {"choices":[],"usage":` + usage + "}\n\n"
		}
		_, err := w.Write([]byte(events + "data: [DONE]\n\n"))
		assert.NoError(t, err)
	}))
	defer proxy.Close()
	mock := testutil.NewMockMeteringServer()
	defer mock.Close()
	r := newTestLiteLLM(t, proxy.URL, mock.URL())
	defer r.Close()

	stream, err := r.Chat().Completions().NewStreaming(context.Background(), ChatCompletionRequest{
		Model:    bridgedModel,
		Messages: []ChatMessage{{Role: "user", Content: "hello"}},
	})
	require.NoError(t, err)
	for stream.Next() {
	}
	require.NoError(t, stream.Err())
	require.NoError(t, stream.Close())
	return singlePayload(t, r, mock)
}

type twelveHourCase struct {
	name       string
	usage      string
	wantCounts map[string]interface{}
}

func twelveHourCases() []twelveHourCase {
	sent := func(twelveHour int) map[string]interface{} {
		return bridgedCounts(map[string]interface{}{"cacheCreation12hTokenCount": float64(twelveHour)})
	}
	leftOut := bridgedCounts(nil)
	return []twelveHourCase{
		{name: "part of the write", usage: bridgedUsageJSON(twelveHourSplit(1000), ""), wantCounts: sent(1000)},
		{name: "the whole write", usage: bridgedUsageJSON(twelveHourSplit(1500), ""), wantCounts: sent(1500)},
		{name: "a reported zero", usage: bridgedUsageJSON(twelveHourSplit(0), ""), wantCounts: sent(0)},
		{name: "larger than the write", usage: bridgedUsageJSON(twelveHourSplit(1501), ""), wantCounts: leftOut},
		{name: "negative", usage: bridgedUsageJSON(twelveHourSplit(-1), ""), wantCounts: leftOut},
		{name: "no split", usage: bridgedUsageJSON("", ""), wantCounts: leftOut},
		{name: "split without a 12-hour count", usage: bridgedUsageJSON(`{"ephemeral_30m_input_tokens":1500}`, ""), wantCounts: leftOut},
		{
			name:       "beside a top-level write",
			usage:      bridgedUsageJSON(twelveHourSplit(1000), `,"cache_creation_input_tokens":1500`),
			wantCounts: leftOut,
		},
		{
			name: "nothing written",
			usage: `{"prompt_tokens":2000,"completion_tokens":10,"total_tokens":2010,` +
				`"prompt_tokens_details":{"cache_write_tokens":0,"cache_creation_token_details":{"ephemeral_12h_input_tokens":0}}}`,
			wantCounts: bridgedCounts(map[string]interface{}{"inputTokenCount": float64(2000), "cacheCreationTokenCount": float64(0)}),
		},
	}
}

func TestCompletionsSendsTheTwelveHourPartOfAnOpenAICacheWrite(t *testing.T) {
	for _, tc := range twelveHourCases() {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.wantCounts, tokenCountsOf(meterOneBridgedCall(t, tc.usage)))
		})
	}
}

func TestStreamingSendsTheTwelveHourPartOfAnOpenAICacheWrite(t *testing.T) {
	for _, tc := range twelveHourCases() {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.wantCounts, tokenCountsOf(meterOneBridgedStream(t, tc.usage)))
		})
	}
}

func TestStreamingKeepsTheTwelveHourCountALaterChunkLeavesOut(t *testing.T) {
	payload := meterOneBridgedStream(t,
		bridgedUsageJSON(twelveHourSplit(1000), ""),
		bridgedUsageJSON("", ""),
	)

	assert.Equal(t, bridgedCounts(map[string]interface{}{"cacheCreation12hTokenCount": float64(1000)}), tokenCountsOf(payload))
}

func TestStreamingRecordsTheLastOfTwoTwelveHourCounts(t *testing.T) {
	payload := meterOneBridgedStream(t,
		bridgedUsageJSON(twelveHourSplit(400), ""),
		bridgedUsageJSON(twelveHourSplit(1000), ""),
	)

	assert.Equal(t, bridgedCounts(map[string]interface{}{"cacheCreation12hTokenCount": float64(1000)}), tokenCountsOf(payload))
}

func TestStreamingLeavesOutTheTwelveHourCountOfAWriteALaterChunkReplacesAtTheTopLevel(t *testing.T) {
	topLevelWrite := `{"prompt_tokens":2000,"completion_tokens":10,"total_tokens":2010,"cache_creation_input_tokens":1200}`

	payload := meterOneBridgedStream(t, bridgedUsageJSON(twelveHourSplit(1000), ""), topLevelWrite)

	assert.Equal(t, bridgedCounts(map[string]interface{}{"inputTokenCount": float64(800), "cacheCreationTokenCount": float64(1200)}), tokenCountsOf(payload))
}

func TestStreamingChecksTheTwelveHourCountAgainstTheFinalWrite(t *testing.T) {
	smallerWrite := `{"prompt_tokens":2000,"completion_tokens":10,"total_tokens":2010,` +
		`"prompt_tokens_details":{"cache_write_tokens":800,"cache_creation_tokens":800}}`

	payload := meterOneBridgedStream(t, bridgedUsageJSON(twelveHourSplit(1000), ""), smallerWrite)

	assert.Equal(t, bridgedCounts(map[string]interface{}{"inputTokenCount": float64(1200), "cacheCreationTokenCount": float64(800)}), tokenCountsOf(payload))
}

func TestProxyReportedCostIsKeptBesideTheTwelveHourCount(t *testing.T) {
	usage := bridgedUsageJSON(twelveHourSplit(1000), `,"cost":0.00735`)

	for name, meter := range map[string]func(*testing.T) map[string]interface{}{
		"plain":    func(t *testing.T) map[string]interface{} { return meterOneBridgedCall(t, usage) },
		"streamed": func(t *testing.T) map[string]interface{} { return meterOneBridgedStream(t, usage) },
	} {
		t.Run(name, func(t *testing.T) {
			payload := meter(t)

			assert.InDelta(t, 0.00735, payload["totalCost"], 1e-12)
			assert.Equal(t, float64(1000), payload["cacheCreation12hTokenCount"])
		})
	}
}
