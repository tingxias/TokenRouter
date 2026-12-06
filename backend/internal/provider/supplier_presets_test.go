package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/pkg/apperror"
	"github.com/TokenFlux/TokenRouter/internal/routing/capability"
)

// supplier_presets_test.go checks validation and server-side key resolution.
// The fixture records normalized supplier metadata and encrypted key writes,
// and provider creation uses its real configuration builder over a capture
// store. Tests exercise protocol and address selection without an upstream call.

// supplierPresetStoreFixture captures normalized writes and serves a scoped key snapshot.
type supplierPresetStoreFixture struct {
	SupplierPresetStore                             // Unused single-key mutation methods.
	values              []SupplierPreset            // Stored suppliers by identity.
	input               SupplierPresetInput         // Last supplier write input.
	keys                []StoredSupplierKey         // Last encrypted key batch.
	usageCandidates     []SupplierKeyUsageCandidate // Encrypted keys available for usage inspection.
	usageLookups        []SupplierKeyUsageLookup    // Decrypted identities requested by the service.
	usageResults        []SupplierKeyUsage          // Provider names returned for requested keys.
	endpointProviders   []*Record                   // Existing records available to endpoint updates.
	keyOwner            int64                       // Owner of fixture keys.
	err                 error                       // Injected supplier write error.
	calls               int                         // Supplier write attempt count.
	nextID              int64                       // Last assigned supplier ID.
}

// supplierKeyCipherFixture supplies reversible test values without production encryption.
type supplierKeyCipherFixture struct{}

// List returns the fixture's current supplier values for assertions.
func (s *supplierPresetStoreFixture) List(context.Context) ([]SupplierPreset, error) {
	return append([]SupplierPreset(nil), s.values...), s.err
}

// ListKeyUsageCandidates returns encrypted fixture keys for service-level usage matching.
func (s *supplierPresetStoreFixture) ListKeyUsageCandidates(context.Context) ([]SupplierKeyUsageCandidate, error) {
	return s.usageCandidates, s.err
}

// ListProviderKeyUsage captures decrypted lookups and returns their fixture provider matches.
func (s *supplierPresetStoreFixture) ListProviderKeyUsage(_ context.Context, lookups []SupplierKeyUsageLookup) ([]SupplierKeyUsage, error) {
	s.usageLookups = append([]SupplierKeyUsageLookup(nil), lookups...)
	return s.usageResults, s.err
}

// Get returns fixture metadata for one supplier and preserves its key choices.
func (s *supplierPresetStoreFixture) Get(_ context.Context, id int64) (*SupplierPreset, error) {
	if s.err != nil {
		return nil, s.err
	}
	for i := range s.values {
		if s.values[i].ID == id {
			return &s.values[i], nil
		}
	}
	return nil, ErrSupplierPresetNotFound
}

// Create records an attempt and assigns an ID when no failure was injected.
func (s *supplierPresetStoreFixture) Create(_ context.Context, input SupplierPresetInput) (*SupplierPreset, error) {
	s.calls++
	s.input = input
	if s.err != nil {
		return nil, s.err
	}
	s.nextID++
	value := SupplierPreset{
		ID:        s.nextID,
		Name:      input.Name,
		BaseURL:   input.BaseURL,
		CreatedAt: time.Unix(1, 0),
		UpdatedAt: time.Unix(1, 0),
	}
	s.values = append(s.values, value)
	return &value, nil
}

// Update records its input and replaces metadata for a matching ID.
func (s *supplierPresetStoreFixture) Update(_ context.Context, id int64, input SupplierPresetInput) (*SupplierPreset, error) {
	s.calls++
	s.input = input
	if s.err != nil {
		return nil, s.err
	}
	for i := range s.values {
		if s.values[i].ID == id {
			s.values[i].Name = input.Name
			s.values[i].BaseURL = input.BaseURL
			return &s.values[i], nil
		}
	}
	return nil, ErrSupplierPresetNotFound
}

