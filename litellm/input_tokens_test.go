package litellm

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/revenium/revenium-go-sdk/core/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const documentedCachedUsage = `{"prompt_tokens": 2006, "completion_tokens": 300, "total_tokens": 2306, "prompt_tokens_details": {"cached_tokens": 1920}, "cache_creation_input_tokens": 0}`

const haikuMostlyCachedUsage = `{"prompt_tokens": 10010, "completion_tokens": 5, "total_tokens": 10015, "prompt_tokens_details": {"cached_tokens": 10000}, "cache_creation_input_tokens": 0}`

const haikuCacheWriteUsage = `{"prompt_tokens": 10010, "completion_tokens": 5, "total_tokens": 10015, "prompt_tokens_details": {"cached_tokens": 0, "cache_creation_tokens": 10000}, "cache_creation_input_tokens": 10000}`

const anthropicNativeCachedUsage = `{"prompt_tokens": 10010, "completion_tokens": 5, "total_tokens": 10015, "cache_read_input_tokens": 10000, "cache_creation_input_tokens": 0}`

const nativeAndNestedCachedUsage = `{"prompt_tokens": 10010, "completion_tokens": 5, "total_tokens": 10015, "cache_read_input_tokens": 10000, "prompt_tokens_details": {"cached_tokens": 10000}, "cache_creation_input_tokens": 0}`

const openAICachedUsage = `{"prompt_tokens": 1000, "completion_tokens": 50, "total_tokens": 1050, "prompt_tokens_details": {"cached_tokens": 800}}`

const (
	openAICacheWriteUsage        = `{"prompt_tokens": 2000, "completion_tokens": 10, "total_tokens": 2010, "prompt_tokens_details": {"cached_tokens": 0, "cache_write_tokens": 1500}}`
	liteLLMMirroredWriteUsage    = `{"prompt_tokens": 2000, "completion_tokens": 10, "total_tokens": 2010, "prompt_tokens_details": {"cached_tokens": 0, "cache_write_tokens": 1500, "cache_creation_tokens": 1500}}`
	topLevelCacheWriteUsage      = `{"prompt_tokens": 2000, "completion_tokens": 10, "total_tokens": 2010, "cache_creation_input_tokens": 1500}`
	openAICacheReadUsage         = `{"prompt_tokens": 2000, "completion_tokens": 10, "total_tokens": 2010, "prompt_tokens_details": {"cached_tokens": 1500, "cache_write_tokens": 0}}`
	openAICacheReadAndWriteUsage = `{"prompt_tokens": 2000, "completion_tokens": 10, "total_tokens": 2010, "prompt_tokens_details": {"cached_tokens": 1000, "cache_write_tokens": 500}}`
	openAIUncachedUsage          = `{"prompt_tokens": 2000, "completion_tokens": 10, "total_tokens": 2010}`
	openAIAllWrittenUsage        = `{"prompt_tokens": 2000, "completion_tokens": 10, "total_tokens": 2010, "prompt_tokens_details": {"cached_tokens": 0, "cache_write_tokens": 2000}}`
	claudeShapedWriteUsage       = `{"prompt_tokens": 2000, "completion_tokens": 10, "total_tokens": 2010, "prompt_tokens_details": {"cached_tokens": 0, "cache_write_tokens": 1500, "cache_creation_tokens": 1500}, "cache_creation_input_tokens": 1500}`
	nestedCreationOnlyUsage      = `{"prompt_tokens": 2000, "completion_tokens": 10, "total_tokens": 2010, "prompt_tokens_details": {"cache_creation_tokens": 1500}}`
	zeroTopLevelBesideWriteUsage = `{"prompt_tokens": 2000, "completion_tokens": 10, "total_tokens": 2010, "prompt_tokens_details": {"cache_write_tokens": 1500}, "cache_creation_input_tokens": 0}`
	contradictoryWriteUsage      = `{"prompt_tokens": 1000, "completion_tokens": 10, "total_tokens": 1010, "prompt_tokens_details": {"cache_write_tokens": 1500}}`
)

