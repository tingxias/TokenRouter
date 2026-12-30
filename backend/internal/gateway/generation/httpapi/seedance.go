package httpapi

import (
	"errors"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"go.uber.org/zap"

	"github.com/TokenFlux/TokenRouter/internal/apikey"
	keyhttp "github.com/TokenFlux/TokenRouter/internal/apikey/httpapi"
	"github.com/TokenFlux/TokenRouter/internal/billing"
	gatewaygeneration "github.com/TokenFlux/TokenRouter/internal/gateway/generation"
	gatewayhttp "github.com/TokenFlux/TokenRouter/internal/gateway/httpapi"
	gatewayimage "github.com/TokenFlux/TokenRouter/internal/gateway/image"
	gatewayvideo "github.com/TokenFlux/TokenRouter/internal/gateway/video"
	"github.com/TokenFlux/TokenRouter/internal/identity/httpapi/authctx"
	"github.com/TokenFlux/TokenRouter/internal/routing"
	"github.com/TokenFlux/TokenRouter/internal/routing/capability"
)

// SeedanceTaskCreate dispatches native Ark asynchronous task creation.
func (h *Handler) SeedanceTaskCreate(c *gin.Context) {
	h.SeedanceTask(c, "create", "")
}

// SeedanceTaskStatus dispatches status polling for a saved Ark task.
func (h *Handler) SeedanceTaskStatus(c *gin.Context) {
	h.SeedanceTask(c, "status", c.Param("task_id"))
}

// SeedanceTaskDelete dispatches cancellation for a saved Ark task.
func (h *Handler) SeedanceTaskDelete(c *gin.Context) {
	h.SeedanceTask(c, "delete", c.Param("task_id"))
}

