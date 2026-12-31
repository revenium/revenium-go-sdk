package litellm

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/revenium/revenium-go-sdk/core/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const aliasModel = "team-fast"

const (
	fullUsage = `{"prompt_tokens":2000,"completion_tokens":10,"total_tokens":2010,` +
		`"completion_tokens_details":{"reasoning_tokens":4},"prompt_tokens_details":{"cached_tokens":100,` +
		`"cache_write_tokens":1500,"cache_creation_tokens":1500,"cache_creation_token_details":{"ephemeral_12h_input_tokens":1000}}}`
	claudeSplitUsage = `{"prompt_tokens":2000,"completion_tokens":10,"total_tokens":2010,"cache_creation_input_tokens":1500,` +
		`"prompt_tokens_details":{"cache_creation_token_details":{"ephemeral_5m_input_tokens":1000,"ephemeral_1h_input_tokens":500}}}`
)

func fullCounts(overrides map[string]interface{}) map[string]interface{} {
	counts := bridgedCounts(map[string]interface{}{
		"reasoningTokenCount":        float64(4),
		"cacheReadTokenCount":        float64(100),
		"cacheCreation12hTokenCount": float64(1000),
	})
	return overridden(counts, overrides)
}

func splitCounts(overrides map[string]interface{}) map[string]interface{} {
	counts := bridgedCounts(map[string]interface{}{
		"inputTokenCount":           float64(2000),
		"cacheCreation5mTokenCount": float64(1000),
		"cacheCreation1hTokenCount": float64(500),
	})
	return overridden(counts, overrides)
}

func overridden(counts, overrides map[string]interface{}) map[string]interface{} {
	for name, count := range overrides {
		if count == nil {
			delete(counts, name)
			continue
		}
		counts[name] = float64(count.(int))
	}
	return counts
}

func withOutput(counts map[string]interface{}, output float64) map[string]interface{} {
	counts["outputTokenCount"] = output
	return counts
}

func changed(t *testing.T, usage string, replacements ...string) string {
	t.Helper()
	for i := 0; i < len(replacements); i += 2 {
		require.Contains(t, usage, replacements[i])
		usage = strings.Replace(usage, replacements[i], replacements[i+1], 1)
	}
	return usage
}

type oddCountCase struct {
	name       string
	usage      string
	wantCounts map[string]interface{}
}