// UpdateWithProviderEndpoints simulates repository propagation for provider-creation tests.
// It verifies the supplier's previous address before mutating fixture providers, then matches API keys and root URLs.
// Matching platform, key, root address, and protocol slots change together while custom endpoint overrides remain intact.
// Injected storage failures return before either provider credentials or supplier metadata change.
// After propagation, the fixture records supplier metadata through its ordinary Update method.
func (s *supplierPresetStoreFixture) UpdateWithProviderEndpoints(ctx context.Context, current SupplierPreset, input SupplierPresetInput, keys []SupplierEndpointKey) (*SupplierPreset, error) {
	if s.err != nil {
		s.calls++
		s.input = input
		return nil, s.err
	}
	supplier, err := s.Get(ctx, current.ID)
	if err != nil {
		return nil, err
	}
	if supplier.BaseURL != current.BaseURL {
		return nil, ErrSupplierPresetChanged
	}

	matchingKeys := make(map[SupplierEndpointKey]struct{}, len(keys))
	for _, key := range keys {
		matchingKeys[key] = struct{}{}
	}
	for _, existing := range s.endpointProviders {
		if existing.GetCredential("base_url") != current.BaseURL {
			continue
		}
		key := SupplierEndpointKey{Platform: existing.Platform, APIKey: existing.GetCredential("api_key")}
		if _, ok := matchingKeys[key]; !ok {
			continue
		}
		existing.Credentials["base_url"] = input.BaseURL
		if slots, ok := existing.Credentials["api_base_urls"].(map[string]any); ok {
			for slot, endpoint := range slots {
				if endpoint == current.BaseURL {
					slots[slot] = input.BaseURL
				}
			}
		}
	}
	return s.Update(ctx, current.ID, input)
}

// Delete records the attempt and removes a matching fixture supplier.
func (s *supplierPresetStoreFixture) Delete(_ context.Context, id int64) error {
	s.calls++
	if s.err != nil {
		return s.err
	}
	for i := range s.values {
		if s.values[i].ID == id {
			s.values = append(s.values[:i], s.values[i+1:]...)
			return nil
		}
	}
	return ErrSupplierPresetNotFound
}

// AddKeys captures the encrypted batch and returns its assigned display metadata.
func (s *supplierPresetStoreFixture) AddKeys(_ context.Context, supplierID int64, keys []StoredSupplierKey) ([]SupplierKey, error) {
	s.keyOwner = supplierID
	s.keys = keys
	values := make([]SupplierKey, 0, len(keys))
	for i := range keys {
		keys[i].ID = int64(i + 1)
		values = append(values, keys[i].SupplierKey)
	}
	for i := range s.values {
		if s.values[i].ID == supplierID {
			s.values[i].Keys = append(s.values[i].Keys, values...)
			break
		}
	}
	return values, nil
}

// UpdateKey replaces key metadata while preserving ciphertext for metadata-only edits.
func (s *supplierPresetStoreFixture) UpdateKey(_ context.Context, ref SupplierKeyReference, key StoredSupplierKey) (*SupplierKey, error) {
	if s.err != nil {
		return nil, s.err
	}
	if ref.SupplierID != s.keyOwner || ref.KeyID <= 0 || ref.KeyID > int64(len(s.keys)) {
		return nil, ErrSupplierKeyNotFound
	}
	index := ref.KeyID - 1
	if key.Ciphertext == "" {
		key.Ciphertext = s.keys[index].Ciphertext
	}
	key.ID = ref.KeyID
	s.keys[index] = key
	return &key.SupplierKey, nil
}

// UpdateKeyWithProviderCredentials simulates one atomic rotation over fixture rows.
func (s *supplierPresetStoreFixture) UpdateKeyWithProviderCredentials(
	ctx context.Context,
	ref SupplierKeyReference,
	key StoredSupplierKey,
	rotation SupplierKeyRotation,
) (*SupplierKey, error) {
	if ref.SupplierID != s.keyOwner || ref.KeyID <= 0 || ref.KeyID > int64(len(s.keys)) {
		return nil, ErrSupplierKeyNotFound
	}
	index := ref.KeyID - 1
	current := s.keys[index]
	if !current.MatchesPersistedSnapshot(rotation.CurrentKey) || rotation.CurrentBaseURL != "https://relay.example.test/v1" {
		return nil, ErrSupplierKeyChanged
	}
	if rotation.Previous.APIKey != rotation.ReplacementAPIKey {
		for _, existing := range s.endpointProviders {
			if existing.Type != ProviderTypeAPIKey ||
				existing.Platform != rotation.Previous.Platform ||
				existing.GetCredential("base_url") != rotation.CurrentBaseURL ||
				existing.GetCredential("api_key") != rotation.Previous.APIKey {
				continue
			}
			existing.Credentials["api_key"] = rotation.ReplacementAPIKey
		}
	}
	key.ID = ref.KeyID
	s.keys[index] = key
	return &key.SupplierKey, nil
}

