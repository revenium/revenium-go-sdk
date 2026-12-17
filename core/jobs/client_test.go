package jobs

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/revenium/revenium-go-sdk/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestClient(t *testing.T, serverURL string) *JobClient {
	t.Helper()
	client, err := NewJobClient(JobClientConfig{
		APIKey:  "hak_test_key",
		BaseURL: serverURL,
		TeamID:  "team-123",
	})
	require.NoError(t, err)
	return client
}

func TestNewJobClientRequiresAPIKey(t *testing.T) {
	_, err := NewJobClient(JobClientConfig{TeamID: "team-1"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "API key")
}

func TestNewJobClientRequiresTeamID(t *testing.T) {
	_, err := NewJobClient(JobClientConfig{APIKey: "hak_test"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "team ID")
}

func TestNewJobClientSuccess(t *testing.T) {
	client, err := NewJobClient(JobClientConfig{
		APIKey: "hak_test",
		TeamID: "team-1",
	})
	require.NoError(t, err)
	assert.NotNil(t, client)
}

func TestReportJobOutcomeSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Contains(t, r.URL.Path, "/profitstream/v2/api/jobs/test-job/outcome")
		assert.Equal(t, "team-123", r.URL.Query().Get("teamId"))
		assert.Equal(t, "hak_test_key", r.Header.Get("x-api-key"))

		var body JobOutcome
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Equal(t, ExecutionStatusSuccess, body.ExecutionStatus)

		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"id": "JMwX9g4", "agenticJobId": "test-job", "hasOutcome": true,
			"agent": ` + supportTriageAgentJSON + `}`))
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	result, err := client.ReportJobOutcome("test-job", &JobOutcome{
		ExecutionStatus: ExecutionStatusSuccess,
		OutcomeType:     OutcomeConverted,
	})

	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "JMwX9g4", result.ID)
	assert.True(t, result.HasOutcome)
	assert.Equal(t, supportTriageAgent, result.Agent)
}

func TestReportJobOutcomeConflict409WithStructuredBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"error":          "Outcome already reported",
			"guidance":       "Use PATCH to amend",
			"reportedAt":     "2026-06-12T10:00:00Z",
			"amendmentCount": 2,
		})
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	result, err := client.ReportJobOutcome("test-job", &JobOutcome{
		ExecutionStatus: ExecutionStatusSuccess,
	})

	assert.Nil(t, result)
	require.Error(t, err)

	var conflictErr *OutcomeAlreadyReportedError
	require.ErrorAs(t, err, &conflictErr)
	assert.Equal(t, "test-job", conflictErr.JobID)
	assert.Equal(t, "Outcome already reported", conflictErr.Message)
	require.NotNil(t, conflictErr.ReportedAt)
	assert.Equal(t, "2026-06-12T10:00:00Z", *conflictErr.ReportedAt)
	assert.Equal(t, 2, conflictErr.AmendmentCount)
}

func TestReportJobOutcomeConflict409WithoutStructuredBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		w.Write([]byte(`plain text or empty`))
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	result, err := client.ReportJobOutcome("test-job", &JobOutcome{
		ExecutionStatus: ExecutionStatusSuccess,
	})

	assert.Nil(t, result)
	var conflictErr *OutcomeAlreadyReportedError
	require.ErrorAs(t, err, &conflictErr)
	assert.Equal(t, "outcome already reported for job test-job", conflictErr.Message)
}

func TestReportJobOutcomeNilOutcome(t *testing.T) {
	client := newTestClient(t, "http://localhost")
	_, err := client.ReportJobOutcome("job-1", nil)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "must not be nil")
}

func TestReportJobOutcomeEmptyJobID(t *testing.T) {
	client := newTestClient(t, "http://localhost")
	_, err := client.ReportJobOutcome("", &JobOutcome{ExecutionStatus: ExecutionStatusSuccess})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "must not be empty")
}

func TestListJobsSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Contains(t, r.URL.Path, "/profitstream/v2/api/jobs")
		assert.Equal(t, "team-123", r.URL.Query().Get("teamId"))
		assert.Equal(t, "loan", r.URL.Query().Get("type"))

		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(PagedResponse[JobResource]{
			Content: []JobResource{
				{ID: "1", AgenticJobID: "j1", HasOutcome: false},
				{ID: "2", AgenticJobID: "j2", HasOutcome: true},
			},
			Page: PageInfo{Size: 20, TotalElements: 2, TotalPages: 1, Number: 0},
		})
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	result, err := client.ListJobs(&ListJobsParams{Type: "loan"})

	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Len(t, result.Content, 2)
	assert.Equal(t, "j1", result.Content[0].AgenticJobID)
	assert.Equal(t, 2, result.Page.TotalElements)
}

func TestListJobsHALFormat(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{
			"_embedded": {
				"jobResourceList": [
					{"id": "1", "agenticJobId": "j1", "hasOutcome": false,
						"agent": ` + supportTriageAgentJSON + `}
				]
			},
			"page": {"size": 20, "totalElements": 1, "totalPages": 1, "number": 0}
		}`))
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	result, err := client.ListJobs(nil)

	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Len(t, result.Content, 1)
	assert.Equal(t, "j1", result.Content[0].AgenticJobID)
	assert.Equal(t, supportTriageAgent, result.Content[0].Agent)
}