type meteredCounts struct {
	input, cacheRead, cacheCreation, output, total float64
}

func meterCompletion(t *testing.T, model, usage string) map[string]interface{} {
	t.Helper()
	return meterAliasedCompletion(t, model, model, usage)
}

func meterAliasedCompletion(t *testing.T, requestedModel, servedModel, usage string) map[string]interface{} {
	t.Helper()
	proxy := newJSONProxy(t, "/chat/completions", fmt.Sprintf(`{
		"id": "chatcmpl-litellm-cache",
		"object": "chat.completion",
		"created": 1700000000,
		"model": %q,
		"choices": [{"index": 0, "message": {"role": "assistant", "content": "ok"}, "finish_reason": "stop"}],
		"usage": %s
	}`, servedModel, usage))
	defer proxy.Close()

	mock := testutil.NewMockMeteringServer()
	defer mock.Close()

	r := newTestLiteLLM(t, proxy.URL, mock.URL())
	defer r.Close()

	_, err := r.Chat().Completions().New(context.Background(), ChatCompletionRequest{
		Model:    requestedModel,
		Messages: []ChatMessage{{Role: "user", Content: "hello"}},
	})
	require.NoError(t, err)
	return singlePayload(t, r, mock)
}

func meterStream(t *testing.T, model, usage string) map[string]interface{} {
	t.Helper()
	return meterAliasedStream(t, model, model, usage)
}

func meterAliasedStream(t *testing.T, requestedModel, servedModel, usage string) map[string]interface{} {
	t.Helper()
	return meterStreamEvents(t, requestedModel, fmt.Sprintf(
		"data: {\"id\":\"resp-stream-cache\",\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"}}]}\n\n"+
			"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":%s}\n\n"+
			"data: [DONE]\n\n", servedModel, usage))
}

func meterStreamEvents(t *testing.T, requestedModel, events string) map[string]interface{} {
	t.Helper()
	payload, err := drainStreamEvents(t, requestedModel, events)
	require.NoError(t, err)
	return payload
}

func drainStreamEvents(t *testing.T, requestedModel, events string) (map[string]interface{}, error) {
	t.Helper()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, err := io.WriteString(w, events)
		assert.NoError(t, err)
	}))
	defer proxy.Close()

	mock := testutil.NewMockMeteringServer()
	defer mock.Close()

	r := newTestLiteLLM(t, proxy.URL, mock.URL())
	defer r.Close()

	stream, err := r.Chat().Completions().NewStreaming(context.Background(), ChatCompletionRequest{
		Model:    requestedModel,
		Messages: []ChatMessage{{Role: "user", Content: "hello"}},
	})
	require.NoError(t, err)
	for stream.Next() {
	}
	require.NoError(t, stream.Close())
	return singlePayload(t, r, mock), stream.Err()
}

func assertCounts(t *testing.T, want meteredCounts, payload map[string]interface{}) {
	t.Helper()
	assert.Equal(t, want.input, payload["inputTokenCount"], "inputTokenCount")
	assert.Equal(t, want.cacheRead, payload["cacheReadTokenCount"], "cacheReadTokenCount")
	assert.Equal(t, want.cacheCreation, payload["cacheCreationTokenCount"], "cacheCreationTokenCount")
	assert.Equal(t, want.output, payload["outputTokenCount"], "outputTokenCount")
	assert.Equal(t, want.total, payload["totalTokenCount"], "totalTokenCount")
}

