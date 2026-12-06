package provider

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/pkg/apperror"
)

// supplier_presets.go maintains shared supplier addresses and named API Keys
// for provider creation. The service encrypts credentials, reports matching
// provider usage from current connection values, and applies supplier changes
// to matching provider records transactionally.
//
// @project-doc docs/interfaces/http_api.md#provider_supplier_presets

var (
	// Supplier preset errors distinguish invalid metadata, absent suppliers,
	// name conflicts, and stale address snapshots in administrator responses.
	ErrSupplierPresetInvalid  = errors.New("invalid provider supplier preset")
	ErrSupplierPresetNotFound = errors.New("provider supplier preset not found")           // absent supplier identity
	ErrSupplierPresetConflict = errors.New("provider supplier preset name already exists") // conflicting supplier name
	ErrSupplierPresetChanged  = errors.New("provider supplier preset changed during update")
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

// SupplierEndpointKey identifies a supplier credential for existing provider matching.
type SupplierEndpointKey struct {
	Platform string // Native provider platform adapter.
	APIKey   string // Decrypted key compared only in server memory.
}

// SupplierPresetStore owns supplier metadata and encrypted named key storage.
type SupplierPresetStore interface {
	// List returns supplier and key metadata in administrator display order.
	List(context.Context) ([]SupplierPreset, error)
	// Get returns one supplier and its selectable key metadata or reports that
	// the requested supplier identity is absent.
	Get(context.Context, int64) (*SupplierPreset, error)
	// Create stores one validated supplier and returns its generated identity.
	Create(context.Context, SupplierPresetInput) (*SupplierPreset, error)
	// Update replaces supplier name and address and returns current metadata.
	Update(context.Context, int64, SupplierPresetInput) (*SupplierPreset, error)
	// UpdateWithProviderEndpoints replaces a changed address and the matching
	// provider credentials in one storage transaction. It checks the supplied
	// prior address under lock and reports stale snapshots without partial writes.
	UpdateWithProviderEndpoints(context.Context, SupplierPreset, SupplierPresetInput, []SupplierEndpointKey) (*SupplierPreset, error)
	// Delete removes a supplier and its keys or reports ErrSupplierPresetNotFound.
	Delete(context.Context, int64) error
	// AddKeys inserts the complete encrypted batch under one supplier. The
	// store rejects the entire batch on a missing supplier or name conflict,
	// returning only key metadata on success.
	AddKeys(context.Context, int64, []StoredSupplierKey) ([]SupplierKey, error)
	// ListKeyUsageCandidates returns encrypted keys and shared addresses for server-side usage inspection.
	// Callers decrypt only after listing, keep plaintext in memory, and skip keys whose ciphertext cannot be read.
	ListKeyUsageCandidates(context.Context) ([]SupplierKeyUsageCandidate, error)
	// ListProviderKeyUsage matches provider configuration against decrypted keys and returns names for every matching key.
	// Implementations compare credentials in memory. Decrypted supplier keys
	// stay out of SQL parameters, and usage matches contain only provider metadata.
	ListProviderKeyUsage(context.Context, []SupplierKeyUsageLookup) ([]SupplierKeyUsage, error)
	// UpdateKey edits metadata and preserves the current ciphertext when none is supplied.
	UpdateKey(context.Context, SupplierKeyReference, StoredSupplierKey) (*SupplierKey, error)
	// UpdateKeyWithProviderCredentials rotates one key and all matching
	// provider credentials after checking the current supplier and key snapshot.
	UpdateKeyWithProviderCredentials(context.Context, SupplierKeyReference, StoredSupplierKey, SupplierKeyRotation) (*SupplierKey, error)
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

// List returns supplier metadata and key usage matched against current API Key provider configuration.
// A missing cipher or unreadable ciphertext leaves usage unknown, while storage errors stop the response.
func (s *SupplierPresetService) List(ctx context.Context) ([]SupplierPreset, error) {
	values, err := s.store.List(ctx)
	if err != nil {
		return nil, err
	}
	if s.cipher == nil {
		return values, nil
	}

	candidates, err := s.store.ListKeyUsageCandidates(ctx)
	if err != nil {
		return nil, err
	}
	listedKeys := make(map[SupplierKeyReference]*SupplierKey)
	for supplierIndex := range values {
		supplier := &values[supplierIndex]
		for keyIndex := range supplier.Keys {
			key := &supplier.Keys[keyIndex]
			listedKeys[SupplierKeyReference{SupplierID: supplier.ID, KeyID: key.ID}] = key
		}
	}
	lookups := make([]SupplierKeyUsageLookup, 0, len(candidates))
	for _, candidate := range candidates {
		reference := SupplierKeyReference{SupplierID: candidate.SupplierID, KeyID: candidate.Key.ID}
		value := listedKeys[reference]
		if value == nil {
			continue
		}
		apiKey, err := s.cipher.Decrypt(candidate.Key.Ciphertext)
		if err != nil {
			continue
		}
		value.Providers = []SupplierKeyProvider{}
		lookups = append(lookups, SupplierKeyUsageLookup{
			Reference: reference,
			BaseURL:   candidate.BaseURL,
			Platform:  candidate.Key.Platform,
			APIKey:    apiKey,
		})
	}
	if len(lookups) == 0 {
		return values, nil
	}

	usages, err := s.store.ListProviderKeyUsage(ctx, lookups)
	if err != nil {
		return nil, err
	}
	for _, usage := range usages {
		if value := listedKeys[usage.Reference]; value != nil {
			providers := usage.Providers
			if providers == nil {
				// Preserve an empty array so clients distinguish a readable unused key from unknown usage.
				providers = []SupplierKeyProvider{}
			}
			value.Providers = providers
		}
	}
	return values, nil
}

// Create validates and stores one public supplier preset.
func (s *SupplierPresetService) Create(ctx context.Context, input SupplierPresetInput) (*SupplierPreset, error) {
	normalized, err := normalizeSupplierPreset(input, s.validateURL)
	if err != nil {
		return nil, err
	}
	return s.store.Create(ctx, normalized)
}

// Update validates the replacement and propagates changed addresses to matching existing provider credentials.
// Name-only edits update metadata directly. Address edits decrypt current keys before selecting matching providers.
// The repository rechecks the previous address under lock and commits supplier, provider, and event changes together.
// A stale address or storage failure stops the request before any partial endpoint update is applied to provider records.
func (s *SupplierPresetService) Update(ctx context.Context, id int64, input SupplierPresetInput) (*SupplierPreset, error) {
	if id <= 0 {
		return nil, fmt.Errorf("%w: id must be positive", ErrSupplierPresetInvalid)
	}
	normalized, err := normalizeSupplierPreset(input, s.validateURL)
	if err != nil {
		return nil, err
	}
	current, err := s.store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if normalized.BaseURL != current.BaseURL {
		keys, err := s.supplierProviderKeys(ctx, current)
		if err != nil {
			return nil, err
		}
		return s.store.UpdateWithProviderEndpoints(ctx, *current, normalized, keys)
	}
	return s.store.Update(ctx, id, normalized)
}

// supplierProviderKeys decrypts current keys so persistence can match provider rows without putting secrets in SQL parameters.
// A missing cipher, key read error, changed supplier address, or decrypt failure stops the address update before persistence.
func (s *SupplierPresetService) supplierProviderKeys(ctx context.Context, supplier *SupplierPreset) ([]SupplierEndpointKey, error) {
	if len(supplier.Keys) == 0 {
		return nil, nil
	}
	if s.cipher == nil {
		return nil, errSupplierKeyCipher
	}

	keys := make([]SupplierEndpointKey, 0, len(supplier.Keys))
	for _, metadata := range supplier.Keys {
		key, baseURL, err := s.store.ReadKey(ctx, SupplierKeyReference{
			SupplierID: supplier.ID,
			KeyID:      metadata.ID,
		})
		if err != nil {
			return nil, err
		}
		if baseURL != supplier.BaseURL {
			return nil, ErrSupplierPresetChanged
		}
		apiKey, err := s.cipher.Decrypt(key.Ciphertext)
		if err != nil {
			return nil, apperror.InternalServer("SUPPLIER_KEY_DECRYPTION_FAILED", "Could not read the saved supplier key")
		}
		keys = append(keys, SupplierEndpointKey{Platform: key.Platform, APIKey: apiKey})
	}
	return keys, nil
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
