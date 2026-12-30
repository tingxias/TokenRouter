package exchange

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	gatewayprovider "github.com/TokenFlux/TokenRouter/internal/gateway/provider"
	providercore "github.com/TokenFlux/TokenRouter/internal/provider"
	"github.com/TokenFlux/TokenRouter/internal/routing/capability"
)

// seedance_execution_test.go verifies Ark URL construction, native request
// forwarding, and successful task usage and dimension extraction. The fixtures
// use API-key providers and an in-memory transport to inspect wire behavior
// without contacting Ark or generating a billable video.

// TestSeedanceTaskURL preserves configured Ark API versions and appends task
// IDs only to resource operations. It covers bare and versioned bases, plus
// both status and deletion paths.
func TestSeedanceTaskURL(t *testing.T) {
	tests := []struct {
		name      string
		baseURL   string
		taskID    string
		operation string
		want      string
	}{
		{"base without version", "https://ark.example.test", "", "create", "https://ark.example.test/api/v3/contents/generations/tasks"},
		{"base with api version", "https://ark.example.test/api/v3", "task-1", "status", "https://ark.example.test/api/v3/contents/generations/tasks/task-1"},
		{"base with v3 alias", "https://ark.example.test/prefix/v3/", "task-1", "delete", "https://ark.example.test/prefix/v3/contents/generations/tasks/task-1"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := SeedanceTaskURL(test.baseURL, test.taskID, test.operation)
			require.NoError(t, err)
			require.Equal(t, test.want, got)
		})
	}
	_, err := SeedanceTaskURL("https://ark.example.test/api/v3", "", "unknown")
	require.Error(t, err)
}

// TestSeedanceTaskURLRejectsInvalidTaskIDs prevents caller-controlled path
// separators and URL delimiters from changing the target resource. It checks
// empty, whitespace, query, fragment, and traversal-like values.
func TestSeedanceTaskURLRejectsInvalidTaskIDs(t *testing.T) {
	for _, taskID := range []string{"", ".", "..", "../task", "task/other", "task?mode=delete", "task#fragment", " task"} {
		_, err := SeedanceTaskURL("https://ark.example.test/api/v3", taskID, "status")
		require.Error(t, err, taskID)
	}
}

// TestForwardSeedanceTaskCreatesNativeArkRequests sends an aliased task with
// multimodal content and extra fields. It checks model-only rewriting, URL,
// authentication, response passthrough, and the returned task identity.
func TestForwardSeedanceTaskCreatesNativeArkRequests(t *testing.T) {
	t.Parallel()

	requestBody := []byte(`{
		"model":"seedance-client",
		"content":[
			{"type":"text","text":"A lighthouse above the sea"},
			{"type":"image_url","image_url":{"url":"https://example.test/reference.png"}}
		],
		"ratio":"16:9",
		"resolution":"720p",
		"duration":5,
		"generate_audio":true,
		"future_field":{"keep":true}
	}`)
	upstreamBody := `{"id":"task-42","status":"queued","model":"doubao-seedance-2-5"}`
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", bytes.NewReader(requestBody))
	c.Request.Header.Set("Content-Type", "application/json; charset=utf-8")

	upstream := &auxiliaryHTTPRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type":  []string{"application/json"},
			"X-Request-Id":  []string{"seedance-create-1"},
			"Cache-Control": []string{"no-store"},
		},
		Body: io.NopCloser(strings.NewReader(upstreamBody)),
	}}
	fixture := newAuxiliaryFixture(auxiliaryFixtureInputs{transport: upstream})
	service := &SeedanceExecutor{Requests: fixture.Requests, Output: fixture.Output}
	provider := &gatewayprovider.ExecutionProvider{
		Record: providercore.Record{
			LoadLocation: time.LoadLocation,
			ID:           42,
			Platform:     capability.PlatformOpenAI,
			Type:         capability.ProviderTypeAPIKey,
			Concurrency:  1,
			Credentials: map[string]any{
				"api_key":  "test-ark-key",
				"base_url": "https://ark.example.test/api/v3",
				"model_mapping": map[string]any{
					"seedance-client": "doubao-seedance-2-5",
				},
			},
		},
	}

	result, err := service.ForwardSeedanceTask(
		context.Background(),
		c,
		provider,
		"create",
		"",
		requestBody,
		"application/json; charset=utf-8",
	)

	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, upstreamBody, recorder.Body.String())
	require.Equal(t, "task-42", result.ResponseID)
	require.Equal(t, "seedance-client", result.Model)
	require.Equal(t, "doubao-seedance-2-5", result.BillingModel)
	require.Equal(t, "doubao-seedance-2-5", result.UpstreamModel)
	require.Equal(t, "seedance-create-1", result.RequestID)
	require.Equal(t, "720p", result.VideoResolution)
	require.Equal(t, 5, result.VideoDurationSeconds)
	require.Equal(t, http.MethodPost, upstream.lastReq.Method)
	require.Equal(t, "https://ark.example.test/api/v3/contents/generations/tasks", upstream.lastReq.URL.String())
	require.Equal(t, "Bearer test-ark-key", upstream.lastReq.Header.Get("Authorization"))
	require.Equal(t, "application/json; charset=utf-8", upstream.lastReq.Header.Get("Content-Type"))
	require.Equal(t, "doubao-seedance-2-5", gjson.GetBytes(upstream.lastBody, "model").String())
	require.Equal(t, "A lighthouse above the sea", gjson.GetBytes(upstream.lastBody, "content.0.text").String())
	require.Equal(t, "https://example.test/reference.png", gjson.GetBytes(upstream.lastBody, "content.1.image_url.url").String())
	require.Equal(t, "16:9", gjson.GetBytes(upstream.lastBody, "ratio").String())
	require.True(t, gjson.GetBytes(upstream.lastBody, "generate_audio").Bool())
	require.True(t, gjson.GetBytes(upstream.lastBody, "future_field.keep").Bool())
}

