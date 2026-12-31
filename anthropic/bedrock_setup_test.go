package anthropic

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/revenium/revenium-go-sdk/core"
)

const usableContainerCredentials = `{"AccessKeyId":"ASIACONTAINER","SecretAccessKey":"secret","Token":"container-token","Expiration":"2099-01-01T00:00:00Z"}`

func bedrockConfigWithoutKeys(meteringURL string) *Config {
	cfg := bedrockConfig(meteringURL)
	cfg.AWSAccessKeyID, cfg.AWSSecretAccessKey = "", ""
	cfg.BaseURL = "https://bedrock-runtime.us-east-1.amazonaws.com"
	return cfg
}

func clearAWSKeys(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"AWS_ACCESS_KEY_ID", "AWS_ACCESS_KEY", "AWS_SECRET_ACCESS_KEY", "AWS_SECRET_KEY", "AWS_SESSION_TOKEN",
		"AWS_WEB_IDENTITY_TOKEN_FILE", "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "AWS_CONTAINER_CREDENTIALS_FULL_URI",
	} {
		t.Setenv(name, "")
	}
}

func serveCredentialLookups(t *testing.T, addressVariable string, status int, answer string) *atomic.Int32 {
	t.Helper()
	var lookups atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		lookups.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(server.Close)
	t.Setenv(addressVariable, server.URL)
	return &lookups
}

func serveContainerCredentials(t *testing.T) *atomic.Int32 {
	t.Helper()
	return serveCredentialLookups(t, "AWS_CONTAINER_CREDENTIALS_FULL_URI", http.StatusOK, usableContainerCredentials)
}

const profileThatAssumesARole = "[base]\naws_access_key_id = AKIABASE\naws_secret_access_key = secret\n" +
	"[work]\nrole_arn = arn:aws:iam::123456789012:role/x\nsource_profile = base\n"

const throttledRoleLookup = `<ErrorResponse><Error><Code>Throttling</Code><Message>Rate exceeded</Message></Error></ErrorResponse>`

func hangCredentialLookups(t *testing.T, addressVariable string) (recovered *atomic.Bool) {
	t.Helper()
	recovered = &atomic.Bool{}
	testEnded := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if recovered.Load() {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(usableContainerCredentials))
			return
		}
		select {
		case <-testEnded:
			w.WriteHeader(http.StatusBadRequest)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(testEnded) })
	t.Setenv(addressVariable, server.URL)
	return recovered
}

func sharedCredentialsFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "credentials")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", path)
	return path
}

func writeSharedToken(t *testing.T, path, profile, token string) {
	t.Helper()
	content := "[" + profile + "]\naws_access_key_id = ASIASHARED\naws_secret_access_key = secret\naws_session_token = " + token + "\n"
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func callBedrock(r *ReveniumAnthropic) error {
	return callBedrockUnder(context.Background(), r)
}

func callBedrockWithin(r *ReveniumAnthropic, limit time.Duration) error {
	return within(limit, callBedrockUnder, r)
}

func within(limit time.Duration, call func(context.Context, *ReveniumAnthropic) error, r *ReveniumAnthropic) error {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	return call(ctx, r)
}

func callBedrockUnder(ctx context.Context, r *ReveniumAnthropic) error {
	_, err := r.Messages().CreateMessage(ctx, messageParams("claude-haiku-4-5-20251001"))
	return err
}

func streamBedrock(r *ReveniumAnthropic) error {
	return streamBedrockUnder(context.Background(), r)
}

func streamBedrockUnder(ctx context.Context, r *ReveniumAnthropic) error {
	_, err := readStreamedTurn(ctx, r, "claude-haiku-4-5-20251001")
	return err
}

type streamedTurn struct {
	text                              string
	inputTokens, outputTokens, events int
}

func readStreamedTurn(ctx context.Context, r *ReveniumAnthropic, model string) (streamedTurn, error) {
	stream, err := r.Messages().CreateMessageStream(ctx, messageParams(model))
	if err != nil {
		return streamedTurn{}, err
	}
	wrapper := stream.(*StreamingWrapper)
	var turn streamedTurn
	for wrapper.Next() {
		turn.events++
	}
	err = errors.Join(wrapper.Err(), wrapper.Close())
	turn.text, _ = wrapper.capturedReply()
	turn.inputTokens, turn.outputTokens, _ = wrapper.GetTokenCounts()
	return turn, err
}

func invokeStreamOf(firstText, secondText string, inputTokens, outputTokens int) []bedrockEvent {
	return invokeStreamChunks(
		fmt.Sprintf(`{"type":"message_start","message":{"type":"message","role":"assistant","content":[],"usage":{"input_tokens":%d,"output_tokens":1}}}`, inputTokens),
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%q}}`, firstText),
		fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%q}}`, secondText),
		`{"type":"content_block_stop","index":0}`,
		fmt.Sprintf(`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":%d}}`, outputTokens),
		`{"type":"message_stop"}`,
	)
}

