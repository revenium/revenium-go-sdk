package openai

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	openaisdk "github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/responses"

	"github.com/revenium/revenium-go-sdk/core/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	cacheWritePromptDetails           = `{"cached_tokens":500,"cache_write_tokens":2048}`
	plainPromptDetails                = `{"cached_tokens":500}`
	twelveHourCacheWritePromptDetails = `{"cached_tokens":500,"cache_write_tokens":2048,"cache_write_tokens_details":{"ttl_12h_tokens":1024,"ttl_30m_tokens":1024}}`
	zeroTwelveHourCacheWriteDetails   = `{"cached_tokens":500,"cache_write_tokens":2048,"cache_write_tokens_details":{"ttl_12h_tokens":0,"ttl_30m_tokens":2048}}`
	wholeTwelveHourCacheWriteDetails  = `{"cached_tokens":500,"cache_write_tokens":2048,"cache_write_tokens_details":{"ttl_12h_tokens":2048,"ttl_30m_tokens":0}}`
	oversizedTwelveHourWriteDetails   = `{"cached_tokens":500,"cache_write_tokens":2048,"cache_write_tokens_details":{"ttl_12h_tokens":2049,"ttl_30m_tokens":0}}`
	negativeTwelveHourWriteDetails    = `{"cached_tokens":500,"cache_write_tokens":2048,"cache_write_tokens_details":{"ttl_12h_tokens":-1,"ttl_30m_tokens":2048}}`
	nothingWrittenTwelveHourDetails   = `{"cached_tokens":500,"cache_write_tokens":0,"cache_write_tokens_details":{"ttl_12h_tokens":0,"ttl_30m_tokens":0}}`
)

type cacheWriteCase struct {
	name                  string
	promptDetails         string
	wantInput             float64
	wantCacheRead         float64
	wantCacheWritten      float64
	wantTwelveHourWritten interface{}
}

func cacheWriteCases() []cacheWriteCase {
	return []cacheWriteCase{
		{name: "reply reports a cache write", promptDetails: cacheWritePromptDetails, wantInput: 952, wantCacheRead: 500, wantCacheWritten: 2048},
		{name: "reply without cache_write_tokens", promptDetails: plainPromptDetails, wantInput: 3000, wantCacheRead: 500, wantCacheWritten: 0},
	}
}

func liteLLMPromptDetails(written int, splitDetails string) string {
	return fmt.Sprintf(`{"cached_tokens":500,"cache_write_tokens":%d,%s}`, written, splitDetails)
}

func liteLLMTwelveHourSplit(twelveHour, thirtyMinutes string) string {
	return fmt.Sprintf(`"cache_creation_token_details":{"ephemeral_12h_input_tokens":%s,"ephemeral_30m_input_tokens":%s}`, twelveHour, thirtyMinutes)
}

func chatCacheWriteCases() []cacheWriteCase {
	writtenWith := func(name, splitDetails string, wantTwelveHourWritten interface{}) cacheWriteCase {
		return cacheWriteCase{name: name, promptDetails: liteLLMPromptDetails(1500, splitDetails), wantInput: 1500, wantCacheRead: 500, wantCacheWritten: 1500, wantTwelveHourWritten: wantTwelveHourWritten}
	}
	nothingWrittenWith := func(name, splitDetails string) cacheWriteCase {
		return cacheWriteCase{name: name, promptDetails: liteLLMPromptDetails(0, splitDetails), wantInput: 3000, wantCacheRead: 500, wantCacheWritten: 0}
	}
	return append(cacheWriteCases(),
		writtenWith("LiteLLM reports a 12-hour cache write", liteLLMTwelveHourSplit("1000", "500"), float64(1000)),
		writtenWith("LiteLLM reports no 12-hour cache write", liteLLMTwelveHourSplit("0", "1500"), float64(0)),
		writtenWith("LiteLLM reports the whole cache write as 12-hour", liteLLMTwelveHourSplit("1500", "0"), float64(1500)),
		writtenWith("LiteLLM reports a 12-hour write larger than the cache write", liteLLMTwelveHourSplit("1501", "0"), nil),
		writtenWith("LiteLLM reports a negative 12-hour write", liteLLMTwelveHourSplit("-1", "1500"), nil),
		writtenWith("LiteLLM reports a fractional 12-hour write", liteLLMTwelveHourSplit("1000.5", "500"), nil),
		writtenWith("LiteLLM reports a 12-hour write as a string", liteLLMTwelveHourSplit(`"1000"`, "500"), nil),
		writtenWith("LiteLLM reports a null 12-hour write", liteLLMTwelveHourSplit("null", "500"), nil),
		writtenWith("LiteLLM reports a split without a 12-hour write", `"cache_creation_token_details":{"ephemeral_30m_input_tokens":1500}`, nil),
		writtenWith("LiteLLM reports an empty split", `"cache_creation_token_details":{}`, nil),
		writtenWith("chat reply uses the Responses names for the split", `"cache_write_tokens_details":{"ttl_12h_tokens":1000,"ttl_30m_tokens":500}`, nil),
		nothingWrittenWith("LiteLLM reports a 12-hour write of zero and nothing written", liteLLMTwelveHourSplit("0", "0")),
		nothingWrittenWith("LiteLLM reports a 12-hour write and nothing written", liteLLMTwelveHourSplit("1000", "500")),
	)
}