// TestForwardSeedanceTaskPollsAndDeletesNativeTasks uses queued responses for
// both task operations. It checks resource methods, unchanged task IDs, completed
// video dimensions and duration, and the delete's no-content response.
func TestForwardSeedanceTaskPollsAndDeletesNativeTasks(t *testing.T) {
	t.Parallel()

	upstream := &auxiliaryHTTPRecorder{responses: []*http.Response{
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"task-42","status":"succeeded","model":"doubao-seedance-2-5","resolution":"1080p","duration":6,"usage":{"completion_tokens":37}}`)),
		},
		{
			StatusCode: http.StatusNoContent,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("")),
		},
	}}
	fixture := newAuxiliaryFixture(auxiliaryFixtureInputs{transport: upstream})
	service := &SeedanceExecutor{Requests: fixture.Requests, Output: fixture.Output}
	provider := &gatewayprovider.ExecutionProvider{
		Record: providercore.Record{
			LoadLocation: time.LoadLocation,
			ID:           42,
			Platform:     capability.PlatformOpenAI,
			Type:         capability.ProviderTypeAPIKey,
			Credentials:  map[string]any{"api_key": "test-ark-key", "base_url": "https://ark.example.test/api/v3"},
		},
	}

	statusRecorder := httptest.NewRecorder()
	statusContext, _ := gin.CreateTestContext(statusRecorder)
	statusContext.Request = httptest.NewRequest(http.MethodGet, "/api/v3/contents/generations/tasks/task-42", nil)
	status, err := service.ForwardSeedanceTask(context.Background(), statusContext, provider, "status", "task-42", nil, "")
	require.NoError(t, err)
	require.NotNil(t, status)
	require.Equal(t, "succeeded", status.VideoState)
	require.Equal(t, 37, status.Usage.OutputTokens)
	require.Equal(t, 1, status.VideoCount)
	require.Equal(t, "1080p", status.VideoResolution)
	require.Equal(t, 6, status.VideoDurationSeconds)
	require.Equal(t, "doubao-seedance-2-5", status.UpstreamModel)
	require.Equal(t, http.MethodGet, upstream.requests[0].Method)
	require.Equal(t, "https://ark.example.test/api/v3/contents/generations/tasks/task-42", upstream.requests[0].URL.String())
	require.Nil(t, upstream.requests[0].Body)

	deleteRecorder := httptest.NewRecorder()
	deleteContext, _ := gin.CreateTestContext(deleteRecorder)
	deleteContext.Request = httptest.NewRequest(http.MethodDelete, "/api/v3/contents/generations/tasks/task-42", nil)
	deleted, err := service.ForwardSeedanceTask(context.Background(), deleteContext, provider, "delete", "task-42", nil, "")
	require.NoError(t, err)
	require.NotNil(t, deleted)
	// The Gin engine normally flushes status after route handlers return, so this direct invocation performs that final response step.
	deleteContext.Writer.WriteHeaderNow()
	require.Equal(t, http.StatusNoContent, deleteRecorder.Code)
	require.Equal(t, http.MethodDelete, upstream.requests[1].Method)
	require.Equal(t, "https://ark.example.test/api/v3/contents/generations/tasks/task-42", upstream.requests[1].URL.String())
}

// TestSeedanceVideoDurationUsesFrameMetadata covers status payloads without an
// integer duration. Frame count and frame rate must yield whole billable seconds for video output.
func TestSeedanceVideoDurationUsesFrameMetadata(t *testing.T) {
	require.Equal(t, 6, seedanceVideoDurationSeconds([]byte(`{"frames":144,"framespersecond":24}`)))
	require.Equal(t, 6, seedanceVideoDurationSeconds([]byte(`{"duration":6,"frames":144,"framespersecond":24}`)))
	require.Zero(t, seedanceVideoDurationSeconds([]byte(`{"frames":144}`)))
}

// TestForwardSeedanceTaskRejectsCreationWithoutTaskID checks a successful
// upstream envelope without an ID. It ensures the client cannot receive an
// untrackable task as a successful gateway response.
func TestForwardSeedanceTaskRejectsCreationWithoutTaskID(t *testing.T) {
	t.Parallel()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(`{"model":"seedance-video","content":[{"type":"text","text":"test"}]}`))
	upstream := &auxiliaryHTTPRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"status":"queued"}`)),
	}}
	fixture := newAuxiliaryFixture(auxiliaryFixtureInputs{transport: upstream})
	service := &SeedanceExecutor{Requests: fixture.Requests, Output: fixture.Output}
	provider := &gatewayprovider.ExecutionProvider{
		Record: providercore.Record{
			LoadLocation: time.LoadLocation,
			ID:           42,
			Platform:     capability.PlatformOpenAI,
			Type:         capability.ProviderTypeAPIKey,
			Credentials:  map[string]any{"api_key": "test-ark-key", "base_url": "https://ark.example.test/api/v3"},
		},
	}

	result, err := service.ForwardSeedanceTask(
		context.Background(),
		c,
		provider,
		"create",
		"",
		[]byte(`{"model":"seedance-video","content":[{"type":"text","text":"test"}]}`),
		"application/json",
	)

	require.Nil(t, result)
	require.ErrorContains(t, err, "invalid task ID")
	require.False(t, c.Writer.Written())
	require.Empty(t, recorder.Body.String())
}
