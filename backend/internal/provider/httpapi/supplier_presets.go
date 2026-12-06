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

// supplier_presets.go exposes administrator CRUD for shared supplier addresses
// and named API Keys. Supplier and key mutations return display metadata.
// The provider service validates endpoints and handles encryption before writes,
// while handlers preserve stable validation, stale-update, and conflict responses.

// SupplierPresetCommands supplies validated supplier and key maintenance operations.
type SupplierPresetCommands interface {
	// List returns saved supplier metadata and current provider usage in display
	// order. The response identifies matching providers by name and leaves usage
	// unknown when credentials cannot be checked.
	List(context.Context) ([]providercore.SupplierPreset, error)
	// Create validates and persists public supplier metadata.
	Create(context.Context, providercore.SupplierPresetInput) (*providercore.SupplierPreset, error)
	// Update validates supplier metadata and propagates changed addresses to matching providers.
	Update(context.Context, int64, providercore.SupplierPresetInput) (*providercore.SupplierPreset, error)
	// Delete removes one saved supplier preset.
	Delete(context.Context, int64) error
	// AddKeys saves a complete key batch, returning only the new key metadata.
	AddKeys(context.Context, int64, []providercore.SupplierKeyInput) ([]providercore.SupplierKey, error)
	// UpdateKey edits key metadata, propagates changed secrets, and retains the
	// current secret when none is supplied.
	UpdateKey(context.Context, providercore.SupplierKeyReference, providercore.SupplierKeyInput) (*providercore.SupplierKey, error)
	// DeleteKey removes a named key only from the selected supplier.
	DeleteKey(context.Context, providercore.SupplierKeyReference) error
}

// SupplierPresetRequest carries the supplier name and shared upstream address.
type SupplierPresetRequest struct {
	Name    string `json:"name"`     // administrator-visible supplier name
	BaseURL string `json:"base_url"` // shared upstream API root
}

// SupplierKeyBatchRequest groups the named keys saved together under one supplier.
type SupplierKeyBatchRequest struct {
	Keys []providercore.SupplierKeyInput `json:"keys" binding:"required"` // credentials submitted for insertion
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

// List returns supplier addresses, selectable key metadata, and current matching provider usage.
func (h *SupplierPresetsHandler) List(c *gin.Context) {
	values, err := h.commands.List(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, values)
}

// Create strictly binds and stores one supplier's shared connection metadata.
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

// AddKeys validates the owning supplier ID and strictly binds a batch of named
// keys. The service saves every row together and returns metadata without the
// submitted API Key values.
func (h *SupplierPresetsHandler) AddKeys(c *gin.Context) {
	supplierID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || supplierID <= 0 {
		response.BadRequest(c, "Invalid supplier preset ID")
		return
	}
	var request SupplierKeyBatchRequest
	if err := response.BindJSONStrict(c, &request); err != nil {
		response.BadRequest(c, "Invalid supplier key batch")
		return
	}
	values, err := h.commands.AddKeys(c.Request.Context(), supplierID, request.Keys)
	if writeSupplierPresetError(c, err) {
		return
	}
	response.Created(c, values)
}

// UpdateKey replaces one scoped key's metadata and accepts an optional new
// secret. A changed secret is propagated to matching providers in the store.
func (h *SupplierPresetsHandler) UpdateKey(c *gin.Context) {
	ref, valid := supplierKeyPath(c)
	if !valid {
		return
	}
	var request providercore.SupplierKeyInput
	if err := response.BindJSONStrict(c, &request); err != nil {
		response.BadRequest(c, "Invalid supplier key")
		return
	}
	value, err := h.commands.UpdateKey(c.Request.Context(), ref, request)
	if writeSupplierPresetError(c, err) {
		return
	}
	response.Success(c, value)
}

// DeleteKey deletes one key selected by its supplier and key identifiers.
func (h *SupplierPresetsHandler) DeleteKey(c *gin.Context) {
	ref, valid := supplierKeyPath(c)
	if !valid {
		return
	}
	if err := h.commands.DeleteKey(c.Request.Context(), ref); writeSupplierPresetError(c, err) {
		return
	}
	response.Success(c, gin.H{"deleted": true})
}

// supplierKeyPath binds both route identifiers before a key edit or deletion.
// Invalid or nonpositive IDs write a bad request response, and callers stop
// processing when the returned flag is false.
func supplierKeyPath(c *gin.Context) (providercore.SupplierKeyReference, bool) {
	supplierID, supplierErr := strconv.ParseInt(c.Param("id"), 10, 64)
	keyID, keyErr := strconv.ParseInt(c.Param("key_id"), 10, 64)
	if supplierErr != nil || keyErr != nil || supplierID <= 0 || keyID <= 0 {
		response.BadRequest(c, "Invalid supplier or key ID")
		return providercore.SupplierKeyReference{}, false
	}
	return providercore.SupplierKeyReference{SupplierID: supplierID, KeyID: keyID}, true
}

// supplierPresetInput converts the HTTP representation to provider-owned input.
func supplierPresetInput(request SupplierPresetRequest) providercore.SupplierPresetInput {
	return providercore.SupplierPresetInput{
		Name:    request.Name,
		BaseURL: request.BaseURL,
	}
}

// writeSupplierPresetError maps supplier validation, conflict, and missing-resource errors to stable HTTP responses.
// Name conflicts and stale supplier snapshots return 409, while other failures use shared cause-aware mapping.
func writeSupplierPresetError(c *gin.Context, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, providercore.ErrSupplierPresetInvalid):
		response.BadRequest(c, err.Error())
	case errors.Is(err, providercore.ErrSupplierPresetConflict):
		response.Error(c, http.StatusConflict, "A supplier with this name already exists")
	case errors.Is(err, providercore.ErrSupplierPresetChanged):
		response.Error(c, http.StatusConflict, "Supplier address changed. Refresh and retry")
	case errors.Is(err, providercore.ErrSupplierKeyChanged):
		response.Error(c, http.StatusConflict, "Supplier key changed. Refresh and retry")
	case errors.Is(err, providercore.ErrSupplierPresetNotFound):
		response.NotFound(c, "Supplier preset not found")
	default:
		response.ErrorFrom(c, err)
	}
	return true
}
