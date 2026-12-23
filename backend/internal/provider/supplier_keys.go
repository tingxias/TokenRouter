package provider

import (
	"context"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/TokenFlux/TokenRouter/internal/pkg/apperror"
	"github.com/TokenFlux/TokenRouter/internal/protocol"
	"github.com/TokenFlux/TokenRouter/internal/routing/capability"
)

// supplier_keys.go stores named upstream credentials and resolves them for
// provider creation, unsaved model discovery, and usage display. Each key
// selects one platform and native protocol at the shared address, while
// supplier API responses expose metadata and matching provider names without
// credential values.
//
// Creation and model previews read the endpoint and matching key in one scoped
// lookup. The server owns the connection fields, so a client cannot redirect a
// saved key through a submitted address or enable another protocol alongside
// the saved one. Creation stores resolved credentials on the provider, while
// model previews use the same credentials only for their live query. Address
// edits explicitly propagate matching supplier changes, and key rotations
// update provider rows in place.

const (
	// maxSupplierKeysPerBatch bounds the number of credentials encrypted and
	// inserted by one administrator request.
	maxSupplierKeysPerBatch = 100
)

var (
	// These errors distinguish unavailable credentials and malformed or conflicting
	// key choices in both supplier maintenance and provider creation responses.
	ErrSupplierKeyNotFound = apperror.NotFound("SUPPLIER_KEY_NOT_FOUND", "Supplier key not found")
	ErrSupplierKeyConflict = apperror.Conflict("SUPPLIER_KEY_NAME_CONFLICT", "Key names must be unique within a supplier")
	ErrSupplierKeyChanged  = apperror.Conflict("SUPPLIER_KEY_CHANGED", "Supplier key changed during update")
	errSupplierKeyCipher   = apperror.ServiceUnavailable("SUPPLIER_KEY_ENCRYPTION_UNAVAILABLE", "Configure security.secret_encryption_key to store or use supplier keys")
)

// SupplierKey describes selectable metadata and current usage for one named upstream credential.
type SupplierKey struct {
	ID       int64               `json:"id"`       // Persistent key identifier.
	Name     string              `json:"name"`     // Administrator-visible key name.
	Platform string              `json:"platform"` // Native provider platform adapter.
	Protocol protocol.ProtocolID `json:"protocol"` // Enabled native upstream protocol.
	// Providers contains all current matches. Empty means unused, while nil
	// means the server could not inspect the encrypted key.
	Providers []SupplierKeyProvider `json:"providers"` // Provider records using this key's connection values.
}

// SupplierKeyProvider identifies a provider using the saved key's current connection values.
type SupplierKeyProvider struct {
	ID   int64  `json:"id"`   // Persistent provider identifier.
	Name string `json:"name"` // Administrator-visible provider name.
}

// SupplierKeyUsageCandidate carries encrypted server-side key data for usage inspection.
type SupplierKeyUsageCandidate struct {
	// SupplierID, BaseURL, and Key identify one current candidate. Ciphertext
	// remains encrypted until the service decrypts it in memory for matching.
	SupplierID int64             // Owning supplier identifier.
	BaseURL    string            // Shared API root copied into provider configuration.
	Key        StoredSupplierKey // Saved key metadata and ciphertext.
}

// SupplierKeyUsageLookup supplies one decrypted connection identity for in-memory matching.
type SupplierKeyUsageLookup struct {
	// Reference, BaseURL, and Platform describe one identity with APIKey. The
	// credential remains in process memory for matching and never enters query parameters.
	Reference SupplierKeyReference // Supplier and key identity receiving matches.
	BaseURL   string               // Shared API root copied into provider configuration.
	Platform  string               // Native provider adapter copied into provider configuration.
	APIKey    string               // Decrypted credential compared only in server memory.
}

// SupplierKeyUsage contains the current provider records matching one saved key.
type SupplierKeyUsage struct {
	Reference SupplierKeyReference  // Supplier and key identity receiving these providers.
	Providers []SupplierKeyProvider // Non-deleted API Key provider records with matching credentials.
}