func converseStreamOf(firstText, secondText string, inputTokens, outputTokens int) []bedrockEvent {
	return []bedrockEvent{
		{eventType: "messageStart", payload: `{"role":"assistant"}`},
		{eventType: "contentBlockDelta", payload: fmt.Sprintf(`{"contentBlockIndex":0,"delta":{"text":%q}}`, firstText)},
		{eventType: "contentBlockDelta", payload: fmt.Sprintf(`{"contentBlockIndex":0,"delta":{"text":%q}}`, secondText)},
		{eventType: "contentBlockStop", payload: `{"contentBlockIndex":0}`},
		{eventType: "messageStop", payload: `{"stopReason":"end_turn"}`},
		{eventType: "metadata", payload: fmt.Sprintf(`{"usage":{"inputTokens":%d,"outputTokens":%d,"totalTokens":%d},"metrics":{"latencyMs":1}}`,
			inputTokens, outputTokens, inputTokens+outputTokens)},
	}
}

func serveBedrock(t *testing.T, handler http.HandlerFunc) *atomic.Int32 {
	t.Helper()
	var connections atomic.Int32
	server := httptest.NewUnstartedServer(handler)
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	server.Start()
	t.Cleanup(server.Close)
	isolateAWSEnvironment(t, server.URL)
	return &connections
}

func holdStreamsUntilAllAreOpen(ctx context.Context, streams int32, next http.HandlerFunc) http.HandlerFunc {
	var opened atomic.Int32
	allOpen := make(chan struct{})
	return func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "-stream") {
			w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
			w.(http.Flusher).Flush()
			if opened.Add(1) == streams {
				close(allOpen)
			}
			select {
			case <-allOpen:
			case <-ctx.Done():
				return
			}
		}
		next(w, r)
	}
}

func answerOnlyFullyWrittenRequests(ctx context.Context, next http.HandlerFunc) (context.Context, http.HandlerFunc) {
	written := make(chan struct{}, 1)
	traced := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteRequest: func(httptrace.WroteRequestInfo) {
			select {
			case written <- struct{}{}:
			case <-ctx.Done():
			}
		},
	})
	return traced, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-written:
			next(w, r)
		case <-ctx.Done():
		}
	}
}

