package google

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/revenium/revenium-go-sdk/core"
	"github.com/revenium/revenium-go-sdk/core/metering"
	"github.com/revenium/revenium-go-sdk/core/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genai"
)

func newPollerAgainst(t *testing.T, provider Provider, submitter *stubbedClient) *stubbedClient {
	t.Helper()
	revenium := testutil.NewMockMeteringServer()
	t.Cleanup(revenium.Close)
	client := newClientAgainst(t, provider, submitter.provider.server.URL, &core.ReveniumConfig{APIKey: "hak_test", BaseURL: revenium.URL()})
	return &stubbedClient{client: client, provider: submitter.provider, revenium: revenium}
}

func TestVeoPolledByAnotherClientIsRecordedOnceByThePoller(t *testing.T) {
	submitter := newStubbedClient(t, ProviderVertexAI, vertexVeo(2).handle)
	op, err := submitter.client.Models().GenerateVideo(context.Background(), vertexVeoModel, "a cat surfing", nil, nil)
	require.NoError(t, err)

	poller := newPollerAgainst(t, ProviderVertexAI, submitter)
	pollCtx := core.WithUsageMetadata(context.Background(), map[string]interface{}{"traceId": "worker-trace"})
	for !op.Done {
		op, err = poller.client.GetGenaiClient().Operations.GetVideosOperation(pollCtx, op, nil)
		require.NoError(t, err)
	}
	_, err = poller.client.GetGenaiClient().Operations.GetVideosOperation(pollCtx, op, nil)
	require.NoError(t, err)

	record := singleRecord(t, poller)
	assertVideoRecord(t, record, vertexVeoRecordModel, veoDefaultClipSeconds*2)
	assert.Equal(t, "worker-trace", record["traceId"])
	assert.Equal(t, operationTransactionID(vertexVeoOperation), record["transactionId"])
	assert.Empty(t, submitter.records(t), "the submitting client never saw the video finish")
}

func TestGeminiVeoOperationStartedEarlierIsRecordedByItsPoller(t *testing.T) {
	c := newStubbedClient(t, ProviderGoogleAI, geminiVeo(2).handle)

	pollLikeGoogleDocs(t, c, &genai.GenerateVideosOperation{Name: geminiVeoOperation})

	record := singleRecord(t, c)
	assertVideoRecord(t, record, geminiVeoModel, veoDefaultClipSeconds*2)
	assert.Equal(t, "gemini", record["provider"])
	assert.Equal(t, operationTransactionID(geminiVeoOperation), record["transactionId"])
}

func TestGeminiVeoOperationStartedEarlierIsRecordedWhenAwaited(t *testing.T) {
	fastVideoPolling(t)
	c := newStubbedClient(t, ProviderGoogleAI, geminiVeo(1).handle)

	_, err := c.client.Models().WaitForVideo(context.Background(), geminiVeoModel, &genai.GenerateVideosOperation{Name: geminiVeoOperation}, "generation", secondsOf(4))
	require.NoError(t, err)

	record := singleRecord(t, c)
	assertVideoRecord(t, record, geminiVeoModel, 4)
	assert.Equal(t, "gemini", record["provider"])
	assert.Equal(t, operationTransactionID(geminiVeoOperation), record["transactionId"])
}