func TestListJobsWithPagination(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "1", r.URL.Query().Get("page"))
		assert.Equal(t, "10", r.URL.Query().Get("size"))
		assert.Equal(t, "created,asc", r.URL.Query().Get("sort"))

		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(PagedResponse[JobResource]{
			Content: []JobResource{},
			Page:    PageInfo{Size: 10, TotalElements: 15, TotalPages: 2, Number: 1},
		})
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	page := 1
	size := 10
	result, err := client.ListJobs(&ListJobsParams{
		Page: &page,
		Size: &size,
		Sort: "created,asc",
	})

	require.NoError(t, err)
	assert.Equal(t, 2, result.Page.TotalPages)
}

func TestGetJobSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Contains(t, r.URL.Path, "/profitstream/v2/api/jobs/my-job-123")

		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"id": "abc", "agenticJobId": "my-job-123", "source": "TELEMETRY", "hasOutcome": false,
			"agent": ` + supportTriageAgentJSON + `}`))
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	result, err := client.GetJob("my-job-123")

	require.NoError(t, err)
	assert.Equal(t, "my-job-123", result.AgenticJobID)
	assert.Equal(t, "TELEMETRY", result.Source)
	assert.Equal(t, supportTriageAgent, result.Agent)
}

func TestGetJobEmptyID(t *testing.T) {
	client := newTestClient(t, "http://localhost")
	_, err := client.GetJob("")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "must not be empty")
}

func TestGetJobTypesSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Contains(t, r.URL.Path, "/profitstream/v2/api/jobs/types")

		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode([]string{"document_processing", "loan_processing", "support"})
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	result, err := client.GetJobTypes()

	require.NoError(t, err)
	assert.Len(t, result, 3)
	assert.Contains(t, result, "loan_processing")
}

func TestGetJobROISuccess(t *testing.T) {
	roi := 19900.0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Contains(t, r.URL.Path, "/profitstream/v2/api/jobs/job-1/roi")

		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(JobROIResource{
			AgenticJobID:     "job-1",
			TotalCost:        2.50,
			ROI:              &roi,
			HasOutcome:       true,
			TransactionCount: 15,
			TotalTokens:      8000,
		})
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	result, err := client.GetJobROI("job-1")

	require.NoError(t, err)
	assert.Equal(t, 2.50, result.TotalCost)
	require.NotNil(t, result.ROI)
	assert.Equal(t, 19900.0, *result.ROI)
	assert.Equal(t, int64(15), result.TransactionCount)
}

const transactionsPath = "/profitstream/v2/api/jobs/job-1/transactions"

func serveTransactionPages(t *testing.T, pages ...string) (*scriptedServer, *JobClient) {
	t.Helper()
	answers := make([]func(w http.ResponseWriter), 0, len(pages))
	for _, page := range pages {
		answers = append(answers, answer(http.StatusOK, page))
	}
	return newScriptedServer(t, answers...)
}

func sentCursors(t *testing.T, script *scriptedServer) [][]string {
	t.Helper()
	requests := script.recorded()
	cursors := make([][]string, 0, len(requests))
	for _, request := range requests {
		assert.Contains(t, request.path, transactionsPath)
		cursors = append(cursors, request.query["cursor"])
	}
	return cursors
}

func TestGetJobTransactionsReadsEveryPage(t *testing.T) {
	cases := []struct {
		name    string
		pages   []string
		ids     []string
		cursors [][]string
	}{
		{
			name: "three pages",
			pages: []string{
				`{"transactions":[{"transactionId":"txn-1"}],"hasMore":true,"cursor":"p2"}`,
				`{"transactions":[{"transactionId":"txn-2"}],"hasMore":true,"cursor":"p3"}`,
				`{"transactions":[{"transactionId":"txn-3"}],"hasMore":false,"cursor":null}`,
			},
			ids:     []string{"txn-1", "txn-2", "txn-3"},
			cursors: [][]string{nil, {"p2"}, {"p3"}},
		},
		{
			name:    "a job without transactions",
			pages:   []string{`{"transactions":[],"hasMore":false,"cursor":null}`},
			ids:     []string{},
			cursors: [][]string{nil},
		},
		{
			name: "a platform that does not paginate",
			pages: []string{`{"transactions":[{"transactionId":"txn-001","timestamp":"2026-03-05T10:00:00Z",` +
				`"agent":"DocExtractor","duration":5000}],"totalCount":1}`},
			ids:     []string{"txn-001"},
			cursors: [][]string{nil},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			script, client := serveTransactionPages(t, tc.pages...)

			result, err := client.GetJobTransactions("job-1")

			require.NoError(t, err)
			require.NotNil(t, result.Transactions)
			ids := make([]string, 0, len(result.Transactions))
			for _, txn := range result.Transactions {
				ids = append(ids, txn.TransactionID)
			}
			assert.Equal(t, tc.ids, ids)
			assert.False(t, result.HasMore)
			assert.Nil(t, result.Cursor)
			assert.Equal(t, len(tc.ids), result.TotalCount)
			assert.Equal(t, tc.cursors, sentCursors(t, script))
		})
	}
}

func TestGetJobTransactionsRefusesACursorThatDoesNotAdvance(t *testing.T) {
	cases := []struct {
		name     string
		pages    []string
		requests int
	}{
		{
			name:     "more pages announced without a cursor",
			pages:    []string{`{"transactions":[{"transactionId":"txn-1"}],"hasMore":true,"cursor":null}`},
			requests: 1,
		},
		{
			name: "more pages announced with an empty cursor",
			pages: []string{
				`{"transactions":[{"transactionId":"txn-1"}],"hasMore":true,"cursor":"p2"}`,
				`{"transactions":[{"transactionId":"txn-2"}],"hasMore":true,"cursor":""}`,
			},
			requests: 2,
		},
		{
			name: "the same cursor returned twice",
			pages: []string{
				`{"transactions":[{"transactionId":"txn-1"}],"hasMore":true,"cursor":"p2"}`,
				`{"transactions":[{"transactionId":"txn-2"}],"hasMore":true,"cursor":"p2"}`,
			},
			requests: 2,
		},
		{
			name: "cursors that cycle back to an earlier page",
			pages: []string{
				`{"transactions":[{"transactionId":"txn-1"}],"hasMore":true,"cursor":"p2"}`,
				`{"transactions":[{"transactionId":"txn-2"}],"hasMore":true,"cursor":"p3"}`,
				`{"transactions":[{"transactionId":"txn-3"}],"hasMore":true,"cursor":"p2"}`,
			},
			requests: 3,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			script, client := serveTransactionPages(t, tc.pages...)

			result, err := client.GetJobTransactions("job-1")

			require.Error(t, err)
			assert.Contains(t, err.Error(), "job-1")
			assert.Nil(t, result)
			assert.Len(t, script.recorded(), tc.requests)
		})
	}
}

func TestGetJobTransactionsReturnsNothingWhenALaterPageFails(t *testing.T) {
	cutOffBody := func(w http.ResponseWriter) {
		w.Header().Set("Content-Length", "64")
		w.WriteHeader(http.StatusOK)
	}
	cases := []struct {
		name     string
		failure  func(w http.ResponseWriter)
		requests int
	}{
		{name: "the platform refuses the cursor", failure: answer(http.StatusBadRequest, `{"error":"invalid cursor"}`), requests: 2},
		{name: "the page body is cut off", failure: cutOffBody, requests: 4},
		{name: "the page body is empty", failure: answer(http.StatusOK, ""), requests: 4},
		{name: "the page body is null", failure: answer(http.StatusOK, "null"), requests: 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			script, client := newScriptedServer(t,
				answer(http.StatusOK, `{"transactions":[{"transactionId":"txn-1"}],"hasMore":true,"cursor":"p2"}`),
				tc.failure)

			result, err := client.GetJobTransactions("job-1")

			require.Error(t, err)
			assert.Nil(t, result)
			assert.Len(t, script.recorded(), tc.requests)
		})
	}
}

func TestGetJobTransactionsResumesAtTheSameCursorAfterARecoverableFailure(t *testing.T) {
	cases := []struct {
		name    string
		failure func(w http.ResponseWriter)
	}{
		{name: "a transient 503", failure: answer(http.StatusServiceUnavailable, `{"error":"unavailable"}`)},
		{name: "a malformed page", failure: answer(http.StatusOK, `{"transactions":"bad"}`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			script, client := newScriptedServer(t,
				answer(http.StatusOK, `{"transactions":[{"transactionId":"txn-1"}],"hasMore":true,"cursor":"p2"}`),
				tc.failure,
				answer(http.StatusOK, `{"transactions":[{"transactionId":"txn-2"}],"hasMore":false,"cursor":null}`))

			result, err := client.GetJobTransactions("job-1")

			require.NoError(t, err)
			require.Len(t, result.Transactions, 2)
			assert.Equal(t, "txn-1", result.Transactions[0].TransactionID)
			assert.Equal(t, "txn-2", result.Transactions[1].TransactionID)
			assert.Equal(t, [][]string{nil, {"p2"}, {"p2"}}, sentCursors(t, script))
		})
	}
}

func TestGetJobTransactionsPageSendsCursorAndSize(t *testing.T) {
	size := 250
	cases := []struct {
		name   string
		params *JobTransactionsParams
		cursor []string
		size   []string
	}{
		{name: "no params", params: nil},
		{name: "size only", params: &JobTransactionsParams{Size: &size}, size: []string{"250"}},
		{name: "cursor and size", params: &JobTransactionsParams{Cursor: "c1", Size: &size}, cursor: []string{"c1"}, size: []string{"250"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			script, client := serveTransactionPages(t,
				`{"transactions":[{"transactionId":"txn-1"}],"hasMore":true,"cursor":"c2"}`)

			page, err := client.GetJobTransactionsPage("job-1", tc.params)

			require.NoError(t, err)
			requests := script.recorded()
			require.Len(t, requests, 1)
			assert.Contains(t, requests[0].path, transactionsPath)
			assert.Equal(t, "team-123", requests[0].query.Get("teamId"))
			assert.Equal(t, tc.cursor, requests[0].query["cursor"])
			assert.Equal(t, tc.size, requests[0].query["size"])
			assert.True(t, page.HasMore)
			require.NotNil(t, page.Cursor)
			assert.Equal(t, "c2", *page.Cursor)
			require.Len(t, page.Transactions, 1)
		})
	}
}

func TestGetJobTransactionsPageDiscardsAFailedAttemptsFields(t *testing.T) {
	_, client := newScriptedServer(t,
		answer(http.StatusOK, `{"transactions":[],"totalCount":99,"hasMore":"bad"}`),
		answer(http.StatusOK, `{"transactions":[{"transactionId":"txn-1"}],"hasMore":false,"cursor":null}`))

	page, err := client.GetJobTransactionsPage("job-1", nil)

	require.NoError(t, err)
	require.Len(t, page.Transactions, 1)
	assert.Equal(t, "txn-1", page.Transactions[0].TransactionID)
	assert.Equal(t, 0, page.TotalCount, "a field the failed attempt set must not survive into the retry's result")
}

func TestGetJobTransactionsPageRejectsAnEmptyOrNullBody(t *testing.T) {
	cases := []struct {
		name string
		page string
	}{
		{name: "empty body", page: ""},
		{name: "null body", page: "null"},
		{name: "empty object, no transactions field", page: "{}"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, client := serveTransactionPages(t, tc.page)

			page, err := client.GetJobTransactionsPage("job-1", nil)

			require.Error(t, err)
			assert.True(t, core.IsMeteringError(err))
			assert.Contains(t, err.Error(), "job-1")
			assert.Nil(t, page)
		})
	}
}

func TestGetJobTransactionsPageRequiresJobID(t *testing.T) {
	client := newTestClient(t, "http://unused")

	_, err := client.GetJobTransactionsPage("", nil)

	require.Error(t, err)
	assert.True(t, core.IsValidationError(err))
}

func TestGetConversionFunnelSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Contains(t, r.URL.Path, "/profitstream/v2/api/jobs/conversion-funnel")
		assert.Equal(t, "loan", r.URL.Query().Get("jobType"))
		assert.Equal(t, "2026-01-01T00:00:00Z", r.URL.Query().Get("startDate"))

		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(ConversionFunnelResource{
			TotalJobs:      100,
			SuccessfulJobs: 85,
			ConvertedJobs:  60,
			SuccessRate:    0.85,
			ConversionRate: 0.71,
		})
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	result, err := client.GetConversionFunnel(&ConversionFunnelParams{
		StartDate: "2026-01-01T00:00:00Z",
		JobType:   "loan",
	})

	require.NoError(t, err)
	assert.Equal(t, 100, result.TotalJobs)
	assert.Equal(t, 0.85, result.SuccessRate)
	assert.Equal(t, 0.71, result.ConversionRate)
}

func TestClientSendsCorrectHeaders(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "hak_test_key", r.Header.Get("x-api-key"))
		assert.Equal(t, "application/json; charset=utf-8", r.Header.Get("Content-Type"))
		assert.Equal(t, "revenium-go-sdk/1.0", r.Header.Get("User-Agent"))

		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode([]string{})
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	_, _ = client.GetJobTypes()
}

func TestClientHandles404(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"message": "Job not found"}`))
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	_, err := client.GetJob("nonexistent")

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "404")
}

