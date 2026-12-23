package mediaentry

import (
	"context"
	"fmt"
	"strings"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/TokenFlux/TokenRouter/internal/apikey"
	"github.com/TokenFlux/TokenRouter/internal/billing"
	gatewayexecution "github.com/TokenFlux/TokenRouter/internal/gateway/execution"
	gatewayhttp "github.com/TokenFlux/TokenRouter/internal/gateway/httpapi"
	gatewaycapture "github.com/TokenFlux/TokenRouter/internal/gateway/provider"
	"github.com/TokenFlux/TokenRouter/internal/gateway/video"
	"github.com/TokenFlux/TokenRouter/internal/identity/httpapi/authctx"
	"github.com/TokenFlux/TokenRouter/internal/infra/telemetry"
	"github.com/TokenFlux/TokenRouter/internal/infra/telemetry/logging"
	"github.com/TokenFlux/TokenRouter/internal/routing"
	"github.com/TokenFlux/TokenRouter/internal/server/clientip"
)

// seedance_media.go records creation ownership and settles completed Ark
// tasks from output-token or per-second video usage.
// Ark returns task creation before generation is complete. The gateway stores
// model and requested dimensions with the task, then settles a successful
// status observation once through the shared video billing claim cache.

// seedanceVideoObserver writes task cache events with Seedance-specific
// request log names.
type seedanceVideoObserver struct {
	log *zap.Logger
}

// firstNonEmptyString returns the first trimmed nonblank value so retained
// billing identities keep a stable precedence across task lifecycle stages.
func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// ObserveVideo records task binding and pending-model cache failures.
func (o seedanceVideoObserver) ObserveVideo(n video.VideoNotice) {
	switch n.Kind {
	case "bind_failed":
		o.log.Warn("seedance.bind_task_owner_failed", zap.Int64("provider_id", n.ProviderID), zap.String("task_id", n.TaskID), zap.Error(n.Err))
	case "store_retry":
		o.log.Warn("seedance.store_task_model_failed_retrying", zap.Int64("provider_id", n.ProviderID), zap.String("task_id", n.TaskID), zap.Error(n.Err))
	case "store_failed":
		o.log.Error("seedance.store_task_model_failed", zap.Int64("provider_id", n.ProviderID), zap.String("task_id", n.TaskID), zap.Error(n.Err))
	}
}

// completeSeedance retains the creating provider and model identity or bills
// a successful status response after claiming the task once. Completed video
// units can settle from duration and resolution when token usage is absent.
func (p *generationRequestAdapter) completeSeedance(requestCtx context.Context, result *gatewayexecution.Observation) {
	if result == nil {
		return
	}
	h, c, apiKey, provider, subject := p.h, p.c, p.apiKey, p.selection.Provider, p.subject
	tasks := h.bindings.VideoTasks()
	if p.seedanceOperation == "create" {
		taskID := strings.TrimSpace(result.ResponseID)
		if taskID == "" {
			p.reqLog.Warn("seedance.task_creation_response_missing_id")
			return
		}
		pending := video.GrokVideoPendingBilling{
			Model:                p.requestModel,
			BillingModel:         firstNonEmptyString(result.BillingModel, p.groupMapping.MappedModel, p.requestModel),
			UpstreamModel:        result.UpstreamModel,
			VideoResolution:      result.VideoResolution,
			VideoDurationSeconds: result.VideoDurationSeconds,
			OriginalModel:        gatewayhttp.ClientRequestedModel(c, p.requestModel),
			CreatedAt:            video.GrokVideoPendingCreatedAtNow(),
		}
		tasks.TrackSeedanceCreated(requestCtx, apiKey.GroupID, taskID, subject.UserID, apiKey.ID, provider.Record.ID, pending, seedanceVideoObserver{log: p.reqLog})
		return
	}
	if p.seedanceOperation != "status" {
		return
	}

	taskID := strings.TrimSpace(p.requestID)
	billingKey := video.StableSeedanceVideoBillingRequestID(taskID)
	telemetry.RecordRelatedRequest(requestCtx, telemetry.RequestRecord{
		RequestID: telemetry.StableRequestID(fmt.Sprintf("%d/%s", apiKey.ID, billingKey)),
		State:     firstNonEmptyString(result.VideoState, "running"),
		Aliases:   []telemetry.RequestAlias{{Kind: "task", Value: taskID}, {Kind: "billing", Value: billingKey}},
	})
	pending, loadErr := tasks.LoadSeedanceVideoPendingBilling(requestCtx, taskID, subject.UserID, apiKey.ID)
	if loadErr != nil {
		p.reqLog.Warn("seedance.load_task_model_failed", zap.String("task_id", taskID), zap.Error(loadErr))
	}
	if pending != nil {
		result.Model = firstNonEmptyString(result.Model, pending.Model, pending.OriginalModel)
		result.BillingModel = firstNonEmptyString(result.BillingModel, pending.BillingModel, result.Model)
		result.UpstreamModel = firstNonEmptyString(result.UpstreamModel, pending.UpstreamModel, result.BillingModel)
		if result.VideoResolution == "" {
			result.VideoResolution = pending.VideoResolution
		}
		if result.VideoDurationSeconds <= 0 {
			result.VideoDurationSeconds = pending.VideoDurationSeconds
		}
	}
	if result.VideoState != "succeeded" {
		return
	}
	if result.VideoCount <= 0 {
		result.VideoCount = 1
	}
	if result.Model == "" {
		result.Model = firstNonEmptyString(result.BillingModel, result.UpstreamModel)
	}
	if result.BillingModel == "" {
		result.BillingModel = firstNonEmptyString(result.Model, result.UpstreamModel)
	}
	if result.UpstreamModel == "" {
		result.UpstreamModel = firstNonEmptyString(result.BillingModel, result.Model)
	}
	if result.BillingModel == "" {
		p.reqLog.Warn("seedance.billing_skipped_missing_model", zap.String("task_id", taskID))
		return
	}
	claimed, err := tasks.ClaimSeedanceVideoBilling(requestCtx, taskID, subject.UserID, apiKey.ID)
	if err != nil {
		p.reqLog.Warn("seedance.task_billing_claim_failed", zap.String("task_id", taskID), zap.Error(err))
		return
	}
	if !claimed {
		p.reqLog.Debug("seedance.task_billing_already_claimed", zap.String("task_id", taskID))
		return
	}
	result.RequestID = billingKey
	result.ResponseID = taskID
	recordSeedanceUsage(c, h, p.reqLog, apiKey, subject, p.subscription, provider, result, result.Model, p.groupMapping, p.body, taskID)
}