func TestBedrockCallsFromOneClientShareOneAWSSetup(t *testing.T) {
	for _, tc := range []struct {
		name        string
		useConverse bool
		answer      string
		streamOf    func(firstText, secondText string, inputTokens, outputTokens int) []bedrockEvent
	}{
		{"InvokeModel", false, invokeModelAnswer, invokeStreamOf},
		{"Converse", true, converseAnswer("end_turn", `{"inputTokens":10,"outputTokens":6,"totalTokens":16}`), converseStreamOf},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const callsOfEachKind = 8
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			ctx = core.WithUsageMetadata(ctx, map[string]interface{}{"capturePrompts": true})

			var stubs [callsOfEachKind]*bedrockStub
			var sent, read [callsOfEachKind]streamedTurn
			bedrock := http.NewServeMux()
			for i := range callsOfEachKind {
				inputTokens, outputTokens := 100+i, 200+i
				events := tc.streamOf("reply for ", modelOfCall(i), inputTokens, outputTokens)
				sent[i] = streamedTurn{"reply for " + modelOfCall(i), inputTokens, outputTokens, len(events)}
				stubs[i] = &bedrockStub{status: http.StatusOK, responseBody: tc.answer, streamEvents: events}
				bedrock.HandleFunc("/model/anthropic."+modelOfCall(i)+"/", stubs[i].serve)
			}
			serveBedrock(t, holdStreamsUntilAllAreOpen(ctx, callsOfEachKind, bedrock.ServeHTTP))
			clearAWSKeys(t)
			lookups := serveContainerCredentials(t)
			cfg := bedrockConfigWithoutKeys(newMeteringMock(t).URL())
			cfg.BedrockUseConverse = tc.useConverse
			r := newBedrockAnthropic(t, cfg)

			errs := make(chan error, 2*callsOfEachKind)
			for i := range callsOfEachKind {
				go func() {
					_, err := r.Messages().CreateMessage(ctx, messageParams(modelOfCall(i)))
					errs <- err
				}()
				go func() {
					var err error
					read[i], err = readStreamedTurn(ctx, r, modelOfCall(i))
					errs <- err
				}()
			}
			for range 2 * callsOfEachKind {
				require.NoError(t, <-errs)
			}

			assert.Equal(t, sent, read)
			for _, stub := range stubs {
				assert.Len(t, stub.received(), 2)
			}
			assert.Equal(t, int32(1), lookups.Load())
		})
	}
}

func modelOfCall(i int) string {
	return fmt.Sprintf("claude-call-%d", i)
}