// ReadKey returns a fixture key only under its assigned supplier and uses the
// same fixed address for all keys under that owner. A mismatched pair returns
// the same error as a missing key.
func (s *supplierPresetStoreFixture) ReadKey(_ context.Context, ref SupplierKeyReference) (StoredSupplierKey, string, error) {
	if ref.SupplierID == s.keyOwner && ref.KeyID > 0 && ref.KeyID <= int64(len(s.keys)) {
		return s.keys[ref.KeyID-1], "https://relay.example.test/v1", nil
	}
	return StoredSupplierKey{}, "", ErrSupplierKeyNotFound
}

// Encrypt returns a distinguishable storage value for a test credential.
func (supplierKeyCipherFixture) Encrypt(plaintext string) (string, error) {
	return base64.StdEncoding.EncodeToString([]byte(plaintext)), nil
}

// Decrypt recovers the fixture credential from its captured storage value.
func (supplierKeyCipherFixture) Decrypt(encoded string) (string, error) {
	plaintext, err := base64.StdEncoding.DecodeString(encoded)
	return string(plaintext), err
}

// TestSupplierPresetServiceListShowsMatchingProviders verifies that decrypted key identities receive matching provider names.
// It checks known-unused and unreadable states separately, then confirms serialized supplier data contains no credential values.
func TestSupplierPresetServiceListShowsMatchingProviders(t *testing.T) {
	const (
		baseURL      = "https://relay.example.test/v1"
		usedAPIKey   = "test-used-key"
		unusedAPIKey = "unmatched-key"
	)
	usedCiphertext, err := (supplierKeyCipherFixture{}).Encrypt(usedAPIKey)
	require.NoError(t, err)
	unusedCiphertext, err := (supplierKeyCipherFixture{}).Encrypt(unusedAPIKey)
	require.NoError(t, err)

	usedReference := SupplierKeyReference{SupplierID: 4, KeyID: 41}
	unusedReference := SupplierKeyReference{SupplierID: 4, KeyID: 42}
	unreadableReference := SupplierKeyReference{SupplierID: 4, KeyID: 43}
	store := &supplierPresetStoreFixture{
		values: []SupplierPreset{{
			ID:      4,
			Name:    "Relay",
			BaseURL: baseURL,
			Keys: []SupplierKey{
				{ID: usedReference.KeyID, Name: "Used", Platform: PlatformOpenAI},
				{ID: unusedReference.KeyID, Name: "Unused", Platform: PlatformAnthropic},
				{ID: unreadableReference.KeyID, Name: "Unreadable", Platform: PlatformOpenAI},
			},
		}},
		usageCandidates: []SupplierKeyUsageCandidate{
			{SupplierID: usedReference.SupplierID, BaseURL: baseURL, Key: StoredSupplierKey{SupplierKey: storeKey(usedReference.KeyID, PlatformOpenAI), Ciphertext: usedCiphertext}},
			{SupplierID: unusedReference.SupplierID, BaseURL: baseURL, Key: StoredSupplierKey{SupplierKey: storeKey(unusedReference.KeyID, PlatformAnthropic), Ciphertext: unusedCiphertext}},
			{SupplierID: unreadableReference.SupplierID, BaseURL: baseURL, Key: StoredSupplierKey{SupplierKey: storeKey(unreadableReference.KeyID, PlatformOpenAI), Ciphertext: "unreadable"}},
		},
		usageResults: []SupplierKeyUsage{
			{
				Reference: usedReference,
				Providers: []SupplierKeyProvider{
					{ID: 71, Name: "Codex Primary"},
					{ID: 72, Name: "Codex Backup"},
				},
			},
			{Reference: unusedReference},
		},
	}
	service := NewSupplierPresetService(store, nil, supplierKeyCipherFixture{})

	values, err := service.List(t.Context())
	require.NoError(t, err)
	require.Len(t, store.usageLookups, 2)
	require.Equal(t, []SupplierKeyUsageLookup{
		{Reference: usedReference, BaseURL: baseURL, Platform: PlatformOpenAI, APIKey: usedAPIKey},
		{Reference: unusedReference, BaseURL: baseURL, Platform: PlatformAnthropic, APIKey: unusedAPIKey},
	}, store.usageLookups)
	require.Equal(t, []SupplierKeyProvider{
		{ID: 71, Name: "Codex Primary"},
		{ID: 72, Name: "Codex Backup"},
	}, values[0].Keys[0].Providers)
	require.NotNil(t, values[0].Keys[1].Providers)
	require.Empty(t, values[0].Keys[1].Providers)
	require.Nil(t, values[0].Keys[2].Providers)

	encoded, err := json.Marshal(values)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), `"api_key"`)
	require.NotContains(t, string(encoded), `"ciphertext"`)
	require.Contains(t, string(encoded), `"providers":[]`)
	require.Contains(t, string(encoded), `"providers":null`)
	require.Contains(t, string(encoded), "Codex Primary")
	require.Contains(t, string(encoded), "Codex Backup")
}

