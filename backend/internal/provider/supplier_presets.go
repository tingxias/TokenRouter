package provider

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// supplier_presets.go maintains the shared names and endpoints for supplier
// keys. A supplier's connection address is public metadata in the admin API.
// Its named credentials each select their own platform adapter and protocol,
// and the address is checked against the operator URL policy on each save.
//
// @project-doc docs/interfaces/http_api.md#provider_supplier_presets

var (
	// Supplier preset errors distinguish invalid metadata, an absent supplier,
	// and case-insensitive name conflicts for administrator CRUD responses.
	ErrSupplierPresetInvalid  = errors.New("invalid provider supplier preset")
	ErrSupplierPresetNotFound = errors.New("provider supplier preset not found")           // absent supplier identity
	ErrSupplierPresetConflict = errors.New("provider supplier preset name already exists") // conflicting supplier name
)

// SupplierPreset describes one shared address and its selectable key metadata.
type SupplierPreset struct {
	ID        int64         `json:"id"`         // Persistent supplier preset identifier.
	Name      string        `json:"name"`       // Administrator-visible supplier name.
	BaseURL   string        `json:"base_url"`   // Validated upstream API root.
	Keys      []SupplierKey `json:"keys"`       // Named key choices without secrets.
	CreatedAt time.Time     `json:"created_at"` // Supplier record creation timestamp.
	UpdatedAt time.Time     `json:"updated_at"` // Supplier metadata update timestamp.
}

// SupplierPresetInput supplies the editable public metadata for one preset.
type SupplierPresetInput struct {
	Name    string `json:"name"`     // Administrator-visible supplier name.
	BaseURL string `json:"base_url"` // Upstream API root before normalization.
}

// SupplierPresetStore owns supplier metadata and encrypted named key storage.
type SupplierPresetStore interface {
	// List returns supplier and key metadata in administrator display order.
	List(context.Context) ([]SupplierPreset, error)
	// Create stores one validated supplier and returns its generated identity.
	Create(context.Context, SupplierPresetInput) (*SupplierPreset, error)
	// Update replaces supplier name and address and returns current metadata.
	Update(context.Context, int64, SupplierPresetInput) (*SupplierPreset, error)
	// Delete removes a supplier and its keys or reports ErrSupplierPresetNotFound.
	Delete(context.Context, int64) error
	// AddKeys inserts the complete encrypted batch under one supplier. The
	// store rejects the entire batch on a missing supplier or name conflict,
	// returning only key metadata on success.
	AddKeys(context.Context, int64, []StoredSupplierKey) ([]SupplierKey, error)
	// UpdateKey replaces one supplier key's metadata and returns its current
	// display fields. An empty ciphertext keeps the current encrypted value.
	UpdateKey(context.Context, SupplierKeyReference, StoredSupplierKey) (*SupplierKey, error)
	// DeleteKey removes the scoped key or reports ErrSupplierKeyNotFound.
	DeleteKey(context.Context, SupplierKeyReference) error
	// ReadKey reads metadata and ciphertext from the same supplier and key
	// snapshot. An unknown pair returns ErrSupplierKeyNotFound, including when
	// the key exists under a different supplier.
	ReadKey(context.Context, SupplierKeyReference) (StoredSupplierKey, string, error)
}

// SupplierPresetURLValidator applies the operator's outbound URL policy and
// returns its normalized endpoint.
type SupplierPresetURLValidator func(string) (string, error)

// SupplierPresetService validates endpoints and encrypts recoverable supplier keys.
type SupplierPresetService struct {
	store       SupplierPresetStore        // Persistent preset repository.
	validateURL SupplierPresetURLValidator // Current operator URL policy.
	// cipher is nil if the deployment uses an ephemeral configuration key. In
	// that case supplier metadata remains available and secret writes and reads fail.
	cipher SupplierKeyCipher
}

// NewSupplierPresetService retains the repository, operator URL validator,
// and stable deployment cipher. A missing validator rejects supplier writes.
// A nil cipher leaves metadata operations available without enabling secret storage.
func NewSupplierPresetService(store SupplierPresetStore, validateURL SupplierPresetURLValidator, cipher SupplierKeyCipher) *SupplierPresetService {
	return &SupplierPresetService{store: store, validateURL: validateURL, cipher: cipher}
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

// Delete removes one preset and its keys after validating its identifier.
// A nonpositive ID is rejected before persistence, and provider records retain
// the connection settings they copied at creation.
func (s *SupplierPresetService) Delete(ctx context.Context, id int64) error {
	if id <= 0 {
		return fmt.Errorf("%w: id must be positive", ErrSupplierPresetInvalid)
	}
	return s.store.Delete(ctx, id)
}

// normalizeSupplierPreset trims the editable name and address, rejects invalid
// names before parsing the address, and applies the operator scheme and host
// policy to the resulting service URL.
func normalizeSupplierPreset(input SupplierPresetInput, validateURL SupplierPresetURLValidator) (SupplierPresetInput, error) {
	input.Name = strings.TrimSpace(input.Name)
	input.BaseURL = strings.TrimSpace(input.BaseURL)
	if input.Name == "" || len([]rune(input.Name)) > 100 {
		return SupplierPresetInput{}, fmt.Errorf("%w: name must contain between 1 and 100 characters", ErrSupplierPresetInvalid)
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