func TestClaudeCachedTokensAreCountedOnce(t *testing.T) {
	tests := []struct {
		name  string
		model string
		usage string
		want  meteredCounts
	}{
		{
			name:  "LiteLLM documented cache read shape",
			model: "anthropic/claude-sonnet-4-5-20250929",
			usage: documentedCachedUsage,
			want:  meteredCounts{input: 86, cacheRead: 1920, output: 300, total: 2306},
		},
		{
			name:  "mostly cached haiku prompt matches Anthropic's own input_tokens",
			model: "anthropic/claude-haiku-4-5-20251001",
			usage: haikuMostlyCachedUsage,
			want:  meteredCounts{input: 10, cacheRead: 10000, output: 5, total: 10015},
		},
		{
			name:  "cache writes are taken out too",
			model: "claude-haiku-4-5-20251001",
			usage: haikuCacheWriteUsage,
			want:  meteredCounts{input: 10, cacheCreation: 10000, output: 5, total: 10015},
		},
		{
			name:  "Claude on Bedrock",
			model: "bedrock/anthropic.claude-3-5-haiku-20241022-v1:0",
			usage: haikuMostlyCachedUsage,
			want:  meteredCounts{input: 10, cacheRead: 10000, output: 5, total: 10015},
		},
		{
			name:  "Anthropic-native cache read shape",
			model: "anthropic/claude-sonnet-4-5-20250929",
			usage: anthropicNativeCachedUsage,
			want:  meteredCounts{input: 10, cacheRead: 10000, output: 5, total: 10015},
		},
		{
			name:  "both native and nested are reported once",
			model: "anthropic/claude-sonnet-4-5-20250929",
			usage: nativeAndNestedCachedUsage,
			want:  meteredCounts{input: 10, cacheRead: 10000, output: 5, total: 10015},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name+"/non-streaming", func(t *testing.T) {
			assertCounts(t, tt.want, meterCompletion(t, tt.model, tt.usage))
		})
		t.Run(tt.name+"/streaming", func(t *testing.T) {
			assertCounts(t, tt.want, meterStream(t, tt.model, tt.usage))
		})
	}
}

func TestAliasRoutedToClaudeIsNettedByTheServedModel(t *testing.T) {
	want := meteredCounts{input: 10, cacheRead: 10000, output: 5, total: 10015}

	t.Run("streaming", func(t *testing.T) {
		payload := meterAliasedStream(t, "support-model", "claude-haiku-4-5-20251001", haikuMostlyCachedUsage)
		assertCounts(t, want, payload)
		assert.Equal(t, "claude-haiku-4-5-20251001", payload["model"])
		assert.Equal(t, "Anthropic", payload["provider"])
	})
	t.Run("non-streaming", func(t *testing.T) {
		payload := meterAliasedCompletion(t, "support-model", "claude-haiku-4-5-20251001", haikuMostlyCachedUsage)
		assertCounts(t, want, payload)
		assert.Equal(t, "claude-haiku-4-5-20251001", payload["model"])
		assert.Equal(t, "Anthropic", payload["provider"])
	})
}

func TestStreamWithoutModelInChunksFallsBackToRequestedModel(t *testing.T) {
	payload := meterAliasedStream(t, "anthropic/claude-haiku-4-5-20251001", "", haikuMostlyCachedUsage)

	assertCounts(t, meteredCounts{input: 10, cacheRead: 10000, output: 5, total: 10015}, payload)
	assert.Equal(t, "claude-haiku-4-5-20251001", payload["model"])
}

func TestNonClaudePromptStaysGrossForPlatformToNet(t *testing.T) {
	tests := []struct {
		name  string
		usage string
		want  meteredCounts
	}{
		{
			name:  "OpenAI cached_tokens shape",
			usage: openAICachedUsage,
			want:  meteredCounts{input: 1000, cacheRead: 800, output: 50, total: 1050},
		},
		{
			name:  "Anthropic-native cache read shape",
			usage: anthropicNativeCachedUsage,
			want:  meteredCounts{input: 10010, cacheRead: 10000, output: 5, total: 10015},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name+"/non-streaming", func(t *testing.T) {
			assertCounts(t, tt.want, meterCompletion(t, "openai/gpt-4o-mini", tt.usage))
		})
		t.Run(tt.name+"/streaming", func(t *testing.T) {
			assertCounts(t, tt.want, meterStream(t, "openai/gpt-4o-mini", tt.usage))
		})
	}
}

