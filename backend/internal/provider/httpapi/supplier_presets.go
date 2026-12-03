package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	providercore "github.com/TokenFlux/TokenRouter/internal/provider"
	response "github.com/TokenFlux/TokenRouter/internal/server/httpx"
)

// supplier_presets.go exposes provider-owned CRUD operations for public API
// connection metadata. The handler accepts no API Key fields and delegates
// validation, URL policy, and persistence to the provider service.

// SupplierPresetCommands supplies validated supplier preset operations.
type SupplierPresetCommands interface {
	// List returns saved supplier metadata in display order.
	List(context.Context) ([]providercore.SupplierPreset, error)
	// Create validates and persists public supplier metadata.
	Create(context.Context, providercore.SupplierPresetInput) (*providercore.SupplierPreset, error)
	// Update validates and replaces public metadata for one saved supplier.
	Update(context.Context, int64, providercore.SupplierPresetInput) (*providercore.SupplierPreset, error)
	// Delete removes one saved supplier preset.
	Delete(context.Context, int64) error
}

// SupplierPresetRequest supplies editable public supplier connection metadata.
type SupplierPresetRequest struct {
	Name     string `json:"name"`     // administrator-visible supplier name
	Platform string `json:"platform"` // API Key provider platform
	BaseURL  string `json:"base_url"` // upstream API root
}

// SupplierPresetsHandler binds supplier preset routes to provider services.
type SupplierPresetsHandler struct {
	commands SupplierPresetCommands // borrowed validated provider use case
}

// NewSupplierPresetsHandler retains the provider-owned supplier preset use case
// for administrator routes.
func NewSupplierPresetsHandler(commands SupplierPresetCommands) *SupplierPresetsHandler {
	return &SupplierPresetsHandler{commands: commands}
}

// List returns all saved supplier connection presets.
func (h *SupplierPresetsHandler) List(c *gin.Context) {
	values, err := h.commands.List(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, values)
}

// Create strictly binds and validates one public supplier preset.
func (h *SupplierPresetsHandler) Create(c *gin.Context) {
	var request SupplierPresetRequest
	if err := response.BindJSONStrict(c, &request); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	value, err := h.commands.Create(c.Request.Context(), supplierPresetInput(request))
	if writeSupplierPresetError(c, err) {
		return
	}
	response.Created(c, value)
}

// Update strictly binds a replacement supplier preset and validates its path
// identifier before calling the service.
func (h *SupplierPresetsHandler) Update(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid supplier preset ID")
		return
	}
	var request SupplierPresetRequest
	if err := response.BindJSONStrict(c, &request); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	value, err := h.commands.Update(c.Request.Context(), id, supplierPresetInput(request))
	if writeSupplierPresetError(c, err) {
		return
	}
	response.Success(c, value)
}

// Delete removes the requested preset after validating its positive ID.
func (h *SupplierPresetsHandler) Delete(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid supplier preset ID")
		return
	}
	if err := h.commands.Delete(c.Request.Context(), id); writeSupplierPresetError(c, err) {
		return
	}
	response.Success(c, gin.H{"deleted": true})
}

// supplierPresetInput converts the HTTP representation to provider-owned input.
func supplierPresetInput(request SupplierPresetRequest) providercore.SupplierPresetInput {
	return providercore.SupplierPresetInput{
		Name:     request.Name,
		Platform: request.Platform,
		BaseURL:  request.BaseURL,
	}
}

// writeSupplierPresetError writes stable validation, conflict, and missing
// resource responses. Unclassified failures use shared cause-aware mapping.
func writeSupplierPresetError(c *gin.Context, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, providercore.ErrSupplierPresetInvalid):
		response.BadRequest(c, err.Error())
	case errors.Is(err, providercore.ErrSupplierPresetConflict):
		response.Error(c, http.StatusConflict, "A supplier with this name already exists")
	case errors.Is(err, providercore.ErrSupplierPresetNotFound):
		response.NotFound(c, "Supplier preset not found")
	default:
		response.ErrorFrom(c, err)
	}
	return true
}
