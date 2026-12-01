package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/TokenFlux/TokenRouter/internal/ops"
	response "github.com/TokenFlux/TokenRouter/internal/server/httpx"
)

// ops_notification_center_handler.go exposes the administrator's channel list,
// replacement operation, and one-way test send without returning credentials.
// @project-doc docs/operations/ops_monitoring_and_alerting.md#ops_notification_center

// opsNotificationChannelTestRequest selects one saved channel for a fixed test.
type opsNotificationChannelTestRequest struct {
	ChannelID string `json:"channel_id"` // persisted route identifier
}

// GetOpsNotificationCenterConfig returns channel metadata and secret-presence
// flags after checking that Ops monitoring is available.
func (h *OpsHandler) GetOpsNotificationCenterConfig(c *gin.Context) {
	if h.opsService == nil {
		response.Error(c, http.StatusServiceUnavailable, "Ops service not available")
		return
	}
	if err := h.opsService.RequireMonitoringEnabled(c.Request.Context()); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	config, err := h.opsService.GetOpsNotificationCenterConfig(c.Request.Context())
	if err != nil {
		response.Error(c, http.StatusInternalServerError, "Failed to get operations notification channels")
		return
	}
	response.Success(c, config)
}

// UpdateOpsNotificationCenterConfig strictly decodes and validates channel
// changes while ensuring saved webhook credentials remain absent from responses.
func (h *OpsHandler) UpdateOpsNotificationCenterConfig(c *gin.Context) {
	if h.opsService == nil {
		response.Error(c, http.StatusServiceUnavailable, "Ops service not available")
		return
	}
	if err := h.opsService.RequireMonitoringEnabled(c.Request.Context()); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	var request ops.OpsNotificationCenterConfigUpdateRequest
	if err := response.BindJSONStrict(c, &request); err != nil {
		response.BadRequest(c, "Invalid request body")
		return
	}
	config, err := h.opsService.UpdateOpsNotificationCenterConfig(c.Request.Context(), &request)
	if err != nil {
		response.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	response.Success(c, config)
}

// TestOpsNotificationChannel sends a fixed static card or email through one
// saved destination and never accepts credentials in its request body.
func (h *OpsHandler) TestOpsNotificationChannel(c *gin.Context) {
	if h.opsService == nil {
		response.Error(c, http.StatusServiceUnavailable, "Ops service not available")
		return
	}
	if err := h.opsService.RequireMonitoringEnabled(c.Request.Context()); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	var request opsNotificationChannelTestRequest
	if err := response.BindJSONStrict(c, &request); err != nil {
		response.BadRequest(c, "Invalid request body")
		return
	}
	if err := h.opsService.TestOpsNotificationChannel(c.Request.Context(), request.ChannelID); err != nil {
		response.Error(c, http.StatusBadGateway, "Operations notification test failed")
		return
	}
	response.Success(c, gin.H{"sent": true})
}