// SeedanceTask admits Ark task creation, status and delete operations, then
// runs one provider attempt with task ownership preserved across polling.
func (h *Handler) SeedanceTask(c *gin.Context, operation, taskID string) {
	done, accepted := h.BeginRequest(c, "openai")
	if !accepted {
		return
	}
	defer done()

	streamStarted := false
	defer gatewayhttp.RecoverOutput(c, &streamStarted)
	started := time.Now()
	access, ok := keyhttp.GetAPIKeyFromContext(c)
	if !ok {
		gatewayhttp.DefaultOpenAIErrorOutput().WriteError(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}
	subject, ok := authctx.GetAuthSubjectFromContext(c)
	if !ok {
		gatewayhttp.DefaultOpenAIErrorOutput().WriteError(c, http.StatusInternalServerError, "api_error", "User context not found")
		return
	}
	log := gatewayhttp.RequestLogger(c, "handler.openai_gateway.seedance", zap.Int64("user_id", subject.UserID), zap.Int64("api_key_id", access.ID), zap.Any("group_id", access.GroupID), zap.String("operation", operation))
	if !h.Dependencies.Ensure(c, log) {
		return
	}

	create := operation == "create"
	lookup := operation == "status" || operation == "delete"
	var body []byte
	requestModel := ""
	contentType := c.GetHeader("Content-Type")
	if create {
		body, ok = gatewayhttp.ReadOperationBody(c, gatewayhttp.DefaultOpenAIErrorOutput().WriteError)
		if !ok {
			return
		}
		mediaType, _, mediaTypeErr := mime.ParseMediaType(contentType)
		if mediaTypeErr != nil || !strings.EqualFold(mediaType, "application/json") || !gjson.ValidBytes(body) {
			gatewayhttp.DefaultOpenAIErrorOutput().WriteError(c, http.StatusBadRequest, "invalid_request_error", "Seedance task requests must use application/json")
			return
		}
		requestJSON := gjson.ParseBytes(body)
		if !requestJSON.IsObject() {
			gatewayhttp.DefaultOpenAIErrorOutput().WriteError(c, http.StatusBadRequest, "invalid_request_error", "Seedance task requests must be a JSON object")
			return
		}
		model := requestJSON.Get("model")
		if model.Type != gjson.String || strings.TrimSpace(model.String()) == "" {
			gatewayhttp.DefaultOpenAIErrorOutput().WriteError(c, http.StatusBadRequest, "invalid_request_error", "model is required")
			return
		}
		content := requestJSON.Get("content")
		if !content.IsArray() || len(content.Array()) == 0 {
			gatewayhttp.DefaultOpenAIErrorOutput().WriteError(c, http.StatusBadRequest, "invalid_request_error", "content must be a non-empty array")
			return
		}
		requestModel = strings.TrimSpace(model.String())
	} else if !lookup || strings.TrimSpace(taskID) == "" {
		gatewayhttp.DefaultOpenAIErrorOutput().WriteError(c, http.StatusBadRequest, "invalid_request_error", "task_id is required")
		return
	}

	log = log.With(zap.String("model", requestModel), zap.String("task_id", taskID))
	gatewayhttp.ObserveOperationRequest(c, requestModel, false, true)
	boundProviderID := int64(0)
	compositeLookup := lookup && access.IsComposite && access.GroupID == nil
	if compositeLookup {
		var err error
		access, boundProviderID, err = h.resolveCompositeSeedanceAPIKey(c, access, taskID, subject.UserID)
		if err != nil || access == nil || boundProviderID <= 0 {
			log.Info("seedance.task_lookup_owner_binding_missing", zap.Error(err))
			gatewayhttp.DefaultOpenAIErrorOutput().WriteError(c, http.StatusNotFound, "not_found_error", "Seedance task not found")
			return
		}
		log = log.With(zap.Any("resolved_group_id", access.GroupID))
	}
	if create {
		if access.Group == nil || !access.Group.AllowsImageGeneration() {
			gatewayhttp.MarkOpsClientBusinessLimited(c, gatewayhttp.OpsClientBusinessLimitedReasonLocalFeatureGate)
			gatewayhttp.DefaultOpenAIErrorOutput().WriteError(c, http.StatusForbidden, "permission_error", gatewayimage.ImageGenerationPermissionMessage)
			return
		}
		if h.moderateImage(c, log, access, subject, requestModel, body) {
			return
		}
		release, acquired := h.AcquireImage(c, false)
		if !acquired {
			return
		}
		if release != nil {
			defer release()
		}
	}
	h.BindErrors(c)
	gatewayhttp.SetOpsLatencyMs(c, gatewayhttp.OpsAuthLatencyMsKey, time.Since(started).Milliseconds())
	userRelease, ok := h.AcquireUser(c, subject.UserID, subject.Concurrency, false, &streamStarted, log)
	if !ok {
		return
	}
	if userRelease != nil {
		defer userRelease()
	}
	if !compositeLookup {
		if failure := h.FundingFailure(c, false); failure != nil {
			log.Info("seedance.billing_eligibility_check_failed", zap.Error(failure.Err))
			if failure.RetryAfter > 0 {
				c.Header("Retry-After", strconv.Itoa(failure.RetryAfter))
			}
			gatewayhttp.DefaultOpenAIErrorOutput().WriteError(c, failure.Status, failure.Code, failure.Message)
			return
		}
	}

	cacheTaskID := gatewayvideo.SeedanceTaskCacheID(taskID)
	seed := body
	if len(seed) == 0 {
		seed = []byte(cacheTaskID)
	}
	sessionHash := gatewayhttp.GenerateExplicitOpenAISessionHash(c, seed)
	if lookup {
		sessionHash = gatewayvideo.SeedanceMediaVideoRequestSessionHash(taskID, subject.UserID, access.ID)
		if boundProviderID <= 0 {
			var err error
			boundProviderID, err = h.VideoTasks.ResolveSeedanceVideoRequestProvider(c.Request.Context(), access.GroupID, taskID, subject.UserID, access.ID)
			if err != nil || boundProviderID <= 0 {
				log.Info("seedance.task_lookup_owner_binding_missing", zap.Error(err))
				gatewayhttp.DefaultOpenAIErrorOutput().WriteError(c, http.StatusNotFound, "not_found_error", "Seedance task not found")
				return
			}
		}
	}
	ctx, mapping := h.Plan(c, access, requestModel, false)
	routingModel := strings.TrimSpace(mapping.MappedModel)
	if routingModel == "" {
		routingModel = requestModel
	}
	forwardBody := body
	if create && mapping.Mapped && strings.TrimSpace(mapping.MappedModel) != "" {
		forwardBody = replaceSeedanceModelInBody(body, mapping.MappedModel)
	}
	requestOperation := capability.GenerateVideo
	if lookup {
		requestOperation = capability.VideoStatus
	}
	subscription, _ := gatewayhttp.SubscriptionFromContext(c)
	attempt := &generationRequestAdapter{
		h: h, c: c, apiKey: access, subject: subject, subscription: subscription, reqLog: log,
		streamStarted: &streamStarted, seedance: true, body: body, requestModel: requestModel,
		routingModel: routingModel, sessionHash: sessionHash, groupMapping: mapping, requestID: taskID,
		contentType: contentType, seedanceOperation: operation, boundProviderID: boundProviderID,
	}
	gatewaygeneration.Run(ctx, gatewaygeneration.GenerationRequest{
		Operation: requestOperation, Body: forwardBody, MaxSwitches: h.MaxSwitches, NoRetry: true, RoutingStarted: time.Now(),
	}, attempt)
}

// replaceSeedanceModelInBody rewrites only the top-level model field and keeps
// the original request when the body cannot be patched.
func replaceSeedanceModelInBody(body []byte, model string) []byte {
	if len(body) == 0 {
		return body
	}
	if current := gjson.GetBytes(body, "model"); current.Exists() && current.Type == gjson.String && current.String() == model {
		return body
	}
	rewritten, err := sjson.SetBytes(body, "model", model)
	if err != nil {
		return body
	}
	return rewritten
}

func (h *Handler) resolveCompositeSeedanceAPIKey(c *gin.Context, apiKey *apikey.APIKey, taskID string, userID int64) (*apikey.APIKey, int64, error) {
	if h == nil || h.VideoTasks == nil || apiKey == nil {
		return nil, 0, errors.New("seedance task binding is unavailable")
	}
	bindings := make([]gatewayvideo.VideoBinding, len(apiKey.CompositeGroups))
	for i, binding := range apiKey.CompositeGroups {
		bindings[i] = gatewayvideo.VideoBinding{GroupID: binding.GroupID, Present: binding.Group != nil}
	}
	owner, err := h.VideoTasks.ResolveCompositeSeedanceVideo(c.Request.Context(), taskID, userID, apiKey.ID, bindings)
	if err != nil {
		return nil, 0, err
	}
	selected := *apiKey
	selected.GroupID = &owner.GroupID
	if owner.BindingIndex >= 0 {
		selected.Group = apiKey.CompositeGroups[owner.BindingIndex].Group
	} else {
		selected.Group = &routing.Group{ID: owner.GroupID, Status: billing.StatusActive, Hydrated: true}
	}
	return &selected, owner.ProviderID, nil
}