func TestVeoRecordedByTheSubmitterAndAPollerSharesItsIdsWhateverEitherCallerSet(t *testing.T) {
	callerIDs := map[string]interface{}{"transactionId": "order-42", "idempotencyKey": "veo-job-7"}
	cases := []struct {
		name              string
		submitterMetadata map[string]interface{}
		pollerMetadata    map[string]interface{}
		pollerFirst       bool
	}{
		{"submitter sets ids and records first", callerIDs, nil, false},
		{"poller sets ids and records first", nil, callerIDs, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fastVideoPolling(t)
			submitter := newStubbedClient(t, ProviderVertexAI, vertexVeo(1).handle)
			submitCtx := core.WithUsageMetadata(context.Background(), tc.submitterMetadata)
			op, err := submitter.client.Models().GenerateVideo(submitCtx, vertexVeoModel, "a cat surfing", nil, secondsOf(4))
			require.NoError(t, err)
			poller := newPollerAgainst(t, ProviderVertexAI, submitter)
			pollCtx := core.WithUsageMetadata(context.Background(), tc.pollerMetadata)
			waitInSubmitter := func() {
				_, err := submitter.client.Models().WaitForVideo(submitCtx, vertexVeoModel, op, "", nil)
				require.NoError(t, err)
			}
			pollInPoller := func() {
				polled := op
				for !polled.Done {
					polled, err = poller.client.GetGenaiClient().Operations.GetVideosOperation(pollCtx, polled, nil)
					require.NoError(t, err)
				}
			}

			if tc.pollerFirst {
				pollInPoller()
				waitInSubmitter()
			} else {
				waitInSubmitter()
				pollInPoller()
			}

			operationID := operationTransactionID(vertexVeoOperation)
			for _, side := range []*stubbedClient{submitter, poller} {
				assert.Equal(t, operationID, singleRecord(t, side)["transactionId"])
				assert.Equal(t, operationID, side.revenium.GetRequests()[0].Headers.Get("Idempotency-Key"))
			}
			withCallerIDs := submitter
			if tc.pollerMetadata != nil {
				withCallerIDs = poller
			}
			assert.Equal(t, "order-42", singleRecord(t, withCallerIDs)["traceId"], "the caller's transactionId is kept as the trace id")
		})
	}
}

func TestVeoFailurePolledByAnotherClientIsRecordedOnceAsError(t *testing.T) {
	submitter := newStubbedClient(t, ProviderVertexAI, failedVeo().handle)
	op, err := submitter.client.Models().GenerateVideo(context.Background(), vertexVeoModel, "a cat surfing", nil, nil)
	require.NoError(t, err)

	poller := newPollerAgainst(t, ProviderVertexAI, submitter)
	for !op.Done {
		op, err = poller.client.GetGenaiClient().Operations.GetVideosOperation(context.Background(), op, nil)
		require.NoError(t, err)
	}

	record := singleRecord(t, poller)
	assert.Equal(t, vertexVeoRecordModel, record["model"])
	assert.Equal(t, "ERROR", record["stopReason"])
	assert.Equal(t, 0.0, record["durationSeconds"])
}

func TestFinishedOperationThatIsNotVeoIsNotRecorded(t *testing.T) {
	var sent []*metering.MeteringPayload
	tracker := newVideoTracker(ProviderGoogleAI, func(p *metering.MeteringPayload) { sent = append(sent, p) })

	for _, name := range []string{
		"tunedModels/my-model/operations/op1",
		"fileSearchStores/store/operations/op1",
		"models/gemini-3.5-flash/operations/op1",
		"operations/op1",
	} {
		tracker.observe(context.Background(), []byte(`{"name":"`+name+`","done":true,"response":{}}`))
	}

	assert.Empty(t, sent)
}

type watchedBody struct {
	io.Reader
	read bool
}

func (b *watchedBody) Read(p []byte) (int, error) {
	b.read = true
	return b.Reader.Read(p)
}

func (b *watchedBody) Close() error { return nil }

type cannedResponse struct{ body *watchedBody }

func (c cannedResponse) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: c.body}, nil
}

