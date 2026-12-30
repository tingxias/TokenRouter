package exchange

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"

	gatewayexecution "github.com/TokenFlux/TokenRouter/internal/gateway/execution"
	gatewayfailover "github.com/TokenFlux/TokenRouter/internal/gateway/failover"
	gatewayhttp "github.com/TokenFlux/TokenRouter/internal/gateway/httpapi"
	gatewayprovider "github.com/TokenFlux/TokenRouter/internal/gateway/provider"
	gatewayhealth "github.com/TokenFlux/TokenRouter/internal/gateway/provider/health"
	gatewaytransport "github.com/TokenFlux/TokenRouter/internal/gateway/provider/transport"
	"github.com/TokenFlux/TokenRouter/internal/ops"
	"github.com/TokenFlux/TokenRouter/internal/pkg/logredact"
	"github.com/TokenFlux/TokenRouter/internal/protocol"
	openaiprotocol "github.com/TokenFlux/TokenRouter/internal/protocol/openai"
	providercore "github.com/TokenFlux/TokenRouter/internal/provider"
	"github.com/TokenFlux/TokenRouter/internal/upstream"
)

// seedance_execution.go forwards native Ark task operations without converting
// the content array or response envelope.
// Task creation and polling use one selected API-key provider, retaining the
// task identifier between calls. Completion evidence includes output tokens,
// generated-video dimensions, and duration for delayed settlement.

// SeedanceExecutor retains the request and response services needed by native
// Seedance forwarding. The type remains local to this package so existing
// forwarding tests and application assembly can share the same operation.
type SeedanceExecutor struct {
	Requests *OpenAIRequests
	Output   *OpenAIResponseOutput
	Enter    func() (func(), error)
}