// storeKey builds key metadata for candidates whose ciphertext remains separately protected.
func storeKey(id int64, platform string) SupplierKey {
	return SupplierKey{ID: id, Name: "fixture", Platform: platform}
}

// TestStoredSupplierKeyMatchesPersistedSnapshotIgnoresUsage verifies that derived provider names do not affect key rotation snapshot identity.
// A changed credential still invalidates the same snapshot, preserving concurrent-edit detection while list responses carry usage metadata.
func TestStoredSupplierKeyMatchesPersistedSnapshotIgnoresUsage(t *testing.T) {
	snapshot := StoredSupplierKey{
		SupplierKey: SupplierKey{
			ID:       41,
			Name:     "Primary",
			Platform: PlatformOpenAI,
			Protocol: "openai_responses",
		},
		Ciphertext: "current-ciphertext",
	}
	withUsage := snapshot
	withUsage.Providers = []SupplierKeyProvider{{ID: 71, Name: "Codex Primary"}}
	rotated := snapshot
	rotated.Ciphertext = "replacement-ciphertext"

	require.True(t, withUsage.MatchesPersistedSnapshot(snapshot))
	require.False(t, snapshot.MatchesPersistedSnapshot(rotated))
}

// TestSupplierPresetServiceCreateNormalizesPublicMetadata verifies that names
// are trimmed, endpoint normalization is stored, and no credential field is
// accepted or retained by the supplier record.
func TestSupplierPresetServiceCreateNormalizesPublicMetadata(t *testing.T) {
	store := &supplierPresetStoreFixture{}
	service := NewSupplierPresetService(store, func(string) (string, error) {
		return "https://api.example.test/v1", nil
	}, nil)

	result, err := service.Create(context.Background(), SupplierPresetInput{
		Name:    "  Example Supplier  ",
		BaseURL: " https://api.example.test/v1/// ",
	})

	require.NoError(t, err)
	require.Equal(t, "Example Supplier", result.Name)
	require.Equal(t, "https://api.example.test/v1", result.BaseURL)
	require.Equal(t, 1, store.calls)
}

// TestSupplierKeyBatchRejectsInvalidEntry supplies an invalid second key, then
// retries with a valid protocol but without a fixed encryption key. Neither
// failed request records the first row or any other credential.
func TestSupplierKeyBatchRejectsInvalidEntry(t *testing.T) {
	store := &supplierPresetStoreFixture{}
	secret := "fixture-value"
	inputs := []SupplierKeyInput{
		{Name: "valid", Platform: PlatformOpenAI, Protocol: capability.ProtocolOpenAIResponses, APIKey: &secret},
		{Name: "invalid", Platform: PlatformAntigravity, Protocol: capability.ProtocolGeminiGenerateContent, APIKey: &secret},
	}
	service := NewSupplierPresetService(store, nil, supplierKeyCipherFixture{})
	_, err := service.AddKeys(t.Context(), 1, inputs)
	require.Equal(t, "SUPPLIER_KEY_INVALID", apperror.Reason(err))
	require.Empty(t, store.keys)

	service = NewSupplierPresetService(store, nil, nil)
	_, err = service.AddKeys(t.Context(), 1, inputs[:1])
	require.ErrorIs(t, err, errSupplierKeyCipher)
	require.Empty(t, store.keys)
}

