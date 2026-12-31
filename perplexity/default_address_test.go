package perplexity

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/revenium/revenium-go-sdk/core"
	"github.com/revenium/revenium-go-sdk/core/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStandaloneClientWithKeysOnly_CallsPerplexitysDefaultAddress(t *testing.T) {
	t.Setenv("PERPLEXITY_API_BASE_URL", "https://perplexity-from-environment.example")
	t.Setenv("OPENAI_BASE_URL", "https://openai-from-environment.example")
	perplexityServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"pplx-1","object":"chat.completion","model":"sonar","choices":[]}`))
	}))
	t.Cleanup(perplexityServer.Close)
	target, err := url.Parse(perplexityServer.URL)
	require.NoError(t, err)

	meteringServer := testutil.NewMockMeteringServer()
	t.Cleanup(meteringServer.Close)

	client, err := NewReveniumPerplexity(&Config{
		PerplexityAPIKey: "pplx-test",
		Revenium:         &core.ReveniumConfig{APIKey: "hak_test_key_123", BaseURL: meteringServer.URL()},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	transport := &testutil.AddressRecorder{Target: target}
	providerClient := client.GetOpenAIClient()

	_, err = providerClient.Chat.Completions.New(context.Background(), openai.ChatCompletionNewParams{
		Model:    "sonar",
		Messages: []openai.ChatCompletionMessageParamUnion{openai.UserMessage("hi")},
	}, option.WithHTTPClient(&http.Client{Transport: transport}), option.WithMaxRetries(0))
	require.NoError(t, err)

	assert.Equal(t, []string{"https://api.perplexity.ai/chat/completions"}, transport.Addresses)
}
