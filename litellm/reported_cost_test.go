package litellm

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/revenium/revenium-go-sdk/core"
	"github.com/revenium/revenium-go-sdk/core/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const grokUsageWithCost = `{"prompt_tokens":206,"completion_tokens":218,"total_tokens":424,"completion_tokens_details":{"reasoning_tokens":217},"cost":0.0006009}`

func grokCompletionProxy(t *testing.T, usage string) *httptest.Server {
	t.Helper()
	server := newJSONProxy(t, "/chat/completions", `{"id":"chatcmpl-x","object":"chat.completion","created":1700000000,"model":"xai/grok-4.3",`+
		`"choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],"usage":`+usage+`}`)
	t.Cleanup(server.Close)
	return server
}

func grokStreamProxy(t *testing.T, usage string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, line := range []string{
			`data: {"id":"chatcmpl-x","object":"chat.completion.chunk","created":1700000000,"model":"xai/grok-4.3","choices":[{"index":0,"delta":{"role":"assistant","content":"hi"},"finish_reason":null}]}`,
			`data: {"id":"chatcmpl-x","object":"chat.completion.chunk","created":1700000000,"model":"xai/grok-4.3","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":` + usage + `}`,
			"data: [DONE]",
		} {
			_, _ = w.Write([]byte(line + "\n\n"))
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func recordedGrokCall(t *testing.T, usage string, streamed bool) map[string]interface{} {
	t.Helper()
	mock := testutil.NewMockMeteringServer()
	t.Cleanup(mock.Close)
	if !streamed {
		r := newTestLiteLLM(t, grokCompletionProxy(t, usage).URL, mock.URL())
		t.Cleanup(func() { _ = r.Close() })
		_, err := r.Chat().Completions().New(context.Background(), chatRequest("xai/grok-4.3"))
		require.NoError(t, err)
		return singlePayload(t, r, mock)
	}
	r := newTestLiteLLM(t, grokStreamProxy(t, usage).URL, mock.URL())
	t.Cleanup(func() { _ = r.Close() })
	stream, err := r.Chat().Completions().NewStreaming(context.Background(), chatRequest("xai/grok-4.3"))
	require.NoError(t, err)
	for stream.Next() {
	}
	require.NoError(t, stream.Close())
	return singlePayload(t, r, mock)
}

func TestChatCompletions_RecordsTheCostTheProxyReports(t *testing.T) {
	for name, streamed := range map[string]bool{"non-streaming": false, "streaming": true} {
		t.Run(name, func(t *testing.T) {
			payload := recordedGrokCall(t, grokUsageWithCost, streamed)

			assert.InDelta(t, 0.0006009, payload["totalCost"], 1e-12)
			assert.NotContains(t, payload, "inputTokenCost")
			assert.NotContains(t, payload, "outputTokenCost")
			assert.Equal(t, "XAI", payload["provider"])
		})
	}
}

func TestChatCompletions_WithoutAReportedCostSendsNoCost(t *testing.T) {
	usages := map[string]string{
		"no cost field": `{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4}`,
		"null cost":     `{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4,"cost":null}`,
		"negative cost": `{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4,"cost":-1}`,
	}
	for usageName, usage := range usages {
		for name, streamed := range map[string]bool{"non-streaming": false, "streaming": true} {
			t.Run(usageName+"/"+name, func(t *testing.T) {
				payload := recordedGrokCall(t, usage, streamed)

				assert.NotContains(t, payload, "totalCost")
				assert.Equal(t, float64(1), payload["outputTokenCount"])
			})
		}
	}
}

const nanoUsageWithCost = `{"prompt_tokens":9,"completion_tokens":1,"total_tokens":10,"cost":0.0042}`

type replyHeaders map[string]string

func nanoReply(usage string, headers replyHeaders) echoingAliasProxy {
	all := liteLLM105Headers()
	delete(all, "x-litellm-response-cost")
	maps.Copy(all, headers)
	return echoingAliasProxy{answerModel: "team-fast", headers: all, usage: usage}
}

func requestRecordedFor(ctx context.Context, t *testing.T, proxy echoingAliasProxy, streamed bool) testutil.CapturedRequest {
	t.Helper()
	mock := testutil.NewMockMeteringServer()
	t.Cleanup(mock.Close)
	client := newTestLiteLLM(t, proxy.start(t).URL, mock.URL())
	t.Cleanup(func() { _ = client.Close() })
	completions := client.Chat().Completions()
	if streamed {
		stream, err := completions.NewStreaming(ctx, chatRequest("team-fast"))
		require.NoError(t, err)
		for stream.Next() {
		}
		require.NoError(t, stream.Close())
	} else {
		_, err := completions.New(ctx, chatRequest("team-fast"))
		require.NoError(t, err)
	}
	singlePayload(t, client, mock)
	return mock.GetRequests()[0]
}

func withoutIDsAndTimes(record map[string]interface{}) map[string]interface{} {
	kept := maps.Clone(record)
	for _, field := range []string{"transactionId", "requestTime", "responseTime", "completionStartTime", "requestDuration", "timeToFirstToken"} {
		delete(kept, field)
	}
	return kept
}

func nanoRecordWith(streamed bool, fields map[string]interface{}) map[string]interface{} {
	record := map[string]interface{}{
		"operationType":           "CHAT",
		"costType":                "AI",
		"stopReason":              "END",
		"isStreamed":              streamed,
		"model":                   "gpt-4.1-nano",
		"provider":                "OpenAI",
		"modelSource":             "OPENAI",
		"middlewareSource":        "revenium-go-sdk",
		"inputTokenCount":         9.0,
		"outputTokenCount":        1.0,
		"totalTokenCount":         10.0,
		"reasoningTokenCount":     0.0,
		"cacheCreationTokenCount": 0.0,
		"cacheReadTokenCount":     0.0,
	}
	maps.Copy(record, fields)
	return record
}

func TestChatCompletions_RecordsAnAnswerFromTheProxysCacheAtNoCost(t *testing.T) {
	replies := map[string]echoingAliasProxy{
		"priced cost header": nanoReply(nanoUsage, replyHeaders{"x-litellm-cache-key": "9f2c41", "x-litellm-response-cost": "0.0042"}),
		"zero cost header":   nanoReply(nanoUsage, replyHeaders{"x-litellm-cache-key": "9f2c41", "x-litellm-response-cost": "0.0"}),
		"priced usage cost":  nanoReply(nanoUsageWithCost, replyHeaders{"x-litellm-cache-key": "9f2c41"}),
		"no cost":            nanoReply(nanoUsage, replyHeaders{"x-litellm-cache-key": "9f2c41"}),
	}
	for name, reply := range replies {
		for mode, streamed := range deliveryModes {
			t.Run(name+"/"+mode, func(t *testing.T) {
				record := requestRecordedFor(context.Background(), t, reply, streamed).Payload

				assert.Equal(t, nanoRecordWith(streamed, map[string]interface{}{"billingSkipped": true}), withoutIDsAndTimes(record))
			})
		}
	}
}

func TestChatCompletions_WithoutACacheKeyTheRecordIsUnchanged(t *testing.T) {
	cacheKeys := map[string]replyHeaders{
		"absent": {},
		"empty":  {"x-litellm-cache-key": ""},
		"blank":  {"x-litellm-cache-key": "   "},
	}
	costs := map[string]struct {
		usage      string
		headerCost string
		want       map[string]interface{}
	}{
		"priced cost header": {nanoUsage, "0.0042", map[string]interface{}{"totalCost": 0.0042}},
		"zero usage cost":    {`{"prompt_tokens":9,"completion_tokens":1,"total_tokens":10,"cost":0}`, "", map[string]interface{}{"totalCost": 0.0}},
		"zero cost header":   {nanoUsage, "0.0", nil},
	}
	for keyName, cacheKey := range cacheKeys {
		for costName, cost := range costs {
			for mode, streamed := range deliveryModes {
				t.Run(keyName+"/"+costName+"/"+mode, func(t *testing.T) {
					headers := replyHeaders{"x-litellm-response-cost": cost.headerCost}
					maps.Copy(headers, cacheKey)

					record := requestRecordedFor(context.Background(), t, nanoReply(cost.usage, headers), streamed).Payload

					assert.Equal(t, nanoRecordWith(streamed, cost.want), withoutIDsAndTimes(record))
				})
			}
		}
	}
}

func TestChatCompletions_TheCallersBillingSkippedDecides(t *testing.T) {
	const cost = 0.0042
	skippedAtNoCost := map[string]interface{}{"billingSkipped": true}
	billed := map[string]interface{}{"billingSkipped": false, "totalCost": cost}
	asPriced := map[string]interface{}{"totalCost": cost}
	skippedWithCost := map[string]interface{}{"billingSkipped": true, "totalCost": cost}
	cases := map[string]struct {
		metadata map[string]interface{}
		cached   map[string]interface{}
		paid     map[string]interface{}
	}{
		"unset":             {nil, skippedAtNoCost, asPriced},
		"blank":             {map[string]interface{}{"billingSkipped": " "}, skippedAtNoCost, asPriced},
		"false":             {map[string]interface{}{"billingSkipped": false}, billed, billed},
		"false as text":     {map[string]interface{}{"billingSkipped": "false"}, billed, billed},
		"true":              {map[string]interface{}{"billingSkipped": true}, skippedAtNoCost, skippedWithCost},
		"true as text":      {map[string]interface{}{"billingSkipped": "true"}, skippedAtNoCost, skippedWithCost},
		"unreadable text":   {map[string]interface{}{"billingSkipped": "sometimes"}, skippedAtNoCost, asPriced},
		"unreadable number": {map[string]interface{}{"billingSkipped": 1}, skippedAtNoCost, asPriced},
	}
	for name, tc := range cases {
		for mode, streamed := range deliveryModes {
			ctx := core.WithUsageMetadata(context.Background(), tc.metadata)
			t.Run(name+"/cached/"+mode, func(t *testing.T) {
				reply := nanoReply(nanoUsage, replyHeaders{"x-litellm-cache-key": "9f2c41", "x-litellm-response-cost": "0.0042"})

				record := requestRecordedFor(ctx, t, reply, streamed).Payload

				assert.Equal(t, nanoRecordWith(streamed, tc.cached), withoutIDsAndTimes(record))
			})
			t.Run(name+"/paid/"+mode, func(t *testing.T) {
				reply := nanoReply(nanoUsage, replyHeaders{"x-litellm-response-cost": "0.0042"})

				record := requestRecordedFor(ctx, t, reply, streamed).Payload

				assert.Equal(t, nanoRecordWith(streamed, tc.paid), withoutIDsAndTimes(record))
			})
		}
	}
}

func TestChatCompletions_ACachedAnswerDropsTheCallersCosts(t *testing.T) {
	callersCosts := map[string]interface{}{
		"inputTokenCost":         0.001,
		"outputTokenCost":        0.002,
		"cacheCreationTokenCost": 0.003,
		"cacheReadTokenCost":     0.004,
		"totalCost":              0.01,
	}
	costsKeptByTheCaller := maps.Clone(callersCosts)
	costsKeptByTheCaller["billingSkipped"] = false
	cases := map[string]struct {
		metadata map[string]interface{}
		want     map[string]interface{}
	}{
		"billingSkipped unset": {callersCosts, map[string]interface{}{"billingSkipped": true}},
		"billingSkipped false": {costsKeptByTheCaller, costsKeptByTheCaller},
	}
	for name, tc := range cases {
		for mode, streamed := range deliveryModes {
			t.Run(name+"/"+mode, func(t *testing.T) {
				reply := nanoReply(nanoUsage, replyHeaders{"x-litellm-cache-key": "9f2c41", "x-litellm-response-cost": "0.0042"})

				record := requestRecordedFor(core.WithUsageMetadata(context.Background(), tc.metadata), t, reply, streamed).Payload

				assert.Equal(t, nanoRecordWith(streamed, tc.want), withoutIDsAndTimes(record))
			})
		}
	}
}

func TestChatCompletions_ACachedAnswerUnderTheCallersIDIsRecordedAsPaid(t *testing.T) {
	sentID := map[string]func(testutil.CapturedRequest) interface{}{
		"transactionId":  func(r testutil.CapturedRequest) interface{} { return r.Payload["transactionId"] },
		"idempotencyKey": func(r testutil.CapturedRequest) interface{} { return r.Headers.Get("Idempotency-Key") },
	}
	for field, sent := range sentID {
		for mode, streamed := range deliveryModes {
			t.Run(field+"/"+mode, func(t *testing.T) {
				ctx := core.WithUsageMetadata(context.Background(), map[string]interface{}{field: "order-1234"})
				reply := nanoReply(nanoUsage, replyHeaders{"x-litellm-cache-key": "9f2c41", "x-litellm-response-cost": "0.0042"})

				request := requestRecordedFor(ctx, t, reply, streamed)

				assert.Equal(t, "order-1234", sent(request))
				assert.Equal(t, nanoRecordWith(streamed, map[string]interface{}{"totalCost": 0.0042}), withoutIDsAndTimes(request.Payload))
			})
		}
	}
}

func TestEmbeddings_ACacheKeyChangesNothing(t *testing.T) {
	want := map[string]interface{}{
		"operationType":           "EMBED",
		"costType":                "AI",
		"stopReason":              "END",
		"isStreamed":              false,
		"model":                   "text-embedding-3-small",
		"provider":                "OpenAI",
		"modelSource":             "OPENAI",
		"middlewareSource":        "revenium-go-sdk",
		"inputTokenCount":         5.0,
		"outputTokenCount":        0.0,
		"totalTokenCount":         5.0,
		"reasoningTokenCount":     0.0,
		"cacheCreationTokenCount": 0.0,
		"cacheReadTokenCount":     0.0,
	}
	for name, cacheKey := range map[string]string{"with the header": "9f2c41", "without it": ""} {
		t.Run(name, func(t *testing.T) {
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if cacheKey != "" {
					w.Header().Set("x-litellm-cache-key", cacheKey)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"object":"list","model":"text-embedding-3-small","data":[{"object":"embedding","embedding":[0.1],"index":0}],"usage":{"prompt_tokens":5,"total_tokens":5}}`))
			}))
			t.Cleanup(proxy.Close)
			mock := testutil.NewMockMeteringServer()
			t.Cleanup(mock.Close)
			client := newTestLiteLLM(t, proxy.URL, mock.URL())
			t.Cleanup(func() { _ = client.Close() })

			_, err := client.Embeddings().New(context.Background(), EmbeddingRequest{Model: "openai/text-embedding-3-small", Input: "hi"})

			require.NoError(t, err)
			assert.Equal(t, want, withoutIDsAndTimes(singlePayload(t, client, mock)))
		})
	}
}