func oneBadCountCases(t *testing.T) []oddCountCase {
	full := func(replacements ...string) string { return changed(t, fullUsage, replacements...) }
	split := func(replacements ...string) string { return changed(t, claudeSplitUsage, replacements...) }
	want := func(overrides map[string]interface{}) map[string]interface{} { return fullCounts(overrides) }
	return []oddCountCase{
		{"prompt", full(`"prompt_tokens":2000`, `"prompt_tokens":1000.5`), want(map[string]interface{}{"inputTokenCount": 0})},
		{"completion", full(`"completion_tokens":10`, `"completion_tokens":"10"`), want(map[string]interface{}{"outputTokenCount": 0})},
		{"total", full(`"total_tokens":2010`, `"total_tokens":true`), want(map[string]interface{}{"totalTokenCount": 0})},
		{"reasoning", full(`"reasoning_tokens":4`, `"reasoning_tokens":{}`), want(map[string]interface{}{"reasoningTokenCount": 0})},
		{"cached", full(`"cached_tokens":100`, `"cached_tokens":[]`), want(map[string]interface{}{"cacheReadTokenCount": 0})},
		{"cached with a top-level read", full(`"cached_tokens":100`, `"cached_tokens":1.5`, `"total_tokens":2010`, `"total_tokens":2010,"cache_read_input_tokens":70`),
			want(map[string]interface{}{"cacheReadTokenCount": 70})},
		{"top-level read", full(`"total_tokens":2010`, `"total_tokens":2010,"cache_read_input_tokens":1.5`), want(nil)},
		{"top-level write", full(`"total_tokens":2010`, `"total_tokens":2010,"cache_creation_input_tokens":1.5`), want(nil)},
		{"nested creation", full(`"cache_creation_tokens":1500`, `"cache_creation_tokens":1e30`), want(nil)},
		{"cache write beside nested creation", full(`"cache_write_tokens":1500`, `"cache_write_tokens":1500.5`),
			want(map[string]interface{}{"inputTokenCount": 2000, "cacheCreation12hTokenCount": nil})},
		{"cache write alone", full(`"cache_write_tokens":1500,"cache_creation_tokens":1500`, `"cache_write_tokens":1500.5`),
			want(map[string]interface{}{"inputTokenCount": 2000, "cacheCreationTokenCount": 0, "cacheCreation12hTokenCount": nil})},
		{"twelve hour", full(`"ephemeral_12h_input_tokens":1000`, `"ephemeral_12h_input_tokens":1000.5`),
			want(map[string]interface{}{"cacheCreation12hTokenCount": nil})},
		{"five minute", split(`"ephemeral_5m_input_tokens":1000`, `"ephemeral_5m_input_tokens":1000.5`),
			splitCounts(map[string]interface{}{"cacheCreation5mTokenCount": nil})},
		{"one hour", split(`"ephemeral_1h_input_tokens":500`, `"ephemeral_1h_input_tokens":"500"`),
			splitCounts(map[string]interface{}{"cacheCreation1hTokenCount": nil})},
		{"mixed-case key", full(`"prompt_tokens":2000`, `"Prompt_Tokens":1000.5`), want(map[string]interface{}{"inputTokenCount": 0})},
		{"negative decimal beside a bad count", full(`"completion_tokens":10`, `"completion_tokens":-5.0`, `"total_tokens":2010`, `"total_tokens":1.5`),
			want(map[string]interface{}{"outputTokenCount": -5, "totalTokenCount": 0})},
		{"large count beside a bad one", full(`"completion_tokens":10`, `"completion_tokens":9223372036854775807`, `"total_tokens":2010`, `"total_tokens":1.5`),
			withOutput(want(map[string]interface{}{"totalTokenCount": 0}), math.MaxInt64)},
		{"the largest exact decimal", full(`"completion_tokens":10`, `"completion_tokens":9007199254740992.0`),
			withOutput(want(nil), 1<<53)},
	}
}

func usageChunk(usage string) string {
	return `"usage":` + usage
}

func groqChunk(usage string) string {
	return `"x_groq":{"usage":` + usage + `}`
}

func chunkEvents(chunks ...string) string {
	events := ""
	for _, chunk := range chunks {
		events += `data: {"choices":[],` + chunk + "}\n\n"
	}
	return events + "data: [DONE]\n\n"
}

func meterChunks(t *testing.T, chunks ...string) map[string]interface{} {
	t.Helper()
	return meterStreamEvents(t, aliasModel, chunkEvents(chunks...))
}

func replyWith(content, usage string) string {
	return `{"id":"chatcmpl-odd","object":"chat.completion","created":1700000000,"model":"` + aliasModel + `",` +
		`"choices":[{"index":0,"message":{"role":"assistant","content":` + content + `},"finish_reason":"stop"}],"usage":` + usage + `}`
}

func completeReply(t *testing.T, body string) (*ChatCompletionResponse, map[string]interface{}, error) {
	t.Helper()
	proxy := newJSONProxy(t, "/chat/completions", body)
	defer proxy.Close()
	mock := testutil.NewMockMeteringServer()
	defer mock.Close()
	r := newTestLiteLLM(t, proxy.URL, mock.URL())
	defer r.Close()

	resp, err := r.Chat().Completions().New(context.Background(), ChatCompletionRequest{
		Model:    aliasModel,
		Messages: []ChatMessage{{Role: "user", Content: "hello"}},
	})
	return resp, singlePayload(t, r, mock), err
}