func responsesCacheWriteCases() []cacheWriteCase {
	return append(cacheWriteCases(),
		cacheWriteCase{name: "reply reports a 12-hour cache write", promptDetails: twelveHourCacheWritePromptDetails, wantInput: 952, wantCacheRead: 500, wantCacheWritten: 2048, wantTwelveHourWritten: float64(1024)},
		cacheWriteCase{name: "reply reports no 12-hour cache write", promptDetails: zeroTwelveHourCacheWriteDetails, wantInput: 952, wantCacheRead: 500, wantCacheWritten: 2048, wantTwelveHourWritten: float64(0)},
		cacheWriteCase{name: "reply reports the whole cache write as 12-hour", promptDetails: wholeTwelveHourCacheWriteDetails, wantInput: 952, wantCacheRead: 500, wantCacheWritten: 2048, wantTwelveHourWritten: float64(2048)},
		cacheWriteCase{name: "reply reports a 12-hour write larger than the cache write", promptDetails: oversizedTwelveHourWriteDetails, wantInput: 952, wantCacheRead: 500, wantCacheWritten: 2048},
		cacheWriteCase{name: "reply reports a negative 12-hour write", promptDetails: negativeTwelveHourWriteDetails, wantInput: 952, wantCacheRead: 500, wantCacheWritten: 2048},
		cacheWriteCase{name: "reply reports a 12-hour write of zero and nothing written", promptDetails: nothingWrittenTwelveHourDetails, wantInput: 3000, wantCacheRead: 500, wantCacheWritten: 0},
	)
}

func chatUsageJSON(promptDetails string) string {
	return fmt.Sprintf(`{"prompt_tokens":3000,"completion_tokens":20,"total_tokens":3020,"prompt_tokens_details":%s}`, promptDetails)
}

func responsesUsageJSON(promptDetails string) string {
	return fmt.Sprintf(`{"input_tokens":3000,"input_tokens_details":%s,"output_tokens":20,"output_tokens_details":{"reasoning_tokens":0},"total_tokens":3020}`, promptDetails)
}

func jsonResponder(body string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	})
}

func sseResponder(t *testing.T, events ...string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		for _, event := range events {
			writeSSE(t, w, "data: "+event+"\n\n")
		}
		writeSSE(t, w, "data: [DONE]\n\n")
	})
}

func recordedCall(t *testing.T, provider http.Handler, call func(r *ReveniumOpenAI) error) map[string]interface{} {
	t.Helper()
	providerServer := httptest.NewServer(provider)
	defer providerServer.Close()
	mock := testutil.NewMockMeteringServer()
	defer mock.Close()
	r := newTestOpenAI(t, providerServer.URL, mock.URL())
	defer r.Close()

	require.NoError(t, call(r))
	r.Flush()
	return assertSingleRecordAfterTimeout(t, mock)
}

func assertCacheSplit(t *testing.T, tc cacheWriteCase, record map[string]interface{}) {
	t.Helper()
	assert.Equal(t, tc.wantInput, record["inputTokenCount"])
	assert.Equal(t, tc.wantCacheRead, record["cacheReadTokenCount"])
	assert.Equal(t, tc.wantCacheWritten, record["cacheCreationTokenCount"])
	assert.Equal(t, tc.wantTwelveHourWritten, record["cacheCreation12hTokenCount"])
	if tc.wantTwelveHourWritten == nil {
		assert.NotContains(t, record, "cacheCreation12hTokenCount")
	}
	assert.Equal(t, float64(20), record["outputTokenCount"])
	assert.Equal(t, float64(3020), record["totalTokenCount"])
	assert.Equal(t, float64(0), record["reasoningTokenCount"])
	assert.NotContains(t, record, "cacheCreation5mTokenCount")
	assert.NotContains(t, record, "cacheCreation1hTokenCount")
}

func cachedChatParams() openaisdk.ChatCompletionNewParams {
	return openaisdk.ChatCompletionNewParams{
		Model:    "gpt-5.6",
		Messages: []openaisdk.ChatCompletionMessageParamUnion{openaisdk.UserMessage("hi")},
	}
}

func TestChatCompletion_RecordsOpenAICacheWrites(t *testing.T) {
	for _, tc := range chatCacheWriteCases() {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"id":"chatcmpl-1","object":"chat.completion","created":1700000000,"model":"gpt-5.6",` +
				`"choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],` +
				`"usage":` + chatUsageJSON(tc.promptDetails) + `}`

			record := recordedCall(t, jsonResponder(body), func(r *ReveniumOpenAI) error {
				_, err := r.Chat().Completions().New(context.Background(), cachedChatParams())
				return err
			})

			assertCacheSplit(t, tc, record)
		})
	}
}

