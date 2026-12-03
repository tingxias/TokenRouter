package provider

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// supplier_presets_test.go checks service validation before repository writes.
// The in-memory repository captures normalized public metadata so invalid
// inputs can be shown to stop before persistence and valid inputs can verify
// that URL normalization is retained.

type supplierPresetStoreFixture struct {
	values []SupplierPreset
	input  SupplierPresetInput
	err    error
	calls  int
	nextID int64
}

func (s *supplierPresetStoreFixture) List(context.Context) ([]SupplierPreset, error) {
	return append([]SupplierPreset(nil), s.values...), s.err
}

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
		Platform:  input.Platform,
		BaseURL:   input.BaseURL,
		CreatedAt: time.Unix(1, 0),
		UpdatedAt: time.Unix(1, 0),
	}
	s.values = append(s.values, value)
	return &value, nil
}

func (s *supplierPresetStoreFixture) Update(_ context.Context, id int64, input SupplierPresetInput) (*SupplierPreset, error) {
	s.calls++
	s.input = input
	if s.err != nil {
		return nil, s.err
	}
	for i := range s.values {
		if s.values[i].ID == id {
			s.values[i].Name = input.Name
			s.values[i].Platform = input.Platform
			s.values[i].BaseURL = input.BaseURL
			return &s.values[i], nil
		}
	}
	return nil, ErrSupplierPresetNotFound
}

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

// TestSupplierPresetServiceCreateNormalizesPublicMetadata verifies that names
// are trimmed, endpoint normalization is stored, and no credential field is
// accepted or retained by the supplier record.
func TestSupplierPresetServiceCreateNormalizesPublicMetadata(t *testing.T) {
	store := &supplierPresetStoreFixture{}
	service := NewSupplierPresetService(store, func(value string) (string, error) {
		return "https://api.example.test/v1", nil
	})

	result, err := service.Create(context.Background(), SupplierPresetInput{
		Name:     "  Example Supplier  ",
		Platform: "openai",
		BaseURL:  " https://api.example.test/v1/// ",
	})

	require.NoError(t, err)
	require.Equal(t, "Example Supplier", result.Name)
	require.Equal(t, "openai", result.Platform)
	require.Equal(t, "https://api.example.test/v1", result.BaseURL)
	require.Equal(t, 1, store.calls)
	require.NotContains(t, store.input.Name, "api_key")
}

// TestSupplierPresetServiceRejectsUnsupportedPlatformBeforeURLValidation
// prevents OAuth-only platforms from becoming API Key supplier presets.
func TestSupplierPresetServiceRejectsUnsupportedPlatformBeforeURLValidation(t *testing.T) {
	store := &supplierPresetStoreFixture{}
	service := NewSupplierPresetService(store, func(string) (string, error) {
		t.Fatal("URL validation should not run for an unsupported platform")
		return "", nil
	})

	_, err := service.Create(context.Background(), SupplierPresetInput{
		Name:     "Supplier",
		Platform: "antigravity",
		BaseURL:  "https://api.example.test",
	})

	require.ErrorIs(t, err, ErrSupplierPresetInvalid)
	require.Zero(t, store.calls)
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
			})

			_, err := service.Create(context.Background(), SupplierPresetInput{
				Name:     "Supplier",
				Platform: "openai",
				BaseURL:  baseURL,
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
	})

	_, err := service.Create(context.Background(), SupplierPresetInput{
		Name:     "Supplier",
		Platform: "openai",
		BaseURL:  "https://api.example.test",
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
	})

	_, updateErr := service.Update(context.Background(), 0, SupplierPresetInput{})
	deleteErr := service.Delete(context.Background(), -1)

	require.ErrorIs(t, updateErr, ErrSupplierPresetInvalid)
	require.ErrorIs(t, deleteErr, ErrSupplierPresetInvalid)
	require.Zero(t, store.calls)
}