func TestBillableInputTokens(t *testing.T) {
	tests := []struct {
		name                                    string
		model                                   string
		prompt, cacheRead, cacheCreation, wants int64
	}{
		{name: "claude nets both cache buckets", model: "claude-sonnet-4-5", prompt: 5120, cacheRead: 768, cacheCreation: 4096, wants: 256},
		{name: "claude without cache is unchanged", model: "anthropic/claude-sonnet-4-5", prompt: 898, wants: 898},
		{name: "claude prompt smaller than cache is left as reported", model: "claude-sonnet-4-5", prompt: 100, cacheRead: 768, wants: 100},
		{name: "claude cache-only usage chunk stays zero", model: "claude-sonnet-4-5", cacheRead: 768, cacheCreation: 4096, wants: 0},
		{name: "openai stays gross", model: "openai/gpt-4o", prompt: 1000, cacheRead: 800, wants: 1000},
		{name: "gemini stays gross", model: "gemini/gemini-2.5-flash", prompt: 1000, cacheRead: 800, wants: 1000},
		{name: "xai stays gross", model: "xai/grok-4", prompt: 1000, cacheRead: 800, wants: 1000},
		{name: "openai takes out the write and leaves the read", model: "openai/gpt-4o", prompt: 2000, cacheRead: 1000, cacheCreation: 500, wants: 1500},
		{name: "claude behind an openai name", model: "openai/claude-sonnet-4-5", prompt: 5120, cacheRead: 768, cacheCreation: 4096, wants: 256},
		{name: "claude on azure_ai", model: "azure_ai/claude-opus-4-6", prompt: 5120, cacheRead: 768, cacheCreation: 4096, wants: 256},
		{name: "claude through openrouter", model: "openrouter/anthropic/claude-sonnet-4.5", prompt: 5120, cacheRead: 768, cacheCreation: 4096, wants: 256},
		{name: "bare openai name on bedrock", model: "us.openai.gpt-5.6-sol", prompt: 2000, cacheCreation: 1500, wants: 500},
		{name: "openai on bedrock mantle", model: "bedrock_mantle/openai.gpt-5.6-sol", prompt: 2000, cacheCreation: 1500, wants: 500},
		{name: "openai negative write is ignored", model: "openai/gpt-4o", prompt: 2000, cacheCreation: -100, wants: 2000},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.wants, billableInputTokens(tt.model, tt.prompt, tt.cacheRead, tt.cacheCreation, false))
		})
	}
}

func inputSideCostUSD(payload map[string]interface{}) float64 {
	const inputPrice, cacheWritePrice, cacheReadPrice = 2.00, 2.50, 0.10
	input := payload["inputTokenCount"].(float64)
	read := payload["cacheReadTokenCount"].(float64)
	write := payload["cacheCreationTokenCount"].(float64)
	return ((input-read)*inputPrice + write*cacheWritePrice + read*cacheReadPrice) / 1_000_000
}

func TestOpenAICacheWritesAreCountedOnce(t *testing.T) {
	tests := []struct {
		name    string
		model   string
		usage   string
		want    meteredCounts
		costUSD float64
	}{
		{name: "written to cache", model: "openai/gpt-6.1-sol", usage: openAICacheWriteUsage,
			want: meteredCounts{input: 500, cacheCreation: 1500, output: 10, total: 2010}, costUSD: 0.00475},
		{name: "written to cache, mirrored by LiteLLM", model: "gpt-6.1-sol", usage: liteLLMMirroredWriteUsage,
			want: meteredCounts{input: 500, cacheCreation: 1500, output: 10, total: 2010}, costUSD: 0.00475},
		{name: "written to cache, top-level field", model: "openai/gpt-6.1-sol", usage: topLevelCacheWriteUsage,
			want: meteredCounts{input: 500, cacheCreation: 1500, output: 10, total: 2010}, costUSD: 0.00475},
		{name: "written to cache on an Azure deployment", model: "azure/my-deployment", usage: liteLLMMirroredWriteUsage,
			want: meteredCounts{input: 500, cacheCreation: 1500, output: 10, total: 2010}, costUSD: 0.00475},
		{name: "read from cache", model: "openai/gpt-6.1-sol", usage: openAICacheReadUsage,
			want: meteredCounts{input: 2000, cacheRead: 1500, output: 10, total: 2010}, costUSD: 0.00115},
		{name: "read and written", model: "openai/gpt-6.1-sol", usage: openAICacheReadAndWriteUsage,
			want: meteredCounts{input: 1500, cacheRead: 1000, cacheCreation: 500, output: 10, total: 2010}, costUSD: 0.00235},
		{name: "no cache", model: "openai/gpt-6.1-sol", usage: openAIUncachedUsage,
			want: meteredCounts{input: 2000, output: 10, total: 2010}, costUSD: 0.00400},
		{name: "write larger than the prompt is left as reported", model: "openai/gpt-6.1-sol", usage: contradictoryWriteUsage,
			want: meteredCounts{input: 1000, cacheCreation: 1500, output: 10, total: 1010}, costUSD: 0.00575},
	}

	for _, tt := range tests {
		t.Run(tt.name+"/non-streaming", func(t *testing.T) {
			payload := meterCompletion(t, tt.model, tt.usage)
			assertCounts(t, tt.want, payload)
			assert.InDelta(t, tt.costUSD, inputSideCostUSD(payload), 1e-12)
		})
		t.Run(tt.name+"/streaming", func(t *testing.T) {
			payload := meterStream(t, tt.model, tt.usage)
			assertCounts(t, tt.want, payload)
			assert.InDelta(t, tt.costUSD, inputSideCostUSD(payload), 1e-12)
		})
	}
}

