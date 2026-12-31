package runway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/revenium/revenium-go-sdk/core"
	"github.com/revenium/revenium-go-sdk/core/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStandaloneClientWithoutAnAddress_CallsRunwaysDefaultAddress(t *testing.T) {
	cases := []struct {
		name          string
		ownVersion    string
		wantedVersion string
	}{
		{"keys only", "", "2024-11-06"},
		{"own version", "2099-01-01", "2099-01-01"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("RUNWAY_BASE_URL", "https://runway-from-environment.example")
			t.Setenv("RUNWAY_VERSION", "2000-01-01")
			runwayServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"id":"task-1","status":"SUCCEEDED","output":["https://x/v.mp4"]}`))
			}))
			t.Cleanup(runwayServer.Close)
			target, err := url.Parse(runwayServer.URL)
			require.NoError(t, err)
			meteringServer := testutil.NewMockMeteringServer()
			t.Cleanup(meteringServer.Close)

			client, err := NewReveniumRunway(&Config{
				RunwayAPIKey:  "test-key",
				RunwayVersion: tc.ownVersion,
				Revenium:      &core.ReveniumConfig{APIKey: "hak_test_key_123", BaseURL: meteringServer.URL()},
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = client.Close() })
			transport := &testutil.AddressRecorder{Target: target}
			client.runwayClient.httpClient.Transport = transport

			_, err = client.ImageToVideo(context.Background(), &ImageToVideoRequest{PromptImage: "https://x/i.png"}, nil)
			require.NoError(t, err)

			assert.Equal(t, []string{
				"https://api.dev.runwayml.com/v1/image_to_video",
				"https://api.dev.runwayml.com/v1/tasks/task-1",
			}, transport.Addresses)
			var versions []string
			for _, header := range transport.Headers {
				versions = append(versions, header.Get("X-Runway-Version"))
			}
			assert.Equal(t, []string{tc.wantedVersion, tc.wantedVersion}, versions)
		})
	}
}

func TestLoadFromEnv_FillsRunwaysAddressAndVersion(t *testing.T) {
	cases := []struct {
		name            string
		addressVariable string
		versionVariable string
		wantAddress     string
		wantVersion     string
	}{
		{"variables empty", "", "", "https://api.dev.runwayml.com", "2024-11-06"},
		{"variables set", "https://runway.example", "2099-01-01", "https://runway.example", "2099-01-01"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("REVENIUM_ENV_FILES_DISABLE", "true")
			t.Setenv("RUNWAY_BASE_URL", tc.addressVariable)
			t.Setenv("RUNWAY_VERSION", tc.versionVariable)
			cfg := &Config{}

			require.NoError(t, cfg.LoadFromEnv())

			assert.Equal(t, tc.wantAddress, cfg.RunwayBaseURL)
			assert.Equal(t, tc.wantVersion, cfg.RunwayVersion)
		})
	}
}