func TestCompletionsReturnsTheAnswerWhenATokenCountIsNotAWholeNumber(t *testing.T) {
	for _, value := range []string{`1000.5`, `"1000"`, `true`, `{}`, `[]`, `1e30`, `1e400`, `1e18`, `9223372036854775808`} {
		t.Run(value, func(t *testing.T) {
			usage := changed(t, fullUsage, `"prompt_tokens":2000`, `"prompt_tokens":`+value)

			resp, payload, err := completeReply(t, replyWith(`"hi"`, usage))

			require.NoError(t, err)
			assert.Equal(t, "hi", resp.Choices[0].Message.Content)
			assert.Zero(t, resp.Usage.PromptTokens)
			assert.Equal(t, fullCounts(map[string]interface{}{"inputTokenCount": 0}), tokenCountsOf(payload))
		})
	}
}

func TestCompletionsReadsAWholeNumberWrittenAsADecimal(t *testing.T) {
	for _, value := range []string{`2000.0`, `2e3`} {
		t.Run(value, func(t *testing.T) {
			warnings := testutil.RecordWarnings(t)

			resp, payload, err := completeReply(t, replyWith(`"hi"`, changed(t, fullUsage, `"prompt_tokens":2000`, `"prompt_tokens":`+value)))

			require.NoError(t, err)
			assert.Equal(t, int64(2000), resp.Usage.PromptTokens)
			assert.Equal(t, fullCounts(nil), tokenCountsOf(payload))
			assert.NotContains(t, warnings.Joined(), "whole numbers")
		})
	}
}

func TestCompletionsLeavesOutOnlyTheBadCount(t *testing.T) {
	for _, tt := range oneBadCountCases(t) {
		t.Run(tt.name, func(t *testing.T) {
			_, payload, err := completeReply(t, replyWith(`"hi"`, tt.usage))

			require.NoError(t, err)
			assert.Equal(t, tt.wantCounts, tokenCountsOf(payload))
		})
	}
}

func TestStreamingLeavesOutOnlyTheBadCount(t *testing.T) {
	for _, tt := range oneBadCountCases(t) {
		t.Run(tt.name+"/usage", func(t *testing.T) {
			assert.Equal(t, tt.wantCounts, tokenCountsOf(meterChunks(t, usageChunk(tt.usage))))
		})
		t.Run(tt.name+"/x_groq", func(t *testing.T) {
			assert.Equal(t, tt.wantCounts, tokenCountsOf(meterChunks(t, groqChunk(tt.usage))))
		})
	}
}

func TestStreamingSkipsTheTotalsWhenNeitherPromptNorCompletionIsLeftAboveZero(t *testing.T) {
	usage := changed(t, fullUsage, `"prompt_tokens":2000`, `"prompt_tokens":1.5`, `"completion_tokens":10`, `"completion_tokens":1.5`)

	payload := meterChunks(t, usageChunk(usage))

	assert.Equal(t, fullCounts(map[string]interface{}{
		"inputTokenCount": 0, "outputTokenCount": 0, "totalTokenCount": 0, "reasoningTokenCount": 0,
	}), tokenCountsOf(payload))
}