// TestSupplierPresetServiceUpdateKeyPropagatesRotation updates only providers
// that still use the supplier's old platform, API Key, and shared endpoint.
func TestSupplierPresetServiceUpdateKeyPropagatesRotation(t *testing.T) {
	const (
		supplierID = int64(7)
		keyID      = int64(1)
		baseURL    = "https://relay.example.test/v1"
		oldAPIKey  = "old-supplier-key"
		newAPIKey  = "rotated-supplier-key"
	)
	oldCiphertext, err := (supplierKeyCipherFixture{}).Encrypt(oldAPIKey)
	require.NoError(t, err)
	store := &supplierPresetStoreFixture{
		keyOwner: supplierID,
		keys: []StoredSupplierKey{{
			SupplierKey: SupplierKey{
				ID:       keyID,
				Name:     "primary",
				Platform: PlatformOpenAI,
				Protocol: capability.ProtocolOpenAIResponses,
			},
			Ciphertext: oldCiphertext,
		}},
		endpointProviders: []*Record{
			{
				ID:       9,
				Type:     ProviderTypeAPIKey,
				Platform: PlatformOpenAI,
				Credentials: map[string]any{
					"api_key":  oldAPIKey,
					"base_url": baseURL,
				},
			},
			{
				ID:       10,
				Type:     ProviderTypeAPIKey,
				Platform: PlatformOpenAI,
				Credentials: map[string]any{
					"api_key":  "manually-replaced-key",
					"base_url": baseURL,
				},
			},
			{
				ID:       11,
				Type:     ProviderTypeAPIKey,
				Platform: PlatformOpenAI,
				Credentials: map[string]any{
					"api_key":  oldAPIKey,
					"base_url": "https://custom.example.test/v1",
				},
			},
			{
				ID:       12,
				Type:     ProviderTypeAPIKey,
				Platform: PlatformAnthropic,
				Credentials: map[string]any{
					"api_key":  oldAPIKey,
					"base_url": baseURL,
				},
			},
		},
	}
	service := NewSupplierPresetService(store, nil, supplierKeyCipherFixture{})
	replacementAPIKey := newAPIKey

	result, err := service.UpdateKey(t.Context(), SupplierKeyReference{
		SupplierID: supplierID,
		KeyID:      keyID,
	}, SupplierKeyInput{
		Name:     "primary",
		Platform: PlatformOpenAI,
		Protocol: capability.ProtocolOpenAIResponses,
		APIKey:   &replacementAPIKey,
	})

	require.NoError(t, err)
	require.Equal(t, "primary", result.Name)
	require.Equal(t, newAPIKey, store.endpointProviders[0].GetCredential("api_key"))
	require.Equal(t, "manually-replaced-key", store.endpointProviders[1].GetCredential("api_key"))
	require.Equal(t, oldAPIKey, store.endpointProviders[2].GetCredential("api_key"))
	require.Equal(t, oldAPIKey, store.endpointProviders[3].GetCredential("api_key"))
	storedAPIKey, err := (supplierKeyCipherFixture{}).Decrypt(store.keys[0].Ciphertext)
	require.NoError(t, err)
	require.Equal(t, newAPIKey, storedAPIKey)
}

// TestSupplierPresetServiceRejectsURLCredentialsAndQuery prevents saved public
// endpoints from carrying embedded credentials or request-specific query data.
func TestSupplierPresetServiceRejectsURLCredentialsAndQuery(t *testing.T) {
	for _, baseURL := range []string{
		"https://user@api.example.test/v1",
		"https://api.example.test/v1?token=secret",
		"https://api.example.test/v1#fragment",
	} {
		t.Run(baseURL, func(t *testing.T) {
			store := &supplierPresetStoreFixture{}
			service := NewSupplierPresetService(store, func(value string) (string, error) {
				return value, nil
			}, nil)

			_, err := service.Create(context.Background(), SupplierPresetInput{
				Name:    "Supplier",
				BaseURL: baseURL,
			})

			require.ErrorIs(t, err, ErrSupplierPresetInvalid)
			require.Zero(t, store.calls)
		})
	}
}