func TestOpenAICacheWriteLeavesTheStreamedPromptOnce(t *testing.T) {
	const opening = "data: {\"id\":\"s\",\"model\":\"gpt-6.1-sol\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"}}]}\n\n"
	usageChunk := func(usage string) string {
		return fmt.Sprintf("data: {\"choices\":[],\"usage\":%s}\n\n", usage)
	}
	const cacheOnlyUsage = `{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0,"prompt_tokens_details":{"cache_write_tokens":1500}}`

	tests := []struct {
		name   string
		events string
		want   meteredCounts
	}{
		{name: "usage repeated on two chunks", events: opening + usageChunk(openAICacheWriteUsage) + usageChunk(openAICacheWriteUsage) + "data: [DONE]\n\n",
			want: meteredCounts{input: 500, cacheCreation: 1500, output: 10, total: 2010}},
		{name: "write on a chunk with no prompt tokens", events: opening + usageChunk(cacheOnlyUsage) + usageChunk(openAIUncachedUsage) + "data: [DONE]\n\n",
			want: meteredCounts{input: 500, cacheCreation: 1500, output: 10, total: 2010}},
		{name: "ended before any prompt count", events: opening + usageChunk(cacheOnlyUsage),
			want: meteredCounts{cacheCreation: 1500}},
		{name: "ended before any write count", events: opening + usageChunk(openAIUncachedUsage),
			want: meteredCounts{input: 2000, output: 10, total: 2010}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertCounts(t, tt.want, meterStreamEvents(t, "gpt-6.1-sol", tt.events))
		})
	}
}