// SupplierKeyInput describes editable metadata and an optional credential replacement.
type SupplierKeyInput struct {
	Name     string              `json:"name"`     // Administrator-visible key name.
	Platform string              `json:"platform"` // Native provider platform adapter.
	Protocol protocol.ProtocolID `json:"protocol"` // Enabled native upstream protocol.
	// APIKey is required on creation. Update omission or null keeps the saved
	// secret, while a supplied blank value is rejected.
	APIKey *string `json:"api_key,omitempty"`
}

// StoredSupplierKey keeps ciphertext separate from the key metadata sent to administrators.
type StoredSupplierKey struct {
	SupplierKey // display metadata only
	// Ciphertext is empty only when an update keeps the stored credential. The
	// repository never returns this field through an administrator response.
	Ciphertext string `json:"-"`
}

// SupplierKeyRotation supplies the locked snapshot and credential values
// needed to update matching provider records with a replacement secret.
type SupplierKeyRotation struct {
	CurrentKey        StoredSupplierKey   // Key snapshot read before encryption.
	CurrentBaseURL    string              // Supplier endpoint from the same snapshot.
	Previous          SupplierEndpointKey // Old provider identity used for exact matching.
	ReplacementAPIKey string              // New provider credential stored after key rotation.
}

// SupplierKeyReference selects a saved credential within an explicit supplier.
type SupplierKeyReference struct {
	SupplierID int64 `json:"supplier_id"` // owning supplier identifier
	KeyID      int64 `json:"key_id"`      // selected key identifier
}

// SupplierKeyCipher protects credentials using the deployment's stable secret encryption key.
type SupplierKeyCipher interface {
	// Encrypt authenticates and protects key text before it reaches storage.
	Encrypt(string) (string, error)
	// Decrypt verifies ciphertext before exposing the recovered key to creation.
	Decrypt(string) (string, error)
}

// MatchesPersistedSnapshot reports whether two saved keys retain identical
// metadata and encrypted credentials. It ignores derived provider usage
// because that list is refreshed from current provider configuration.
func (key StoredSupplierKey) MatchesPersistedSnapshot(other StoredSupplierKey) bool {
	return key.ID == other.ID &&
		key.Name == other.Name &&
		key.Platform == other.Platform &&
		key.Protocol == other.Protocol &&
		key.Ciphertext == other.Ciphertext
}

