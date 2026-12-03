package provider

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/routing/capability"
)

// supplier_presets.go defines persistent public connection presets for API Key
// providers. Presets contain no credentials, and every provider created from a
// preset remains an independent scheduling and billing record. The service
// validates the selected platform and endpoint on every write so stored rows
// remain ordinary untrusted input when they are later applied to provider
// credentials.
//
// @project-doc docs/interfaces/http_api.md#provider_supplier_presets

var (
	// ErrSupplierPresetInvalid identifies invalid names, platforms, and endpoint
	// URLs before persistence.
	ErrSupplierPresetInvalid = errors.New("invalid provider supplier preset")
	// ErrSupplierPresetNotFound identifies update and delete requests for absent
	// supplier presets.
	ErrSupplierPresetNotFound = errors.New("provider supplier preset not found")
	// ErrSupplierPresetConflict identifies a supplier name already in use.
	ErrSupplierPresetConflict = errors.New("provider supplier preset name already exists")
)

// SupplierPreset stores public connection metadata used to initialize provider
// creation forms.
type SupplierPreset struct {
	ID        int64     `json:"id"`         // Persistent supplier preset identifier.
	Name      string    `json:"name"`       // Administrator-visible supplier name.
	Platform  string    `json:"platform"`   // API Key provider platform.
	BaseURL   string    `json:"base_url"`   // Validated upstream API root.
	CreatedAt time.Time `json:"created_at"` // Creation timestamp.
	UpdatedAt time.Time `json:"updated_at"` // Latest update timestamp.
}

// SupplierPresetInput supplies the editable public metadata for one preset.
type SupplierPresetInput struct {
	Name     string `json:"name"`     // Administrator-visible supplier name.
	Platform string `json:"platform"` // API Key provider platform.
	BaseURL  string `json:"base_url"` // Upstream API root before normalization.
}

// SupplierPresetStore persists public connection presets without API Key
// credentials or provider runtime state.
type SupplierPresetStore interface {
	// List returns all presets in display order.
	List(context.Context) ([]SupplierPreset, error)
	// Create stores one validated preset and returns database-generated fields.
	Create(context.Context, SupplierPresetInput) (*SupplierPreset, error)
	// Update replaces editable metadata and returns the stored preset.
	Update(context.Context, int64, SupplierPresetInput) (*SupplierPreset, error)
	// Delete removes one preset or reports ErrSupplierPresetNotFound.
	Delete(context.Context, int64) error
}

// SupplierPresetURLValidator applies the operator's outbound URL policy and
// returns its normalized endpoint.
type SupplierPresetURLValidator func(string) (string, error)

// SupplierPresetService validates supplier metadata before delegating
// persistence. The store and URL policy are borrowed application services.
type SupplierPresetService struct {
	store       SupplierPresetStore        // Persistent preset repository.
	validateURL SupplierPresetURLValidator // Current operator URL policy.
}

// NewSupplierPresetService retains the repository and current URL validator.
// The validator is required so supplier writes fail closed when application
// assembly omits the outbound policy.
func NewSupplierPresetService(store SupplierPresetStore, validateURL SupplierPresetURLValidator) *SupplierPresetService {
	return &SupplierPresetService{store: store, validateURL: validateURL}
}

// List returns the repository's current presets. The caller receives the
// repository error unchanged so transport adapters can preserve its cause.
func (s *SupplierPresetService) List(ctx context.Context) ([]SupplierPreset, error) {
	return s.store.List(ctx)
}

// Create validates and stores one public supplier preset.
func (s *SupplierPresetService) Create(ctx context.Context, input SupplierPresetInput) (*SupplierPreset, error) {
	normalized, err := normalizeSupplierPreset(input, s.validateURL)
	if err != nil {
		return nil, err
	}
	return s.store.Create(ctx, normalized)
}

// Update validates all editable fields before replacing a stored preset. A
// nonpositive identifier is rejected without reaching persistence.
func (s *SupplierPresetService) Update(ctx context.Context, id int64, input SupplierPresetInput) (*SupplierPreset, error) {
	if id <= 0 {
		return nil, fmt.Errorf("%w: id must be positive", ErrSupplierPresetInvalid)
	}
	normalized, err := normalizeSupplierPreset(input, s.validateURL)
	if err != nil {
		return nil, err
	}
	return s.store.Update(ctx, id, normalized)
}

// Delete removes one preset after validating its identifier.
func (s *SupplierPresetService) Delete(ctx context.Context, id int64) error {
	if id <= 0 {
		return fmt.Errorf("%w: id must be positive", ErrSupplierPresetInvalid)
	}
	return s.store.Delete(ctx, id)
}

// normalizeSupplierPreset trims editable values, checks API Key platform
// support, rejects URL components that cannot belong to a service root, and
// applies the current operator scheme and host policy.
func normalizeSupplierPreset(input SupplierPresetInput, validateURL SupplierPresetURLValidator) (SupplierPresetInput, error) {
	input.Name = strings.TrimSpace(input.Name)
	input.Platform = strings.TrimSpace(input.Platform)
	input.BaseURL = strings.TrimSpace(input.BaseURL)
	if input.Name == "" || len([]rune(input.Name)) > 100 {
		return SupplierPresetInput{}, fmt.Errorf("%w: name must contain between 1 and 100 characters", ErrSupplierPresetInvalid)
	}
	if !supplierPresetPlatformSupported(input.Platform) {
		return SupplierPresetInput{}, fmt.Errorf("%w: platform does not support API Key providers", ErrSupplierPresetInvalid)
	}
	normalizedURL, err := ValidateOperatorBaseURL(input.BaseURL, validateURL)
	if err != nil {
		return SupplierPresetInput{}, fmt.Errorf("%w: %v", ErrSupplierPresetInvalid, err)
	}
	input.BaseURL = normalizedURL
	return input, nil
}

// ValidateOperatorBaseURL rejects URL parts that cannot belong to a service
// root, then applies the supplied operator policy and returns its normalized
// endpoint. Provider creation calls this again when credentials are submitted,
// so a saved supplier preset never bypasses the current host or scheme policy.
func ValidateOperatorBaseURL(raw string, validateURL SupplierPresetURLValidator) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || strings.Contains(raw, "#") {
		return "", errors.New("base_url must be a service URL without credentials, query, or fragment")
	}
	if validateURL == nil {
		return "", errors.New("URL policy is unavailable")
	}
	normalized, err := validateURL(raw)
	if err != nil {
		return "", fmt.Errorf("base_url is not allowed: %w", err)
	}
	return normalized, nil
}

// supplierPresetPlatformSupported admits only platforms whose native
// capability catalogue supports API Key authentication.
func supplierPresetPlatformSupported(platform string) bool {
	switch platform {
	case capability.PlatformAnthropic,
		capability.PlatformOpenAI,
		capability.PlatformGemini,
		capability.PlatformGrok,
		capability.PlatformKimi,
		capability.PlatformZhipu,
		capability.PlatformDeepseek,
		capability.PlatformJev,
		capability.PlatformOpenCode:
		return true
	default:
		return false
	}
}