func TestClientHandles500(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`Internal Server Error`))
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	_, err := client.GetJob("some-job")
	assert.Error(t, err)
}

func TestNormalizePagedResponseStandardFormat(t *testing.T) {
	raw := json.RawMessage(`{
		"content": [{"id": "1", "agenticJobId": "j1", "hasOutcome": false}],
		"page": {"size": 20, "totalElements": 1, "totalPages": 1, "number": 0}
	}`)

	result, err := normalizePagedResponse[JobResource](raw, jobResourceListRel)
	require.NoError(t, err)
	assert.Len(t, result.Content, 1)
	assert.Equal(t, "j1", result.Content[0].AgenticJobID)
}

func TestNormalizePagedResponseHALFormat(t *testing.T) {
	raw := json.RawMessage(`{
		"_embedded": {"jobResourceList": [{"id": "1", "agenticJobId": "j1", "hasOutcome": true}]},
		"page": {"size": 10, "totalElements": 1, "totalPages": 1, "number": 0}
	}`)

	result, err := normalizePagedResponse[JobResource](raw, jobResourceListRel)
	require.NoError(t, err)
	assert.Len(t, result.Content, 1)
	assert.True(t, result.Content[0].HasOutcome)
}

func TestNormalizePagedResponseEmptyResponse(t *testing.T) {
	raw := json.RawMessage(`{}`)

	result, err := normalizePagedResponse[JobResource](raw, jobResourceListRel)
	require.NoError(t, err)
	assert.Empty(t, result.Content)
}