// TestSupplierPresetServiceReturnsStoreConflict confirms uniqueness failures
// remain classifiable at the HTTP boundary.
func TestSupplierPresetServiceReturnsStoreConflict(t *testing.T) {
	store := &supplierPresetStoreFixture{err: ErrSupplierPresetConflict}
	service := NewSupplierPresetService(store, func(value string) (string, error) {
		return value, nil
	}, nil)

	_, err := service.Create(context.Background(), SupplierPresetInput{
		Name:    "Supplier",
		BaseURL: "https://api.example.test",
	})

	require.ErrorIs(t, err, ErrSupplierPresetConflict)
	require.Equal(t, 1, store.calls)
}

// TestSupplierPresetServiceRejectsNonpositiveMutationIDs keeps malformed
// update and delete requests out of persistence.
func TestSupplierPresetServiceRejectsNonpositiveMutationIDs(t *testing.T) {
	store := &supplierPresetStoreFixture{}
	service := NewSupplierPresetService(store, func(value string) (string, error) {
		return value, nil
	}, nil)

	_, updateErr := service.Update(context.Background(), 0, SupplierPresetInput{})
	deleteErr := service.Delete(context.Background(), -1)

	require.ErrorIs(t, updateErr, ErrSupplierPresetInvalid)
	require.ErrorIs(t, deleteErr, ErrSupplierPresetInvalid)
	require.Zero(t, store.calls)
}

// TestCreateProvidersFromNamedSupplierKeys saves three differently configured
// keys under one supplier. Each provider receives its own secret, protocol, and
// shared base, including the CN adapter's selected protocol slot. A key from a
// different supplier is rejected, and no write mutates the caller's credentials.
func TestCreateProvidersFromNamedSupplierKeys(t *testing.T) {
	const endpoint = "https://relay.example.test/v1"
	store := &supplierPresetStoreFixture{}
	service := NewSupplierPresetService(store, func(value string) (string, error) {
		return value, nil
	}, supplierKeyCipherFixture{})
	claude, codex, deepseek := "fixture-claude-value", "fixture-codex-value", "fixture-deepseek-value"
	inputs := []SupplierKeyInput{
		{Name: "Claude", Platform: PlatformAnthropic, Protocol: capability.ProtocolAnthropicMessages, APIKey: &claude},
		{Name: "Codex", Platform: PlatformOpenAI, Protocol: capability.ProtocolOpenAIResponses, APIKey: &codex},
		{Name: "DeepSeek", Platform: PlatformDeepseek, Protocol: capability.ProtocolAnthropicMessages, APIKey: &deepseek},
	}
	keys, err := service.AddKeys(t.Context(), 7, inputs)
	require.NoError(t, err)
	require.Len(t, keys, len(inputs))
	visible, err := json.Marshal(keys)
	require.NoError(t, err)
	require.NotContains(t, string(visible), "api_key")
	require.NotContains(t, string(visible), "ciphertext")
	for _, input := range inputs {
		require.NotContains(t, string(visible), *input.APIKey)
	}

	providers := &deprecatedCreateStore{}
	admin := NewAdmin(providers, AdminOptions{
		SupplierKeys: service,
		Creation:     CreationOptions{Now: time.Now, LoadLocation: time.LoadLocation},
		Credentials:  CreateCredentialHooks{Validate: func(context.Context, *Record) error { return nil }},
	})
	for i, key := range keys {
		t.Run(key.Name, func(t *testing.T) {
			secret := *inputs[i].APIKey
			require.NotContains(t, store.keys[i].Ciphertext, secret)
			manualCredential := "unused-input"
			credentials := map[string]any{
				"api_key":            manualCredential,
				"base_url":           "https://manual.example.test",
				"api_base_urls":      map[string]any{APIProtocolAnthropic: "https://manual.example.test"},
				UpstreamProtocolsKey: []string{string(capability.ProtocolOpenAIChatCompletions)},
			}
			provider, err := admin.CreateProvider(t.Context(), &CreateProviderInput{
				Name:        key.Name,
				Platform:    key.Platform,
				Type:        ProviderTypeAPIKey,
				Credentials: credentials,
				SupplierKey: &SupplierKeyReference{SupplierID: 7, KeyID: key.ID},
			})
			require.NoError(t, err)
			require.Same(t, provider, providers.createdProvider)
			require.Equal(t, secret, provider.GetCredential("api_key"))
			require.Equal(t, []capability.ProtocolID{key.Protocol}, provider.UpstreamProtocols())
			target := ProtocolTarget{Record: provider, Protocol: key.Protocol}
			require.Equal(t, endpoint, target.BaseURL())
			require.Equal(t, manualCredential, credentials["api_key"])
		})
	}

	lastCreated := providers.createdProvider
	rejected := &CreateProviderInput{
		Name:        "wrong supplier",
		Platform:    PlatformAnthropic,
		Type:        ProviderTypeAPIKey,
		SupplierKey: &SupplierKeyReference{SupplierID: 8, KeyID: keys[0].ID},
	}
	_, err = admin.CreateProvider(t.Context(), rejected)
	require.ErrorIs(t, err, ErrSupplierKeyNotFound)
	rejected.SupplierKey.SupplierID = 7
	rejected.Platform = PlatformOpenAI
	_, err = admin.CreateProvider(t.Context(), rejected)
	require.Equal(t, "SUPPLIER_KEY_PLATFORM_MISMATCH", apperror.Reason(err))
	service.validateURL = func(string) (string, error) { return "", context.Canceled }
	rejected.Platform = PlatformAnthropic
	_, err = admin.CreateProvider(t.Context(), rejected)
	require.Equal(t, "SUPPLIER_KEY_BASE_URL_INVALID", apperror.Reason(err))
	require.Same(t, lastCreated, providers.createdProvider)
}