func TestStreamingKeepsAnEarlierCountWhenALaterOneIsBad(t *testing.T) {
	full := func(replacements ...string) string { return changed(t, fullUsage, replacements...) }
	split := func(replacements ...string) string { return changed(t, claudeSplitUsage, replacements...) }
	later := []string{`"completion_tokens":10`, `"completion_tokens":20`, `"total_tokens":2010`, `"total_tokens":2020`}
	laterCounts := map[string]interface{}{"outputTokenCount": 20, "totalTokenCount": 2020}
	claudeShapedBadTotal := `{"prompt_tokens":2000,"completion_tokens":20,"total_tokens":2020.5,"cache_creation_input_tokens":1500}`
	tests := []struct {
		name       string
		first      string
		second     string
		wantCounts map[string]interface{}
	}{
		{"prompt", fullUsage, full(append(later, `"prompt_tokens":2000`, `"prompt_tokens":1.5`)...), fullCounts(laterCounts)},
		{"completion", fullUsage, full(`"completion_tokens":10`, `"completion_tokens":1.5`), fullCounts(nil)},
		{"total", fullUsage, full(`"total_tokens":2010`, `"total_tokens":1.5`), fullCounts(nil)},
		{"twelve hour", fullUsage, full(`"ephemeral_12h_input_tokens":1000`, `"ephemeral_12h_input_tokens":1.5`), fullCounts(nil)},
		{"five minute beside a new one hour", claudeSplitUsage,
			split(`"ephemeral_5m_input_tokens":1000`, `"ephemeral_5m_input_tokens":1.5`, `"ephemeral_1h_input_tokens":500`, `"ephemeral_1h_input_tokens":400`),
			splitCounts(map[string]interface{}{"cacheCreation1hTokenCount": 400})},
		{"five minute without a one hour", claudeSplitUsage,
			split(`"ephemeral_5m_input_tokens":1000,"ephemeral_1h_input_tokens":500`, `"ephemeral_5m_input_tokens":1.5`),
			splitCounts(nil)},
		{"one hour beside a new five minute", claudeSplitUsage,
			split(`"ephemeral_1h_input_tokens":500`, `"ephemeral_1h_input_tokens":1.5`, `"ephemeral_5m_input_tokens":1000`, `"ephemeral_5m_input_tokens":900`),
			splitCounts(map[string]interface{}{"cacheCreation5mTokenCount": 900})},
		{"claude shape after openai shape with a bad total", liteLLMMirroredWriteUsage, claudeShapedBadTotal,
			bridgedCounts(map[string]interface{}{"inputTokenCount": float64(2000), "outputTokenCount": float64(20)})},
		{"openai shape with a bad cache write", liteLLMMirroredWriteUsage,
			changed(t, liteLLMMirroredWriteUsage, `"cache_write_tokens": 1500`, `"cache_write_tokens": 1.5`),
			bridgedCounts(nil)},
		{"completion zero with a bad total", liteLLMMirroredWriteUsage,
			changed(t, liteLLMMirroredWriteUsage, `"completion_tokens": 10`, `"completion_tokens": 0`, `"total_tokens": 2010`, `"total_tokens": 1.5`),
			bridgedCounts(map[string]interface{}{"outputTokenCount": float64(0)})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			payload := meterChunks(t, usageChunk(tt.first), usageChunk(tt.second))

			assert.Equal(t, tt.wantCounts, tokenCountsOf(payload))
		})
	}
}

func TestStreamingLetsAReadableChunkDecideAShapeLeftUnknown(t *testing.T) {
	unreadable := changed(t, liteLLMMirroredWriteUsage, `"cache_write_tokens": 1500`, `"cache_write_tokens": 1.5`)
	tests := []struct {
		name      string
		usages    []string
		wantInput float64
	}{
		{"only the unreadable chunk", []string{unreadable}, 2000},
		{"then openai shape", []string{unreadable, liteLLMMirroredWriteUsage}, 500},
		{"then claude shape", []string{unreadable, topLevelCacheWriteUsage}, 2000},
		{"twice, then openai shape", []string{unreadable, unreadable, liteLLMMirroredWriteUsage}, 500},
		{"claude shape first stays", []string{topLevelCacheWriteUsage, unreadable, liteLLMMirroredWriteUsage}, 2000},
		{"a top-level write beside an unreadable one decides", []string{
			changed(t, unreadable, `"total_tokens": 2010`, `"total_tokens": 2010, "cache_creation_input_tokens": 1500`), liteLLMMirroredWriteUsage}, 2000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			chunks := make([]string, 0, len(tt.usages))
			for _, usage := range tt.usages {
				chunks = append(chunks, usageChunk(usage))
			}

			payload := meterChunks(t, chunks...)

			assert.Equal(t, tt.wantInput, payload["inputTokenCount"])
			assert.Equal(t, float64(1500), payload["cacheCreationTokenCount"])
		})
	}
}