// recordSeedanceUsage snapshots task completion evidence before submission.
// A failed durable write releases the task claim so a later successful poll
// can retry without changing the response already returned to the client.
func recordSeedanceUsage(
	c *gin.Context,
	h *Runtime,
	reqLog *zap.Logger,
	apiKey *apikey.APIKey,
	subject authctx.AuthSubject,
	subscription *billing.UserSubscription,
	provider *gatewaycapture.ExecutionProvider,
	result *gatewayexecution.Observation,
	requestModel string,
	groupMapping routing.GroupMappingResult,
	body []byte,
	taskID string,
) {
	if result == nil || (result.Usage.OutputTokens <= 0 && result.VideoCount <= 0) {
		return
	}
	userAgent := c.GetHeader("User-Agent")
	clientIP := clientip.GetClientIP(c)
	sessionID := gatewayhttp.ExtractClientSessionID(c)
	payload := body
	if len(payload) == 0 {
		payload = []byte(taskID)
	}
	inboundEndpoint := gatewayhttp.GetInboundEndpoint(c)
	upstreamEndpoint := gatewayhttp.GetUpstreamEndpoint(c, provider.Record.Platform)
	pricingUsageFields := gatewayhttp.ClientRequestedUsageFields(c, groupMapping, requestModel, result.UpstreamModel)
	result.RequestID = video.StableSeedanceVideoBillingRequestID(taskID)
	completionInput := gatewaycapture.CaptureOpenAI(c.Request.Context(), &gatewaycapture.OpenAICapture{
		Result:             result,
		APIKey:             apiKey,
		User:               apiKey.User,
		Provider:           gatewaycapture.ExecutionCompletionRecord(provider),
		Subscription:       subscription,
		InboundEndpoint:    inboundEndpoint,
		UpstreamEndpoint:   upstreamEndpoint,
		UserAgent:          userAgent,
		IPAddress:          clientIP,
		RequestPayloadHash: billing.HashUsageRequestPayload(payload),
		APIKeyService:      h.bindings.Quota,
		ClientSessionID:    sessionID,
		PricingUsageFields: pricingUsageFields,
	})
	recorder := h.bindings.Common.Recorder
	completionLog := logging.L().With(
		zap.String("component", "handler.openai_gateway.seedance"),
		zap.Int64("user_id", subject.UserID),
		zap.Int64("api_key_id", apiKey.ID),
		zap.Any("group_id", apiKey.GroupID),
		zap.String("model", requestModel),
		zap.Int64("provider_id", provider.Record.ID),
	)
	tasks := h.bindings.VideoTasks()
	userID, keyID := subject.UserID, apiKey.ID
	h.submitOpenAIUsageRecordTask(c, result, func(ctx context.Context) {
		if err := recorder.Record(ctx, completionInput); err != nil {
			if releaseErr := tasks.ReleaseSeedanceVideoBilling(ctx, taskID, userID, keyID); releaseErr != nil {
				reqLog.Warn("seedance.task_billing_claim_release_failed", zap.String("task_id", taskID), zap.Error(releaseErr))
			}
			completionLog.Error("seedance.record_usage_failed", zap.Error(err))
			reqLog.Debug("seedance.record_usage_failed", zap.Error(err))
		}
	})
}