func TestOpenAIShapedCacheWritesAreCountedOnceUnderAnyName(t *testing.T) {
	tests := []struct {
		name    string
		usage   string
		want    meteredCounts
		costUSD float64
	}{
		{name: "written", usage: openAICacheWriteUsage,
			want: meteredCounts{input: 500, cacheCreation: 1500, output: 10, total: 2010}, costUSD: 0.00475},
		{name: "written, mirrored by LiteLLM", usage: liteLLMMirroredWriteUsage,
			want: meteredCounts{input: 500, cacheCreation: 1500, output: 10, total: 2010}, costUSD: 0.00475},
		{name: "read", usage: openAICacheReadUsage,
			want: meteredCounts{input: 2000, cacheRead: 1500, output: 10, total: 2010}, costUSD: 0.00115},
		{name: "read and written", usage: openAICacheReadAndWriteUsage,
			want: meteredCounts{input: 1500, cacheRead: 1000, cacheCreation: 500, output: 10, total: 2010}, costUSD: 0.00235},
		{name: "no cache", usage: openAIUncachedUsage,
			want: meteredCounts{input: 2000, output: 10, total: 2010}, costUSD: 0.00400},
		{name: "all written", usage: openAIAllWrittenUsage,
			want: meteredCounts{cacheCreation: 2000, output: 10, total: 2010}, costUSD: 0.00500},
		{name: "write larger than the prompt is left as reported", usage: contradictoryWriteUsage,
			want: meteredCounts{input: 1000, cacheCreation: 1500, output: 10, total: 1010}, costUSD: 0.00575},
	}
	for _, model := range []string{
		"team-fast", "perplexity/openai/gpt-6.1-sol", "databricks/databricks-gpt-6-1-sol", "daybreak-blue-latest",
	} {
		for _, tt := range tests {
			t.Run(model+"/"+tt.name+"/non-streaming", func(t *testing.T) {
				payload := meterCompletion(t, model, tt.usage)
				assertCounts(t, tt.want, payload)
				assertOpenAIPricedCost(t, model, tt.costUSD, payload)
			})
			t.Run(model+"/"+tt.name+"/streaming", func(t *testing.T) {
				payload := meterStream(t, model, tt.usage)
				assertCounts(t, tt.want, payload)
				assertOpenAIPricedCost(t, model, tt.costUSD, payload)
			})
		}
	}
}

func assertOpenAIPricedCost(t *testing.T, model string, wantUSD float64, payload map[string]interface{}) {
	t.Helper()
	if strings.HasPrefix(model, "databricks/") {
		return
	}
	assert.InDelta(t, wantUSD, inputSideCostUSD(payload), 1e-12)
}

func TestOpenAIShapedWriteLargerThanThePromptWarns(t *testing.T) {
	const warning = "metering the prompt count unchanged"
	t.Run("non-streaming", func(t *testing.T) {
		warnings := testutil.RecordWarnings(t)
		meterCompletion(t, "team-fast", contradictoryWriteUsage)
		assert.Contains(t, warnings.Joined(), warning)
	})
	t.Run("streaming", func(t *testing.T) {
		warnings := testutil.RecordWarnings(t)
		meterStream(t, "team-fast", contradictoryWriteUsage)
		assert.Contains(t, warnings.Joined(), warning)
	})
}

func TestCacheWriteLeavesThePromptByReplyShape(t *testing.T) {
	const taken, kept = 500, 2000
	tests := []struct {
		name  string
		model string
		usage string
		input float64
	}{
		{"xai", "xai/grok-4", liteLLMMirroredWriteUsage, taken},
		{"groq", "groq/openai/gpt-oss-120b", liteLLMMirroredWriteUsage, taken},
		{"deepseek", "deepseek/deepseek-chat", liteLLMMirroredWriteUsage, taken},
		{"dashscope", "dashscope/qwen3.7-max", liteLLMMirroredWriteUsage, taken},
		{"moonshot", "moonshot/kimi-k3", liteLLMMirroredWriteUsage, taken},
		{"openrouter without a known maker", "openrouter/moonshotai/kimi-k3", liteLLMMirroredWriteUsage, taken},
		{"grok on bedrock mantle", "bedrock_mantle/xai.grok-4.6", liteLLMMirroredWriteUsage, taken},
		{"gpt on bedrock mantle", "bedrock_mantle/openai.gpt-5.6-sol", liteLLMMirroredWriteUsage, taken},
		{"bare gpt bedrock id", "us.openai.gpt-5.6-sol", liteLLMMirroredWriteUsage, taken},
		{"github copilot with the top-level field", "github_copilot/gpt-6.1-sol", claudeShapedWriteUsage, taken},
		{"claude name", "databricks/databricks-claude-opus-4-6", claudeShapedWriteUsage, taken},
		{"alias, top-level zero beside a nested write", "team-fast", zeroTopLevelBesideWriteUsage, taken},

		{"alias, claude-shaped", "team-fast", claudeShapedWriteUsage, kept},
		{"alias, only the top-level field", "team-fast", topLevelCacheWriteUsage, kept},
		{"alias, only the nested creation field", "team-fast", nestedCreationOnlyUsage, kept},
		{"databricks gpt, top-level field", "databricks/databricks-gpt-6-1-sol", claudeShapedWriteUsage, kept},
		{"gemini", "gemini/gemini-2.5-flash", claudeShapedWriteUsage, kept},
		{"vertex gemini", "vertex_ai/gemini-2.5-pro", claudeShapedWriteUsage, kept},
		{"nova on bedrock", "bedrock/us.amazon.nova-pro-v1:0", claudeShapedWriteUsage, kept},
		{"gpt on bedrock", "bedrock/us.openai.gpt-5.6-sol", liteLLMMirroredWriteUsage, kept},
		{"grok on bedrock", "bedrock/us.xai.grok-4.6", liteLLMMirroredWriteUsage, kept},
	}
	for _, tt := range tests {
		want := meteredCounts{input: tt.input, cacheCreation: 1500, output: 10, total: 2010}
		t.Run(tt.name+"/non-streaming", func(t *testing.T) {
			assertCounts(t, want, meterCompletion(t, tt.model, tt.usage))
		})
		t.Run(tt.name+"/streaming", func(t *testing.T) {
			assertCounts(t, want, meterStream(t, tt.model, tt.usage))
		})
	}
}