// ForwardSeedanceTask executes one create, status, or delete operation against
// the selected Ark-compatible API-key provider. Callers must select a provider
// that explicitly enables Seedance and keep its credentials stable during
// dispatch. Creation rewrites only the model while preserving other JSON
// fields; status and delete require the original task ID and retain native
// response bodies for the client.
func (s *SeedanceExecutor) ForwardSeedanceTask(
	ctx context.Context,
	c *gin.Context,
	provider *gatewayprovider.ExecutionProvider,
	operation, taskID string,
	body []byte,
	contentType string,
) (*gatewayexecution.Observation, error) {
	started := time.Now()
	if s == nil || s.Requests == nil || s.Requests.Credentials == nil ||
		s.Requests.Transport == nil || s.Requests.Failure == nil || s.Output == nil || c == nil {
		return nil, errors.New("seedance execution is not configured")
	}
	if provider == nil || provider.Record.Platform != providercore.PlatformOpenAI || provider.Record.Type != providercore.ProviderTypeAPIKey {
		return nil, errors.New("seedance requires an OpenAI API key provider")
	}
	if operation != "create" && operation != "status" && operation != "delete" {
		return nil, fmt.Errorf("unsupported Seedance operation %q", operation)
	}
	if operation == "create" && (!gjson.ValidBytes(body) || !gjson.ParseBytes(body).IsObject()) {
		return nil, errors.New("seedance create request must be a JSON object")
	}

	method := http.MethodPost
	if operation == "status" {
		method = http.MethodGet
	}
	if operation == "delete" {
		method = http.MethodDelete
	}
	if operation != "create" && !validSeedanceTaskID(taskID) {
		return nil, errors.New("invalid Seedance task ID")
	}
	model := strings.TrimSpace(gjson.GetBytes(body, "model").String())
	billingModel := ""
	upstreamModel := ""
	if operation == "create" {
		if model == "" || !gjson.ValidBytes(body) {
			return nil, errors.New("seedance model and valid JSON request body are required")
		}
		policy := gatewayprovider.ExecutionModelPolicy(provider)
		billingModel = policy.ForwardModel(model, "")
		upstreamModel = policy.NormalizeOpenAI(billingModel)
		if upstreamModel == "" {
			return nil, errors.New("seedance upstream model is empty")
		}
		if upstreamModel != model {
			body = openaiprotocol.ReplaceModelInBody(body, upstreamModel)
		}
		gatewayhttp.SetOpsUpstreamModel(c, upstreamModel)
	}

	token, _, err := s.Requests.Credentials.Resolve(ctx, gatewayprovider.ExecutionRecord(provider))
	if err != nil {
		return nil, err
	}
	baseURL := (providercore.ProtocolTarget{Record: provider.View(), Protocol: protocol.ProtocolSeedanceTasks}).BaseURL()
	validatedBase, err := s.Requests.ValidateBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	targetURL, err := SeedanceTaskURL(validatedBase, taskID, operation)
	if err != nil {
		return nil, err
	}
	gatewayhttp.SetActualUpstreamEndpoint(c, gatewayhttp.EndpointSeedanceTasks)

	var requestBody io.Reader
	if operation == "create" {
		requestBody = bytes.NewReader(body)
	}
	upstreamCtx, releaseUpstreamContext := gatewaytransport.DetachUpstreamContext(ctx)
	defer releaseUpstreamContext()
	request, err := http.NewRequestWithContext(upstreamCtx, method, targetURL, requestBody)
	if err != nil {
		return nil, fmt.Errorf("build Seedance request: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "application/json")
	if operation == "create" {
		request.Header.Set("Content-Type", contentType)
	}
	if userAgent := strings.TrimSpace(provider.View().GetOpenAIUserAgent()); userAgent != "" {
		request.Header.Set("User-Agent", userAgent)
	}
	gatewaytransport.ApplyExecutionHeadersWithModel(ctx, provider, upstreamModel, request.Header)
	gatewaytransport.FinalizeRequestHeaders(provider, targetURL, c.GetHeader, request.Header)

	proxyURL := ""
	if provider.Record.ProxyID != nil && provider.Record.Proxy != nil {
		proxyURL = provider.Record.Proxy.URL()
	}
	if s.Enter != nil {
		release, enterErr := s.Enter()
		if enterErr != nil {
			return nil, enterErr
		}
		if release != nil {
			defer release()
		}
	}
	response, err := s.Requests.Transport.DoWithTLS(
		request,
		proxyURL,
		provider.Record.ID,
		provider.Record.Concurrency,
		s.Requests.TLSProfile(provider),
	)
	if err != nil {
		return nil, s.Requests.Failure.Handle(ctx, c, provider, err, true)
	}
	defer func() { _ = response.Body.Close() }()

	responseBody, readErr := gatewayhttp.ReadUpstreamResponseBody(response.Body, s.Output.Options.ReadLimit, c, gatewayhttp.OpenAIResponseTooLarge)
	if readErr != nil {
		return nil, readErr
	}
	duration := time.Since(started)
	gatewayhttp.SetOpsLatencyMs(c, gatewayhttp.OpsUpstreamLatencyMsKey, duration.Milliseconds())
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return s.handleSeedanceHTTPError(ctx, c, provider, response, responseBody, upstreamModel)
	}
	responseID := ""
	if operation == "create" {
		responseID = strings.TrimSpace(gjson.GetBytes(responseBody, "id").String())
		if !validSeedanceTaskID(responseID) {
			return nil, errors.New("seedance create response has an invalid task ID")
		}
	}

	WriteOpenAIPassthroughResponseHeaders(c.Writer.Header(), response.Header, s.Output.Headers)
	if response.StatusCode == http.StatusNoContent {
		c.Status(response.StatusCode)
	} else {
		contentType := response.Header.Get("Content-Type")
		if contentType == "" {
			contentType = "application/json"
		}
		c.Data(response.StatusCode, contentType, responseBody)
	}

	result := &gatewayexecution.Observation{
		RequestID:        strings.TrimSpace(response.Header.Get("x-request-id")),
		UpstreamHeaders:  response.Header.Clone(),
		ResponseHeaders:  response.Header.Clone(),
		Model:            model,
		BillingModel:     billingModel,
		UpstreamModel:    upstreamModel,
		UpstreamEndpoint: gatewayhttp.EndpointSeedanceTasks,
		Duration:         duration,
	}
	if operation == "create" {
		result.ResponseID = responseID
		result.VideoResolution = strings.TrimSpace(gjson.GetBytes(body, "resolution").String())
		result.VideoDurationSeconds = seedanceVideoDurationSeconds(body)
	}
	if operation == "status" {
		result.ResponseID = taskID
		result.VideoState = strings.ToLower(strings.TrimSpace(gjson.GetBytes(responseBody, "status").String()))
		result.UpstreamModel = strings.TrimSpace(gjson.GetBytes(responseBody, "model").String())
		result.Usage.OutputTokens = int(gjson.GetBytes(responseBody, "usage.completion_tokens").Int())
		result.VideoResolution = strings.TrimSpace(gjson.GetBytes(responseBody, "resolution").String())
		result.VideoDurationSeconds = seedanceVideoDurationSeconds(responseBody)
		if result.VideoState == "succeeded" {
			result.VideoCount = 1
		}
	}
	return result, nil
}

// seedanceVideoDurationSeconds returns the reported integer duration or derives
// whole seconds from frame metadata. The helper supports both creation requests
// and completed task responses, preserving observed completion data when present.
// Reported fields can reflect an output adjusted after its original request settings.
func seedanceVideoDurationSeconds(body []byte) int {
	duration := int(gjson.GetBytes(body, "duration").Int())
	if duration > 0 {
		return duration
	}
	frames := gjson.GetBytes(body, "frames").Int()
	framesPerSecond := gjson.GetBytes(body, "framespersecond").Int()
	if frames <= 0 || framesPerSecond <= 0 {
		return 0
	}
	return int(frames / framesPerSecond)
}

// handleSeedanceHTTPError classifies upstream failures before writing a
// passthrough response. Retryable failures return to the media attempt owner;
// a video task operation never retries because the remote operation may have
// succeeded despite an ambiguous response.
func (s *SeedanceExecutor) handleSeedanceHTTPError(
	ctx context.Context,
	c *gin.Context,
	provider *gatewayprovider.ExecutionProvider,
	response *http.Response,
	body []byte,
	model string,
) (*gatewayexecution.Observation, error) {
	message := logredact.SanitizeUpstreamQueries(strings.TrimSpace(upstream.ExtractErrorMessage(body)))
	decision := s.Output.ApplyHTTPFailure(ctx, response, provider, body, model)
	gatewayhttp.AppendOpsUpstreamError(c, ops.OpsUpstreamErrorEvent{
		Platform:           provider.Record.Platform,
		ProviderID:         provider.Record.ID,
		ProviderName:       provider.Record.Name,
		UpstreamStatusCode: response.StatusCode,
		UpstreamRequestID:  response.Header.Get("x-request-id"),
		Kind:               "upstream_error",
		Message:            message,
	})
	if decision.ShouldFailover(gatewayhealth.ExecutionErrorPolicy(provider), response.StatusCode, gatewayhealth.ShouldFailoverOpenAIResponse(response.StatusCode, message, body)) {
		return nil, &gatewayfailover.UpstreamFailoverError{
			Platform:                provider.Record.Platform,
			StatusCode:              response.StatusCode,
			ResponseBody:            body,
			ResponseHeaders:         response.Header.Clone(),
			RetryableOnSameProvider: decision.RetryableOnSameProvider(gatewayhealth.ExecutionErrorPolicy(provider), response.StatusCode),
		}
	}
	s.writePassthroughBody(c, response, response.StatusCode, body)
	return nil, nil
}

func (s *SeedanceExecutor) writePassthroughBody(c *gin.Context, response *http.Response, status int, body []byte) {
	WriteOpenAIPassthroughResponseHeaders(c.Writer.Header(), response.Header, s.Output.Headers)
	contentType := response.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/json"
	}
	c.Data(status, contentType, body)
}