func TestBedrockCallsFromOneClientReuseOneConnection(t *testing.T) {
	limited, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	stub := &bedrockStub{status: http.StatusOK, responseBody: invokeModelAnswer, streamEvents: invokeStreamChunks(turnStreamEvents("")...)}
	ctx, serve := answerOnlyFullyWrittenRequests(limited, stub.serve)
	connections := serveBedrock(t, serve)
	r, err := NewReveniumAnthropic(bedrockConfig(newMeteringMock(t).URL()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	for range 10 {
		require.NoError(t, callBedrockUnder(ctx, r))
	}
	for range 10 {
		require.NoError(t, streamBedrockUnder(ctx, r))
	}

	assert.Equal(t, int32(1), connections.Load())
}

func TestBedrockKeepsItsAWSSetupWhenBedrockRefusesOneRequest(t *testing.T) {
	stub := newBedrockStub(t)
	stub.respondWith(invokeModelAnswer)
	stub.rejectWith(http.StatusBadRequest, "ValidationException")
	clearAWSKeys(t)
	lookups := serveContainerCredentials(t)
	r := newBedrockAnthropic(t, bedrockConfigWithoutKeys(newMeteringMock(t).URL()))

	require.Error(t, callBedrock(r))
	stub.rejectWith(http.StatusOK, "")
	require.NoError(t, callBedrock(r))

	assert.Equal(t, int32(1), lookups.Load())
}

func TestBedrockCallSucceedsAfterItsFailedCredentialLookupIsCorrected(t *testing.T) {
	const roleWithBadARN = "[base]\naws_access_key_id = AKIABASE\naws_secret_access_key = secret\n" +
		"[work]\nrole_arn = not-a-role\nsource_profile = base\n"
	for _, tc := range []struct {
		name, configProfile, correctedProfile string
		breakLookup                           func(t *testing.T, credentialsPath string)
	}{
		{"named profile is missing", "work", "work", func(*testing.T, string) {}},
		{"no default credentials", "", "default", func(*testing.T, string) {}},
		{"role lookup answered 400", "work", "work", func(t *testing.T, credentialsPath string) {
			serveCredentialLookups(t, "AWS_ENDPOINT_URL_STS", http.StatusBadRequest, "")
			require.NoError(t, os.WriteFile(credentialsPath, []byte(roleWithBadARN), 0o600))
		}},
		{"container lookup answered 400", "", "default", func(t *testing.T, _ string) {
			serveCredentialLookups(t, "AWS_CONTAINER_CREDENTIALS_FULL_URI", http.StatusBadRequest, `{"code":"InvalidRequest"}`)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := newBedrockStub(t)
			stub.respondWith(invokeModelAnswer)
			clearAWSKeys(t)
			credentialsPath := sharedCredentialsFile(t)
			tc.breakLookup(t, credentialsPath)
			cfg := bedrockConfigWithoutKeys(newMeteringMock(t).URL())
			cfg.AWSProfile = tc.configProfile
			r := newBedrockAnthropic(t, cfg)

			require.Error(t, callBedrock(r))
			require.Empty(t, stub.received())
			t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", "")
			writeSharedToken(t, credentialsPath, tc.correctedProfile, "corrected-token")

			require.NoError(t, callBedrock(r))
			assert.Equal(t, "corrected-token", stub.onlyRequest(t).securityToken)
		})
	}
}

func TestBedrockCallSucceedsAfterACredentialLookupOutlastsTheCallersLimit(t *testing.T) {
	for _, tc := range []struct {
		name, addressVariable, profile, credentials, wantToken string
		recoverLookup                                          func(t *testing.T, credentialsPath string, recovered *atomic.Bool)
	}{
		{
			name: "container lookup recovers", addressVariable: "AWS_CONTAINER_CREDENTIALS_FULL_URI", wantToken: "container-token",
			recoverLookup: func(_ *testing.T, _ string, recovered *atomic.Bool) { recovered.Store(true) },
		},
		{
			name: "profile with a hanging role lookup gets plain keys", addressVariable: "AWS_ENDPOINT_URL_STS",
			profile: "work", credentials: profileThatAssumesARole, wantToken: "corrected-token",
			recoverLookup: func(t *testing.T, credentialsPath string, _ *atomic.Bool) {
				writeSharedToken(t, credentialsPath, "work", "corrected-token")
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := newBedrockStub(t)
			stub.respondWith(invokeModelAnswer)
			clearAWSKeys(t)
			credentialsPath := sharedCredentialsFile(t)
			require.NoError(t, os.WriteFile(credentialsPath, []byte(tc.credentials), 0o600))
			recovered := hangCredentialLookups(t, tc.addressVariable)
			cfg := bedrockConfigWithoutKeys(newMeteringMock(t).URL())
			cfg.AWSProfile = tc.profile
			r := newBedrockAnthropic(t, cfg)

			require.ErrorIs(t, callBedrockWithin(r, 300*time.Millisecond), context.DeadlineExceeded)
			tc.recoverLookup(t, credentialsPath, recovered)

			require.NoError(t, callBedrockWithin(r, 10*time.Second))
			assert.Equal(t, tc.wantToken, stub.onlyRequest(t).securityToken)
		})
	}
}

func TestBedrockReadsTheCredentialsFileAgainWhenTheCallersLimitEndsBetweenAttempts(t *testing.T) {
	for _, tc := range []struct {
		name         string
		cutShortCall func(context.Context, *ReveniumAnthropic) error
	}{
		{"message", callBedrockUnder},
		{"stream", streamBedrockUnder},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := newBedrockStub(t)
			stub.respondWith(invokeModelAnswer)
			clearAWSKeys(t)
			credentialsPath := sharedCredentialsFile(t)
			require.NoError(t, os.WriteFile(credentialsPath, []byte(profileThatAssumesARole), 0o600))
			lookups := serveCredentialLookups(t, "AWS_ENDPOINT_URL_STS", http.StatusBadRequest, throttledRoleLookup)
			cfg := bedrockConfigWithoutKeys(newMeteringMock(t).URL())
			cfg.AWSProfile = "work"
			r := newBedrockAnthropic(t, cfg)

			require.ErrorIs(t, within(500*time.Millisecond, tc.cutShortCall, r), context.DeadlineExceeded)
			require.Equal(t, int32(1), lookups.Load())
			writeSharedToken(t, credentialsPath, "work", "corrected-token")

			require.NoError(t, callBedrock(r))
			assert.Equal(t, "corrected-token", stub.onlyRequest(t).securityToken)
		})
	}
}