func TestNormalizePagedResponseFailsOnABodyThatIsNotAPage(t *testing.T) {
	cases := map[string]json.RawMessage{
		"empty body":       nil,
		"null":             json.RawMessage(`null`),
		"array":            json.RawMessage(`[]`),
		"undecodable item": json.RawMessage(`{"_embedded":{"jobResourceList":[{"hasOutcome":"yes"}]}}`),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			result, err := normalizePagedResponse[JobResource](raw, jobResourceListRel)

			require.Error(t, err)
			assert.True(t, core.IsMeteringError(err), "got %v", err)
			assert.Nil(t, result)
		})
	}
}

func TestNormalizePagedResponseTreatsANullCollectionAsAbsent(t *testing.T) {
	cases := map[string]struct {
		raw  json.RawMessage
		jobs []string
	}{
		"null content falls back to the HAL rel": {json.RawMessage(`{"content":null,"_embedded":{"jobResourceList":[{"agenticJobId":"j1"}]}}`), []string{"j1"}},
		"null content without a HAL rel":         {json.RawMessage(`{"content":null}`), []string{}},
		"null HAL rel":                           {json.RawMessage(`{"_embedded":{"jobResourceList":null}}`), []string{}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			result, err := normalizePagedResponse[JobResource](tc.raw, jobResourceListRel)

			require.NoError(t, err)
			require.NotNil(t, result.Content)
			jobIDs := []string{}
			for _, job := range result.Content {
				jobIDs = append(jobIDs, job.AgenticJobID)
			}
			assert.Equal(t, tc.jobs, jobIDs)
		})
	}
}