// SeedanceTaskURL maps a configured Ark base to its native API-v3 task route.
// Existing /api/v3 and /v3 suffixes remain intact, while other bases receive
// the /api/v3 suffix before the task path is appended.
func SeedanceTaskURL(baseURL, taskID, operation string) (string, error) {
	if operation != "create" && operation != "status" && operation != "delete" {
		return "", errors.New("invalid Seedance task operation")
	}
	base, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || base.Scheme == "" || base.Host == "" {
		return "", errors.New("invalid Seedance base URL")
	}
	path := strings.TrimRight(base.Path, "/")
	lowerPath := strings.ToLower(path)
	if !strings.HasSuffix(lowerPath, "/api/v3") && !strings.HasSuffix(lowerPath, "/v3") {
		path += "/api/v3"
	}
	path += "/contents/generations/tasks"
	if operation != "create" {
		if !validSeedanceTaskID(taskID) {
			return "", errors.New("invalid Seedance task ID")
		}
		path += "/" + taskID
	}
	base.Path = path
	base.RawPath = ""
	return base.String(), nil
}

// validSeedanceTaskID rejects URL delimiters, path separators, and whitespace
// that could change the target task route.
func validSeedanceTaskID(taskID string) bool {
	if taskID == "" || taskID == "." || taskID == ".." || taskID != strings.TrimSpace(taskID) {
		return false
	}
	for _, r := range taskID {
		if r <= 0x20 || r == 0x7f || strings.ContainsRune("/\\?#", r) {
			return false
		}
	}
	return true
}