func TestBedrockCallSucceedsAfterBedrockLeavesARequestUnanswered(t *testing.T) {
	for _, tc := range []struct {
		name string
		call func(context.Context, *ReveniumAnthropic) error
	}{
		{"message", callBedrockUnder},
		{"stream", streamBedrockUnder},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &bedrockStub{status: http.StatusOK, responseBody: invokeModelAnswer, streamEvents: invokeStreamChunks(turnStreamEvents("")...)}
			testEnded := make(chan struct{})
			var arrivals atomic.Int32
			serveBedrock(t, func(w http.ResponseWriter, r *http.Request) {
				if arrivals.Add(1) == 1 {
					select {
					case <-testEnded:
					case <-r.Context().Done():
					}
					return
				}
				stub.serve(w, r)
			})
			t.Cleanup(func() { close(testEnded) })
			clearAWSKeys(t)
			lookups := serveContainerCredentials(t)
			r := newBedrockAnthropic(t, bedrockConfigWithoutKeys(newMeteringMock(t).URL()))

			require.ErrorIs(t, within(300*time.Millisecond, tc.call, r), context.DeadlineExceeded)
			require.Equal(t, int32(1), arrivals.Load())
			require.NoError(t, within(10*time.Second, tc.call, r))

			assert.Equal(t, int32(2), lookups.Load())
		})
	}
}

func TestBedrockKeepsItsNewAWSSetupWhenAnOlderCallIsRefusedLate(t *testing.T) {
	answering := &bedrockStub{status: http.StatusOK, responseBody: invokeModelAnswer}
	refusing := &bedrockStub{status: http.StatusForbidden, errorType: "ExpiredTokenException"}
	slowArrived, slowReleased := make(chan struct{}), make(chan struct{})
	releaseSlow := sync.OnceFunc(func() { close(slowReleased) })
	var arrivals atomic.Int32
	serveBedrock(t, func(w http.ResponseWriter, r *http.Request) {
		switch arrivals.Add(1) {
		case 1:
			close(slowArrived)
			<-slowReleased
			refusing.serve(w, r)
		case 2:
			refusing.serve(w, r)
		default:
			answering.serve(w, r)
		}
	})
	t.Cleanup(releaseSlow)
	clearAWSKeys(t)
	lookups := serveContainerCredentials(t)
	r := newBedrockAnthropic(t, bedrockConfigWithoutKeys(newMeteringMock(t).URL()))

	slowCall := make(chan error, 1)
	go func() { slowCall <- callBedrock(r) }()
	<-slowArrived
	require.Error(t, callBedrock(r))
	require.NoError(t, callBedrock(r))
	releaseSlow()
	require.Error(t, <-slowCall)
	require.NoError(t, callBedrock(r))

	assert.Equal(t, int32(2), lookups.Load())
}

func TestBedrockReadsTheCredentialsFileAgainAfterAWSRefusesTheOldKeys(t *testing.T) {
	for _, tc := range []struct {
		name        string
		refusedCall func(*ReveniumAnthropic) error
	}{
		{"message", callBedrock},
		{"stream", streamBedrock},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := newBedrockStub(t)
			stub.respondWith(invokeModelAnswer)
			clearAWSKeys(t)
			credentialsPath := sharedCredentialsFile(t)
			writeSharedToken(t, credentialsPath, "default", "first-token")
			r := newBedrockAnthropic(t, bedrockConfigWithoutKeys(newMeteringMock(t).URL()))
			require.NoError(t, callBedrock(r))

			writeSharedToken(t, credentialsPath, "default", "second-token")
			stub.rejectWith(http.StatusForbidden, "ExpiredTokenException")
			require.Error(t, tc.refusedCall(r))
			stub.rejectWith(http.StatusOK, "")
			require.NoError(t, callBedrock(r))

			requests := stub.received()
			require.Len(t, requests, 3)
			assert.Equal(t, "second-token", requests[2].securityToken)
		})
	}
}

func TestBedrockUsesAWSKeysChangedOnTheClientsConfig(t *testing.T) {
	stub := newBedrockStub(t)
	stub.respondWith(invokeModelAnswer)
	cfg := bedrockConfig(newMeteringMock(t).URL())
	cfg.AWSSessionToken = "first-token"
	r := newBedrockAnthropic(t, cfg)
	require.NoError(t, callBedrock(r))

	r.GetConfig().AWSSessionToken = "second-token"
	require.NoError(t, callBedrock(r))

	requests := stub.received()
	require.Len(t, requests, 2)
	assert.Equal(t, "second-token", requests[1].securityToken)
}
