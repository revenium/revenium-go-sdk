package fal

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/revenium/revenium-go-sdk/core"
	"github.com/revenium/revenium-go-sdk/core/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func answerAsFal(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasSuffix(r.URL.Path, "/stream"):
		_, _ = w.Write([]byte("data: {\"output\":\"hi\"}\n\ndata: [DONE]\n\n"))
	case strings.HasSuffix(r.URL.Path, "/status"):
		_, _ = w.Write([]byte(`{"status":"COMPLETED","request_id":"req-1"}`))
	default:
		_, _ = w.Write([]byte(`{"request_id":"req-1","images":[{"url":"https://x/i.png"}]}`))
	}
}

func TestStandaloneClientWithKeysOnly_CallsFalsDefaultAddresses(t *testing.T) {
	cases := []struct {
		name        string
		call        func(*ReveniumFal) error
		wantAddress string
		wantHost    string
	}{
		{"run", func(r *ReveniumFal) error {
			_, err := r.Run(context.Background(), "fal-ai/flux/dev", nil, nil)
			return err
		}, "https://fal.run/fal-ai/flux/dev", "https://fal.run/"},
		{"generate", func(r *ReveniumFal) error {
			_, err := r.GenerateImage(context.Background(), "flux/dev", &FalRequest{Prompt: "cat"})
			return err
		}, "https://fal.run/fal-ai/flux/dev", "https://fal.run/"},
		{"stream", func(r *ReveniumFal) error {
			events, err := r.Stream(context.Background(), "fal-ai/flux/dev", nil, nil)
			if err != nil {
				return err
			}
			for range events {
			}
			return nil
		}, "https://fal.run/fal-ai/flux/dev/stream", "https://fal.run/"},
		{"subscribe", func(r *ReveniumFal) error {
			_, err := r.Subscribe(context.Background(), "fal-ai/flux/dev", nil, nil)
			return err
		}, "https://queue.fal.run/fal-ai/flux/dev", "https://queue.fal.run/"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FAL_BASE_URL", "https://fal-from-environment.example")
			t.Setenv("FAL_QUEUE_BASE_URL", "https://queue-from-environment.example")
			falServer := httptest.NewServer(http.HandlerFunc(answerAsFal))
			t.Cleanup(falServer.Close)
			target, err := url.Parse(falServer.URL)
			require.NoError(t, err)
			meteringServer := testutil.NewMockMeteringServer()
			t.Cleanup(meteringServer.Close)

			client, err := NewReveniumFal(&Config{
				FalAPIKey: "test-key",
				Revenium:  &core.ReveniumConfig{APIKey: "hak_test_key_123", BaseURL: meteringServer.URL()},
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = client.Close() })
			transport := &testutil.AddressRecorder{Target: target}
			client.falClient.httpClient.Transport = transport

			require.NoError(t, tc.call(client))

			require.NotEmpty(t, transport.Addresses)
			assert.Equal(t, tc.wantAddress, transport.Addresses[0])
			for _, address := range transport.Addresses {
				assert.True(t, strings.HasPrefix(address, tc.wantHost), address)
			}
		})
	}
}

func TestLoadFromEnv_FillsFalsAddresses(t *testing.T) {
	cases := []struct {
		name             string
		baseVariable     string
		queueVariable    string
		wantBaseAddress  string
		wantQueueAddress string
	}{
		{"variables empty", "", "", "https://fal.run", "https://queue.fal.run"},
		{"variables set", "https://fal.example", "https://queue.example", "https://fal.example", "https://queue.example"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("REVENIUM_ENV_FILES_DISABLE", "true")
			t.Setenv("FAL_BASE_URL", tc.baseVariable)
			t.Setenv("FAL_QUEUE_BASE_URL", tc.queueVariable)
			cfg := &Config{}

			require.NoError(t, cfg.loadFromEnv())

			assert.Equal(t, tc.wantBaseAddress, cfg.FalBaseURL)
			assert.Equal(t, tc.wantQueueAddress, cfg.QueueBaseURL)
		})
	}
}