func TestStreamingIgnoresABadCountInTheBlockItDoesNotRead(t *testing.T) {
	bad := groqChunk(changed(t, fullUsage, `"prompt_tokens":2000`, `"prompt_tokens":1.5`))
	smaller := usageChunk(changed(t, fullUsage, `"prompt_tokens":2000`, `"prompt_tokens":1700`))

	t.Run("one chunk", func(t *testing.T) {
		assert.Equal(t, fullCounts(nil), tokenCountsOf(meterChunks(t, usageChunk(fullUsage)+","+bad)))
	})
	t.Run("after an earlier chunk", func(t *testing.T) {
		assert.Equal(t, fullCounts(nil), tokenCountsOf(meterChunks(t, smaller, usageChunk(fullUsage)+","+bad)))
	})
}

func TestStreamingPairsANewWriteWithItsOwnTwelveHourCount(t *testing.T) {
	first := changed(t, fullUsage, `"cache_write_tokens":1500,"cache_creation_tokens":1500`, `"cache_write_tokens":1000,"cache_creation_tokens":1000`,
		`"ephemeral_12h_input_tokens":1000`, `"ephemeral_12h_input_tokens":600`)
	second := changed(t, fullUsage, `"cache_write_tokens":1500`, `"cache_write_tokens":1.5`,
		`"ephemeral_12h_input_tokens":1000`, `"ephemeral_12h_input_tokens":1500`)

	payload := meterChunks(t, usageChunk(first), usageChunk(second))

	assert.Equal(t, fullCounts(map[string]interface{}{"cacheCreation12hTokenCount": 1500}), tokenCountsOf(payload))
}

func TestStreamingDeliversTheTextOfAChunkWithABadCount(t *testing.T) {
	proxy := newJSONProxy(t, "/chat/completions", `data: {"choices":[{"index":0,"delta":{"content":"hi"}}],"usage":{"prompt_tokens":1.5}}`+"\n\ndata: [DONE]\n\n")
	defer proxy.Close()
	mock := testutil.NewMockMeteringServer()
	defer mock.Close()
	r := newTestLiteLLM(t, proxy.URL, mock.URL())
	defer r.Close()

	stream, err := r.Chat().Completions().NewStreaming(context.Background(), ChatCompletionRequest{Model: aliasModel})
	require.NoError(t, err)
	text := ""
	for stream.Next() {
		text += stream.Current().Choices[0].Delta.Content
	}
	require.NoError(t, stream.Close())

	assert.Equal(t, "hi", text)
}

func TestEmbeddingsReturnsTheVectorsWhenATokenCountIsNotAWholeNumber(t *testing.T) {
	tests := []struct {
		name      string
		usage     string
		wantInput float64
		wantTotal float64
	}{
		{"prompt", `{"prompt_tokens":1.5,"total_tokens":12}`, 0, 12},
		{"total", `{"prompt_tokens":12,"total_tokens":"12"}`, 12, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			proxy := newJSONProxy(t, "/embeddings", `{"object":"list","data":[{"object":"embedding","embedding":[0.1,0.2],"index":0}],"model":"m","usage":`+tt.usage+`}`)
			defer proxy.Close()
			mock := testutil.NewMockMeteringServer()
			defer mock.Close()
			r := newTestLiteLLM(t, proxy.URL, mock.URL())
			defer r.Close()

			resp, err := r.Embeddings().New(context.Background(), EmbeddingRequest{Model: "openai/text-embedding-3-small", Input: "hello"})

			require.NoError(t, err)
			assert.Equal(t, []float64{0.1, 0.2}, resp.Data[0].Embedding)
			payload := singlePayload(t, r, mock)
			assert.Equal(t, tt.wantInput, payload["inputTokenCount"])
			assert.Equal(t, tt.wantTotal, payload["totalTokenCount"])
		})
	}
}