func pollThroughTracker(t *testing.T, method, path string) (bodyRead bool, records int) {
	t.Helper()
	var sent []*metering.MeteringPayload
	tracker := newVideoTracker(ProviderGoogleAI, func(p *metering.MeteringPayload) { sent = append(sent, p) })
	body := &watchedBody{Reader: strings.NewReader(`{"name":"` + geminiVeoOperation + `","done":true,"response":{}}`)}
	transport := &videoOperationTransport{base: cannedResponse{body: body}, tracker: tracker}
	req, err := http.NewRequest(method, "https://generativelanguage.googleapis.com"+path, nil)
	require.NoError(t, err)

	resp, err := transport.RoundTrip(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	return body.read, len(sent)
}

func TestOperationPollsThatAreNotVeoAreNotRead(t *testing.T) {
	for _, poll := range []struct{ method, path string }{
		{http.MethodGet, "/v1beta/tunedModels/my-model/operations/op1"},
		{http.MethodGet, "/v1beta1/projects/p1/locations/us-central1/tuningJobs/123/operations/op1"},
		{http.MethodGet, "/v1beta/batches/123/operations/op1"},
		{http.MethodGet, "/v1beta/models/gemini-3.5-flash/operations/op1"},
		{http.MethodPost, "/v1beta1/projects/p1/locations/us-central1/publishers/google/models/imagen-4.0-generate-001:fetchPredictOperation"},
	} {
		read, records := pollThroughTracker(t, poll.method, poll.path)
		assert.False(t, read, poll.path)
		assert.Zero(t, records, poll.path)
	}
}

func TestVeoOperationPollsAreRead(t *testing.T) {
	for _, poll := range []struct{ method, path string }{
		{http.MethodGet, "/v1beta/" + geminiVeoOperation},
		{http.MethodPost, "/v1beta1/projects/p1/locations/us-central1/publishers/google/models/" + vertexVeoModel + ":fetchPredictOperation"},
	} {
		read, records := pollThroughTracker(t, poll.method, poll.path)
		assert.True(t, read, poll.path)
		assert.Equal(t, 1, records, poll.path)
	}
}

func TestVeoModelOfOperation(t *testing.T) {
	cases := map[string]string{
		geminiVeoOperation: geminiVeoModel,
		vertexVeoOperation: vertexVeoModel,
	}
	for name, want := range cases {
		model, ok := veoModelOfOperation(name)
		assert.True(t, ok, name)
		assert.Equal(t, want, model)
	}
	_, ok := veoModelOfOperation("models/imagen-4.0-generate-001/operations/op1")
	assert.False(t, ok)
}

func TestVeoSubmittedAndPolledByOneClientKeepsTheRequestedLength(t *testing.T) {
	c := newStubbedClient(t, ProviderVertexAI, vertexVeo(1).handle)

	op, err := c.client.Models().GenerateVideo(context.Background(), vertexVeoModel, "a cat surfing", nil, secondsOf(4))
	require.NoError(t, err)
	pollLikeGoogleDocs(t, c, op)

	assertVideoRecord(t, singleRecord(t, c), vertexVeoRecordModel, 4)
}

func TestReadmeSaysWhichProcessRecordsAVeoVideo(t *testing.T) {
	readme, err := os.ReadFile(filepath.Join("..", "README.md"))
	require.NoError(t, err)
	text := strings.Join(strings.Fields(string(readme)), " ")

	assert.Contains(t, text, "the polling process records it")
	assert.Contains(t, text, "is recorded at 8 seconds per video; to record the requested length there, wait with `WaitForVideo()`")
}

func TestReadmeSaysVeoRunsOnVertexAIFromGenaiV178(t *testing.T) {
	for _, document := range []string{"README.md", "llms-full.txt"} {
		content, err := os.ReadFile(filepath.Join("..", document))
		require.NoError(t, err)
		text := strings.Join(strings.Fields(string(content)), " ")

		assert.Contains(t, text, "| `Models().GenerateVideo()` / `GenerateVideoFromSource()` | Veo video generation on Vertex AI, returns the long-running operation |", document)
		assert.Contains(t, text, "from genai v1.78.0, `GenerateVideo()` and `GenerateVideoFromSource()` on the Gemini API", document)
		assert.Contains(t, text, "returns genai's error and is not recorded. A Veo operation already started on the Gemini API is still recorded when it is polled.", document)
	}
}