// AddKeys validates and encrypts one batch before inserting any keys. Names
// are scoped to one supplier and compared case-insensitively by storage.
// Validation or a repository error rejects the entire batch.
func (s *SupplierPresetService) AddKeys(ctx context.Context, supplierID int64, inputs []SupplierKeyInput) ([]SupplierKey, error) {
	if supplierID <= 0 {
		return nil, apperror.BadRequest("SUPPLIER_KEY_INVALID", "Supplier ID must be positive")
	}
	if len(inputs) == 0 || len(inputs) > maxSupplierKeysPerBatch {
		return nil, apperror.BadRequest("SUPPLIER_KEY_INVALID", "Add between 1 and 100 keys at a time")
	}
	// Prepare the full batch before the store writes it, so an invalid or
	// unencryptable later entry cannot leave an earlier credential saved alone.
	keys := make([]StoredSupplierKey, 0, len(inputs))
	for _, input := range inputs {
		if input.APIKey == nil {
			return nil, apperror.BadRequest("SUPPLIER_KEY_INVALID", "An API Key is required for every new supplier key")
		}
		key, err := s.prepareKey(input)
		if err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return s.store.AddKeys(ctx, supplierID, keys)
}

// UpdateKey saves the selected key's metadata and optional replacement secret.
// Secret replacements update matching provider credentials with the key, while
// omission keeps the current encrypted value, including a concurrent rotation.
func (s *SupplierPresetService) UpdateKey(ctx context.Context, ref SupplierKeyReference, input SupplierKeyInput) (*SupplierKey, error) {
	if err := ref.validate(); err != nil {
		return nil, err
	}
	key, err := s.prepareKey(input)
	if err != nil {
		return nil, err
	}
	if input.APIKey == nil {
		return s.store.UpdateKey(ctx, ref, key)
	}
	current, baseURL, err := s.store.ReadKey(ctx, ref)
	if err != nil {
		return nil, err
	}
	previousAPIKey, err := s.cipher.Decrypt(current.Ciphertext)
	if err != nil {
		return nil, apperror.InternalServer("SUPPLIER_KEY_DECRYPTION_FAILED", "Could not read the saved supplier key")
	}
	replacementAPIKey := strings.TrimSpace(*input.APIKey)
	rotation := SupplierKeyRotation{
		CurrentKey:        current,
		CurrentBaseURL:    baseURL,
		Previous:          SupplierEndpointKey{Platform: current.Platform, APIKey: previousAPIKey},
		ReplacementAPIKey: replacementAPIKey,
	}
	return s.store.UpdateKeyWithProviderCredentials(ctx, ref, key, rotation)
}

// DeleteKey removes the credential only if it belongs to the supplied supplier.
func (s *SupplierPresetService) DeleteKey(ctx context.Context, ref SupplierKeyReference) error {
	if err := ref.validate(); err != nil {
		return err
	}
	return s.store.DeleteKey(ctx, ref)
}

// withSupplierKey builds a provider input using the scoped key's connection.
// Callers supply a creation input with a key reference and the API Key platform
// shown in the draft. A platform mismatch rejects a stale or incompatible form.
// The returned input owns a separate credential map so preparing the provider
// cannot insert resolved secrets into an idempotency request or a sibling batch item.
//
// The supplier address is checked again before decrypting. The saved protocol
// becomes the explicit native set, and platforms with separate text endpoints
// receive the matching slot so execution uses the supplier address. OpenCode
// derives its protocol URL from the root using its own adapter rules.
func (s *SupplierPresetService) withSupplierKey(ctx context.Context, input *CreateProviderInput) (*CreateProviderInput, error) {
	if err := input.SupplierKey.validate(); err != nil {
		return nil, err
	}
	if input.Type != capability.ProviderTypeAPIKey {
		return nil, apperror.BadRequest("SUPPLIER_KEY_TYPE_MISMATCH", "Supplier keys require API Key authentication")
	}
	if s == nil || s.cipher == nil {
		return nil, errSupplierKeyCipher
	}
	key, baseURL, err := s.store.ReadKey(ctx, *input.SupplierKey)
	if err != nil {
		return nil, err
	}
	if input.Platform != key.Platform {
		return nil, apperror.BadRequest("SUPPLIER_KEY_PLATFORM_MISMATCH", "The provider platform must match the selected supplier key")
	}
	baseURL, err = ValidateOperatorBaseURL(baseURL, s.validateURL)
	if err != nil {
		return nil, apperror.BadRequest("SUPPLIER_KEY_BASE_URL_INVALID", "The supplier address is not allowed by the current URL policy")
	}
	apiKey, err := s.cipher.Decrypt(key.Ciphertext)
	if err != nil {
		return nil, apperror.InternalServer("SUPPLIER_KEY_DECRYPTION_FAILED", "Could not read the saved supplier key")
	}

	resolved := *input
	resolved.SupplierKey = nil
	resolved.Credentials = maps.Clone(input.Credentials)
	if resolved.Credentials == nil {
		resolved.Credentials = make(map[string]any)
	}
	// Replace all caller-provided connection fields together so a manual draft
	// cannot pair the saved secret with a stale address or alternate protocol.
	resolved.Credentials["api_key"] = apiKey
	resolved.Credentials["base_url"] = baseURL
	resolved.Credentials[UpstreamProtocolsKey] = []protocol.ProtocolID{key.Protocol}
	delete(resolved.Credentials, "api_protocol")
	delete(resolved.Credentials, "api_base_urls")
	applySupplierKeyEndpoint(&resolved, key.Protocol, baseURL)
	return &resolved, nil
}

// ResolveForModelPreview resolves one saved supplier key into an unsaved API Key provider record for discovery.
// The scoped key, current endpoint, platform, and native protocol are validated before its credentials reach model synchronization.
func (s *SupplierPresetService) ResolveForModelPreview(ctx context.Context, platform string, ref SupplierKeyReference) (*Record, error) {
	input, err := s.withSupplierKey(ctx, &CreateProviderInput{
		Platform:    platform,
		Type:        capability.ProviderTypeAPIKey,
		Credentials: make(map[string]any),
		SupplierKey: &ref,
	})
	if err != nil {
		return nil, err
	}
	return &Record{
		Platform:    input.Platform,
		Type:        input.Type,
		Credentials: input.Credentials,
	}, nil
}

// prepareKey validates supplier key metadata and encrypts a supplied secret.
// An omitted secret produces empty ciphertext for metadata-only edits. Invalid
// protocol and secret errors contain no submitted key material.
func (s *SupplierPresetService) prepareKey(input SupplierKeyInput) (StoredSupplierKey, error) {
	key := StoredSupplierKey{SupplierKey: SupplierKey{
		Name:     strings.TrimSpace(input.Name),
		Platform: strings.TrimSpace(input.Platform),
		Protocol: input.Protocol,
	}}
	if key.Name == "" || utf8.RuneCountInString(key.Name) > 100 {
		return StoredSupplierKey{}, apperror.BadRequest("SUPPLIER_KEY_INVALID", "Key name must contain between 1 and 100 characters")
	}
	if !slices.Contains(capability.NativeProtocolOptions(key.Platform, capability.ProviderTypeAPIKey, ""), key.Protocol) {
		return StoredSupplierKey{}, apperror.BadRequest("SUPPLIER_KEY_INVALID", "Choose a native API Key protocol supported by the platform")
	}
	if input.APIKey == nil {
		return key, nil
	}
	plaintext := strings.TrimSpace(*input.APIKey)
	if plaintext == "" || strings.ContainsAny(plaintext, "\r\n") {
		return StoredSupplierKey{}, apperror.BadRequest("SUPPLIER_KEY_INVALID", "Enter one nonempty API Key per row")
	}
	if s.cipher == nil {
		return StoredSupplierKey{}, errSupplierKeyCipher
	}
	ciphertext, err := s.cipher.Encrypt(plaintext)
	if err != nil || ciphertext == "" {
		return StoredSupplierKey{}, apperror.InternalServer("SUPPLIER_KEY_ENCRYPTION_FAILED", "Could not encrypt the supplier key")
	}
	key.Ciphertext = ciphertext
	return key, nil
}

// validate rejects incomplete or nonpositive supplier and key identifiers.
func (ref SupplierKeyReference) validate() error {
	if ref.SupplierID <= 0 || ref.KeyID <= 0 {
		return apperror.BadRequest("SUPPLIER_KEY_INVALID", "Supplier and key IDs must be positive")
	}
	return nil
}

// applySupplierKeyEndpoint maps the shared endpoint to the selected provider's
// configuration. Kimi, Zhipu, and DeepSeek use dedicated text slots, while Gemini
// selects its source from the host and clears official tiers on relay addresses.
func applySupplierKeyEndpoint(input *CreateProviderInput, protocolID protocol.ProtocolID, baseURL string) {
	value := Record{Platform: input.Platform, Type: input.Type, Credentials: input.Credentials}
	if value.HasProtocolEndpointDefaults() {
		var slot string
		switch protocolID {
		case protocol.ProtocolAnthropicMessages:
			slot = APIProtocolAnthropic
		case protocol.ProtocolOpenAIChatCompletions:
			slot = APIProtocolChatCompletions
		case protocol.ProtocolOpenAIResponses:
			slot = APIProtocolResponses
		}
		// Without the native slot, unified Messages and Responses lookup can
		// fall back to an official host even though the supplier sets base_url.
		if slot != "" {
			input.Credentials["api_base_urls"] = map[string]any{slot: baseURL}
		}
	}
	if input.Platform == capability.PlatformGemini {
		input.Credentials[GeminiProviderTypeCredentialKey] = GeminiProviderTypeThirdParty
		if !value.HasGeminiThirdPartyBaseURL() {
			input.Credentials[GeminiProviderTypeCredentialKey] = "official"
			return
		}
		delete(input.Credentials, "tier_id")
	}
}