func TestRepliesThatFailedForAnotherReasonStillFail(t *testing.T) {
	badCount := `{"prompt_tokens":1.5}`
	tests := []struct {
		name string
		body string
	}{
		{"truncated", `{"usage":{"prompt_tokens":1.5`},
		{"NaN", replyWith(`"hi"`, `{"prompt_tokens":NaN}`)},
		{"numeric content", replyWith(`7`, `{"prompt_tokens":5}`)},
		{"numeric content beside a bad count", replyWith(`7`, badCount)},
		{"string usage", replyWith(`"hi"`, `"none"`)},
		{"string cost", replyWith(`"hi"`, `{"prompt_tokens":5,"cost":"0.01"}`)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, payload, err := completeReply(t, tt.body)

			require.ErrorContains(t, err, "failed to parse response")
			assert.Nil(t, resp)
			assert.Equal(t, float64(0), payload["inputTokenCount"])
		})
	}
}

func leftOutWarnings(recorder *testutil.WarningRecorder) []string {
	var found []string
	for _, warning := range recorder.Warnings() {
		if strings.Contains(warning, "whole numbers") {
			found = append(found, warning)
		}
	}
	return found
}

func namedInWarning(names ...string) string {
	return fmt.Sprintf("LiteLLM reported token counts that are not whole numbers; leaving them out: %q", names)
}

func TestALeftOutCountIsLoggedWithoutTheReply(t *testing.T) {
	const answer = `secret <b> & é`
	usage := changed(t, fullUsage, `"prompt_tokens":2000`, `"prompt_tokens":31337.5`, `"reasoning_tokens":4`, `"reasoning_tokens":"31337"`)
	wantWarning := []string{namedInWarning("usage.completion_tokens_details.reasoning_tokens", "usage.prompt_tokens")}

	t.Run("plain", func(t *testing.T) {
		warnings := testutil.RecordWarnings(t)

		resp, _, err := completeReply(t, replyWith(`"`+answer+`"`, usage))

		require.NoError(t, err)
		assert.Equal(t, answer, resp.Choices[0].Message.Content)
		assert.Equal(t, wantWarning, leftOutWarnings(warnings))
	})
	t.Run("once a stream", func(t *testing.T) {
		warnings := testutil.RecordWarnings(t)

		meterChunks(t, usageChunk(usage), usageChunk(usage))

		assert.Equal(t, wantWarning, leftOutWarnings(warnings))
	})
}

func TestANullCountBesideABadOneIsNotNamed(t *testing.T) {
	warnings := testutil.RecordWarnings(t)
	usage := changed(t, fullUsage, `"completion_tokens":10`, `"completion_tokens":null`, `"total_tokens":2010`, `"total_tokens":1.5`)

	_, _, err := completeReply(t, replyWith(`"hi"`, usage))

	require.NoError(t, err)
	assert.Equal(t, []string{namedInWarning("usage.total_tokens")}, leftOutWarnings(warnings))
}

func TestStreamingKeepsTheTwelveHourCountWhenALaterChunkReportsNoWrite(t *testing.T) {
	payload := meterOneBridgedStream(t, bridgedUsageJSON(twelveHourSplit(1000), ""), openAIUncachedUsage)

	assert.Equal(t, bridgedCounts(map[string]interface{}{"cacheCreation12hTokenCount": float64(1000)}), tokenCountsOf(payload))
}

func TestStreamingKeepsTheClaudeSplitWhenALaterWriteHasNone(t *testing.T) {
	payload := meterChunks(t, usageChunk(claudeSplitUsage), usageChunk(topLevelCacheWriteUsage))

	assert.Equal(t, splitCounts(nil), tokenCountsOf(payload))
}

func TestTheRepairLeavesAloneWhatHoldsNoCountTheSDKReads(t *testing.T) {
	warnings := testutil.RecordWarnings(t)
	deep := strings.Repeat(`{"a":`, 200) + `1` + strings.Repeat(`}`, 200)
	usage := `{"prompt_tokens":1.5,"server_tool_use":{"web_tokens":1.5},"nested":` + deep +
		`,"a_details":{"b_details":{"c_details":{"d_details":{"fifth_tokens":1.5}}}}}`

	_, _, err := completeReply(t, replyWith(`"hi"`, usage))

	require.NoError(t, err)
	assert.Equal(t, []string{namedInWarning("usage.prompt_tokens")}, leftOutWarnings(warnings))
}