func TestChatCompletionStreaming_RecordsOpenAICacheWrites(t *testing.T) {
	for _, tc := range chatCacheWriteCases() {
		t.Run(tc.name, func(t *testing.T) {
			provider := sseResponder(t,
				`{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1700000000,"model":"gpt-5.6","choices":[{"index":0,"delta":{"role":"assistant","content":"hi"},"finish_reason":"stop"}]}`,
				`{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1700000000,"model":"gpt-5.6","choices":[],"usage":`+chatUsageJSON(tc.promptDetails)+`}`,
			)

			record := recordedCall(t, provider, func(r *ReveniumOpenAI) error {
				stream, err := r.Chat().Completions().NewStreaming(context.Background(), cachedChatParams())
				if err != nil {
					return err
				}
				for stream.Next() {
				}
				return errors.Join(stream.Err(), stream.Close())
			})

			assertCacheSplit(t, tc, record)
		})
	}
}

func cachedResponsesParams() responses.ResponseNewParams {
	return responses.ResponseNewParams{
		Model: "gpt-5.6",
		Input: responses.ResponseNewParamsInputUnion{OfString: openaisdk.String("hi")},
	}
}

func responseJSON(promptDetails string) string {
	return `{"id":"resp_1","object":"response","created_at":1700000000,"model":"gpt-5.6","status":"completed","output":[],"usage":` +
		responsesUsageJSON(promptDetails) + `}`
}

func TestResponses_RecordsOpenAICacheWrites(t *testing.T) {
	for _, tc := range responsesCacheWriteCases() {
		t.Run(tc.name, func(t *testing.T) {
			record := recordedCall(t, jsonResponder(responseJSON(tc.promptDetails)), func(r *ReveniumOpenAI) error {
				_, err := r.Responses().Create(context.Background(), cachedResponsesParams())
				return err
			})

			assertCacheSplit(t, tc, record)
		})
	}
}

func TestResponsesStreaming_RecordsOpenAICacheWrites(t *testing.T) {
	for _, tc := range responsesCacheWriteCases() {
		t.Run(tc.name, func(t *testing.T) {
			provider := sseResponder(t,
				responsesTextDelta,
				`{"type":"response.completed","sequence_number":2,"response":`+responseJSON(tc.promptDetails)+`}`,
			)

			record := recordedCall(t, provider, func(r *ReveniumOpenAI) error {
				stream, err := r.Responses().CreateStreaming(context.Background(), cachedResponsesParams())
				if err != nil {
					return err
				}
				for stream.Next() {
				}
				return stream.Close()
			})

			assertCacheSplit(t, tc, record)
		})
	}
}

func TestCacheWriteLargerThanThePrompt_NeverRecordsNegativeInput(t *testing.T) {
	body := `{"id":"chatcmpl-1","object":"chat.completion","created":1700000000,"model":"gpt-5.6",` +
		`"choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],` +
		`"usage":{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120,"prompt_tokens_details":{"cache_write_tokens":2048}}}`

	record := recordedCall(t, jsonResponder(body), func(r *ReveniumOpenAI) error {
		_, err := r.Chat().Completions().New(context.Background(), cachedChatParams())
		return err
	})

	assert.Equal(t, float64(0), record["inputTokenCount"])
	assert.Equal(t, float64(2048), record["cacheCreationTokenCount"])
}

func legacyCompletionParams() openaisdk.CompletionNewParams {
	return openaisdk.CompletionNewParams{
		Model:  "gpt-3.5-turbo-instruct",
		Prompt: openaisdk.CompletionNewParamsPromptUnion{OfString: openaisdk.String("hi")},
	}
}

func TestLegacyCompletion_RecordsOpenAICacheWrites(t *testing.T) {
	for _, tc := range chatCacheWriteCases() {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"id":"cmpl-1","object":"text_completion","created":1700000000,"model":"gpt-3.5-turbo-instruct",` +
				`"choices":[{"index":0,"text":"hi","finish_reason":"stop","logprobs":null}],` +
				`"usage":` + chatUsageJSON(tc.promptDetails) + `}`

			record := recordedCall(t, jsonResponder(body), func(r *ReveniumOpenAI) error {
				_, err := r.Completions().New(context.Background(), legacyCompletionParams())
				return err
			})

			assertCacheSplit(t, tc, record)
		})
	}
}

func TestLegacyCompletionStreaming_RecordsOpenAICacheWrites(t *testing.T) {
	for _, tc := range chatCacheWriteCases() {
		t.Run(tc.name, func(t *testing.T) {
			provider := sseResponder(t,
				`{"id":"cmpl-1","object":"text_completion","created":1700000000,"model":"gpt-3.5-turbo-instruct","choices":[{"index":0,"text":"hi","finish_reason":"stop"}]}`,
				`{"id":"cmpl-1","object":"text_completion","created":1700000000,"model":"gpt-3.5-turbo-instruct","choices":[],"usage":`+chatUsageJSON(tc.promptDetails)+`}`,
			)

			record := recordedCall(t, provider, func(r *ReveniumOpenAI) error {
				stream, err := r.Completions().NewStreaming(context.Background(), legacyCompletionParams())
				if err != nil {
					return err
				}
				for stream.Next() {
				}
				return errors.Join(stream.Err(), stream.Close())
			})

			assertCacheSplit(t, tc, record)
		})
	}
}