func TestNormalizePagedResponseIgnoresOtherEmbeddedRels(t *testing.T) {
	raw := json.RawMessage(`{
		"_embedded": {"jobResourceList": [{"agenticJobId": "j1"}], "summary": {"count": 1}},
		"page": {"size": 10, "totalElements": 1, "totalPages": 1, "number": 0}
	}`)

	result, err := normalizePagedResponse[JobResource](raw, jobResourceListRel)

	require.NoError(t, err)
	require.Len(t, result.Content, 1)
	assert.Equal(t, "j1", result.Content[0].AgenticJobID)
}

func TestJobIDURLEncoding(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Contains(t, r.RequestURI, "job%20with%20spaces")

		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(JobResource{
			ID:           "enc",
			AgenticJobID: "job with spaces",
		})
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	result, err := client.GetJob("job with spaces")

	require.NoError(t, err)
	assert.Equal(t, "job with spaces", result.AgenticJobID)
}

func TestAmendJobOutcomeSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPatch, r.Method)
		assert.Contains(t, r.URL.Path, "/profitstream/v2/api/jobs/job-1/outcome")

		var body JobOutcomeAmendment
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Equal(t, "correcting status", body.Reason)
		assert.Equal(t, ExecutionStatusFailed, body.ExecutionStatus)

		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"id": "abc", "agenticJobId": "job-1", "hasOutcome": true, "outcomeUpdateCount": 1,
			"agent": ` + supportTriageAgentJSON + `}`))
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	result, err := client.AmendJobOutcome("job-1", &JobOutcomeAmendment{
		Reason:          "correcting status",
		ExecutionStatus: ExecutionStatusFailed,
	})

	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "abc", result.ID)
	require.NotNil(t, result.OutcomeAmendmentCount)
	assert.Equal(t, 1, *result.OutcomeAmendmentCount)
	assert.Equal(t, supportTriageAgent, result.Agent)
}

func TestAmendJobOutcomeBlankReason(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)

	_, err := client.AmendJobOutcome("job-1", &JobOutcomeAmendment{Reason: ""})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "Reason")

	_, err = client.AmendJobOutcome("job-1", &JobOutcomeAmendment{Reason: "   "})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "Reason")

	assert.Equal(t, 0, callCount)
}

func TestAmendJobOutcomeNilAmendment(t *testing.T) {
	client := newTestClient(t, "http://localhost")
	_, err := client.AmendJobOutcome("job-1", nil)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "must not be nil")
}

func TestAmendJobOutcomeEmptyJobID(t *testing.T) {
	client := newTestClient(t, "http://localhost")
	_, err := client.AmendJobOutcome("", &JobOutcomeAmendment{Reason: "fix"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "must not be empty")
}

func TestAmendJobOutcome422(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		w.Write([]byte(`{"error": "no outcome to amend"}`))
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	result, err := client.AmendJobOutcome("job-1", &JobOutcomeAmendment{Reason: "fix"})

	assert.Nil(t, result)
	require.Error(t, err)

	var notReported *OutcomeNotReportedError
	require.ErrorAs(t, err, &notReported)
	assert.Equal(t, "job-1", notReported.JobID)
}

func TestAmendJobOutcome409(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		w.Write([]byte(`{"error": "conflict"}`))
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	result, err := client.AmendJobOutcome("job-1", &JobOutcomeAmendment{Reason: "fix"})

	assert.Nil(t, result)
	require.Error(t, err)

	var conflictErr *OutcomeAmendConflictError
	require.ErrorAs(t, err, &conflictErr)
	assert.Equal(t, "job-1", conflictErr.JobID)
}

func TestGetJobOutcomeHistorySuccess(t *testing.T) {
	reason := "corrected value"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Contains(t, r.URL.Path, "/profitstream/v2/api/jobs/job-1/outcome/history")

		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode([]JobOutcomeAmendmentEntry{
			{
				AmendmentSequence: 1,
				ExecutionStatus:   ExecutionStatusSuccess,
				ReportedAt:        "2026-06-10T10:00:00Z",
			},
			{
				AmendmentSequence: 2,
				ExecutionStatus:   ExecutionStatusFailed,
				ReportedAt:        "2026-06-11T12:00:00Z",
				Reason:            &reason,
			},
		})
	}))
	defer server.Close()

	client := newTestClient(t, server.URL)
	entries, err := client.GetJobOutcomeHistory("job-1")

	require.NoError(t, err)
	require.Len(t, entries, 2)
	assert.Equal(t, 1, entries[0].AmendmentSequence)
	assert.Nil(t, entries[0].Reason)
	assert.Equal(t, 2, entries[1].AmendmentSequence)
	require.NotNil(t, entries[1].Reason)
	assert.Equal(t, "corrected value", *entries[1].Reason)
}

func TestGetJobOutcomeHistoryEmptyJobID(t *testing.T) {
	client := newTestClient(t, "http://localhost")
	_, err := client.GetJobOutcomeHistory("")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "must not be empty")
}
