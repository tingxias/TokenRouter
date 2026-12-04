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
	SupplierPresetStore                     // Unused single-key mutation methods.
	values              []SupplierPreset    // Stored suppliers by identity.
	input               SupplierPresetInput // Last supplier write input.
	keys                []StoredSupplierKey // Last encrypted key batch.
	keyOwner            int64               // Owner of fixture keys.
	err                 error               // Injected supplier write error.
	calls               int                 // Supplier write attempt count.
	nextID              int64               // Last assigned supplier ID.
}

// supplierKeyCipherFixture supplies reversible test values without production encryption.
type supplierKeyCipherFixture struct{}

// List returns the fixture's current supplier values for assertions.
func (s *supplierPresetStoreFixture) List(context.Context) ([]SupplierPreset, error) {
	return append([]SupplierPreset(nil), s.values...), s.err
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
	return values, nil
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