// TestSupplierPresetServiceResolveForModelPreview reuses the stored key resolver without persisting a provider.
// It verifies that preview receives the current endpoint, decrypted secret, and selected native protocol.
func TestSupplierPresetServiceResolveForModelPreview(t *testing.T) {
	const secret = "fixture-preview-secret"
	store := &supplierPresetStoreFixture{
		keyOwner: 7,
		keys: []StoredSupplierKey{{
			SupplierKey: SupplierKey{
				ID:       1,
				Name:     "Codex",
				Platform: PlatformOpenAI,
				Protocol: capability.ProtocolOpenAIResponses,
			},
			Ciphertext: base64.StdEncoding.EncodeToString([]byte(secret)),
		}},
	}
	service := NewSupplierPresetService(store, func(value string) (string, error) {
		return value, nil
	}, supplierKeyCipherFixture{})

	record, err := service.ResolveForModelPreview(t.Context(), PlatformOpenAI, SupplierKeyReference{
		SupplierID: 7,
		KeyID:      1,
	})

	require.NoError(t, err)
	require.Zero(t, record.ID)
	require.Equal(t, ProviderTypeAPIKey, record.Type)
	require.Equal(t, PlatformOpenAI, record.Platform)
	require.Equal(t, secret, record.GetCredential("api_key"))
	require.Equal(t, "https://relay.example.test/v1", record.GetCredential("base_url"))
	require.Equal(t, []capability.ProtocolID{capability.ProtocolOpenAIResponses}, record.UpstreamProtocols())
	require.Zero(t, store.calls)
}