func TestStreamedOpenAIShapedWriteLeavesThePromptOnce(t *testing.T) {
	const (
		opening      = "data: {\"id\":\"s\",\"model\":\"team-fast\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"}}]}\n\n"
		done         = "data: [DONE]\n\n"
		errorEvent   = "data: {\"error\":{\"message\":\"upstream failed\"}}\n\n"
		writeOnly    = `{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0,"prompt_tokens_details":{"cache_write_tokens":1500}}`
		topLevelOnly = `{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0,"cache_creation_input_tokens":1500}`
	)
	usageChunk := func(usage string) string {
		return fmt.Sprintf("data: {\"choices\":[],\"usage\":%s}\n\n", usage)
	}
	groqChunk := func(usage string) string {
		return fmt.Sprintf("data: {\"choices\":[],\"x_groq\":{\"usage\":%s}}\n\n", usage)
	}
	written, uncached, claudeShaped := usageChunk(openAICacheWriteUsage), usageChunk(openAIUncachedUsage), usageChunk(claudeShapedWriteUsage)
	taken := meteredCounts{input: 500, cacheCreation: 1500, output: 10, total: 2010}
	kept := meteredCounts{input: 2000, cacheCreation: 1500, output: 10, total: 2010}

	tests := []struct {
		name   string
		events string
		want   meteredCounts
		fails  bool
	}{
		{name: "usage repeated", events: opening + written + written + done, want: taken},
		{name: "write before the prompt", events: opening + usageChunk(writeOnly) + uncached + done, want: taken},
		{name: "write after the prompt", events: opening + uncached + usageChunk(writeOnly) + done, want: taken},
		{name: "later chunk without a write", events: opening + written + uncached + done, want: taken},
		{name: "groq usage", events: opening + groqChunk(openAICacheWriteUsage) + done, want: taken},
		{name: "claude shape then openai shape", events: opening + claudeShaped + written + done, want: kept},
		{name: "openai shape then claude shape", events: opening + written + claudeShaped + done, want: kept},
		{name: "claude shape before the prompt", events: opening + usageChunk(topLevelOnly) + written + done, want: kept},
		{name: "claude shape between openai shapes", events: opening + written + claudeShaped + written + done, want: kept},
		{name: "ended before any prompt count", events: opening + usageChunk(writeOnly), want: meteredCounts{cacheCreation: 1500}},
		{name: "ended before any write count", events: opening + uncached, want: meteredCounts{input: 2000, output: 10, total: 2010}},
		{name: "ended after the usage", events: opening + written, want: taken},
		{name: "failed after the usage", events: opening + written + errorEvent, want: taken, fails: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			payload, err := drainStreamEvents(t, "team-fast", tt.events)
			assert.Equal(t, tt.fails, err != nil)
			assertCounts(t, tt.want, payload)
		})
	}
}