// TestSupplierPresetServiceUpdatePropagatesEndpoint verifies that providers created from named supplier keys follow later address edits.
// It exercises provider creation and supplier maintenance together, including protocol-specific endpoint copies and unrelated credentials.
func TestSupplierPresetServiceUpdatePropagatesEndpoint(t *testing.T) {
	const originalBaseURL = "https://relay.example.test/v1"
	const updatedBaseURL = "https://updated-relay.example.test/v1"

	store := &supplierPresetStoreFixture{}
	service := NewSupplierPresetService(store, func(value string) (string, error) {
		return value, nil
	}, supplierKeyCipherFixture{})

	supplier, err := service.Create(t.Context(), SupplierPresetInput{
		Name:    "Relay",
		BaseURL: originalBaseURL,
	})
	require.NoError(t, err)

	apiKey := "fixture-key"
	kimiAPIKey := "kimi-api-key"
	keys, err := service.AddKeys(t.Context(), supplier.ID, []SupplierKeyInput{
		{
			Name:     "Codex",
			Platform: PlatformOpenAI,
			Protocol: capability.ProtocolOpenAIResponses,
			APIKey:   &apiKey,
		},
		{
			Name:     "Kimi",
			Platform: PlatformKimi,
			Protocol: capability.ProtocolAnthropicMessages,
			APIKey:   &kimiAPIKey,
		},
	})
	require.NoError(t, err)

	providers := &deprecatedCreateStore{}
	admin := NewAdmin(providers, AdminOptions{
		SupplierKeys: service,
		Creation:     CreationOptions{Now: time.Now, LoadLocation: time.LoadLocation},
		Credentials: CreateCredentialHooks{
			Validate: func(context.Context, *Record) error { return nil },
		},
	})
	existingProvider, err := admin.CreateProvider(t.Context(), &CreateProviderInput{
		Name:     "Codex",
		Platform: PlatformOpenAI,
		Type:     ProviderTypeAPIKey,
		SupplierKey: &SupplierKeyReference{
			SupplierID: supplier.ID,
			KeyID:      keys[0].ID,
		},
	})
	require.NoError(t, err)
	require.Equal(t, originalBaseURL, existingProvider.GetCredential("base_url"))
	store.endpointProviders = append(store.endpointProviders, existingProvider)

	existingKimiProvider, err := admin.CreateProvider(t.Context(), &CreateProviderInput{
		Name:     "Kimi",
		Platform: PlatformKimi,
		Type:     ProviderTypeAPIKey,
		SupplierKey: &SupplierKeyReference{
			SupplierID: supplier.ID,
			KeyID:      keys[1].ID,
		},
	})
	require.NoError(t, err)
	require.Equal(t, originalBaseURL, existingKimiProvider.GetCredential("base_url"))
	kimiEndpoints, ok := existingKimiProvider.Credentials["api_base_urls"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, originalBaseURL, kimiEndpoints[APIProtocolAnthropic])
	kimiEndpoints[APIProtocolResponses] = "https://custom-relay.example.test/v1"
	store.endpointProviders = append(store.endpointProviders, existingKimiProvider)
	store.endpointProviders = append(store.endpointProviders, &Record{
		Platform: PlatformOpenAI,
		Type:     ProviderTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "unrelated-api-key",
			"base_url": originalBaseURL,
			"api_base_urls": map[string]any{
				APIProtocolAnthropic: originalBaseURL,
			},
		},
	})
	store.endpointProviders = append(store.endpointProviders, &Record{
		Platform: PlatformKimi,
		Type:     ProviderTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  apiKey,
			"base_url": originalBaseURL,
		},
	})

	_, err = service.Update(t.Context(), supplier.ID, SupplierPresetInput{
		Name:    supplier.Name,
		BaseURL: updatedBaseURL,
	})
	require.NoError(t, err)
	require.Equal(t, updatedBaseURL, existingProvider.GetCredential("base_url"))
	require.Equal(t, updatedBaseURL, existingKimiProvider.GetCredential("base_url"))
	updatedKimiEndpoints, ok := existingKimiProvider.Credentials["api_base_urls"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, updatedBaseURL, updatedKimiEndpoints[APIProtocolAnthropic])
	require.Equal(t, "https://custom-relay.example.test/v1", updatedKimiEndpoints[APIProtocolResponses])
	require.Equal(t, originalBaseURL, store.endpointProviders[2].GetCredential("base_url"))
	unrelatedEndpoints, ok := store.endpointProviders[2].Credentials["api_base_urls"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, originalBaseURL, unrelatedEndpoints[APIProtocolAnthropic])
	require.Equal(t, originalBaseURL, store.endpointProviders[3].GetCredential("base_url"))
}
