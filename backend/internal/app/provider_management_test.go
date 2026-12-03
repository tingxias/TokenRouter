package app

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/egress"
	"github.com/TokenFlux/TokenRouter/internal/provider"
)

// provider_management_test.go verifies API Key endpoint policy enforcement at
// provider creation, including protocol-slot URLs, normalized values, and the
// unchanged OAuth path.

// TestProviderBaseURLValidatorNormalizesAndRejectsAPIKeyEndpoints confirms
// custom API Key endpoints use the current operator URL policy before storage.
func TestProviderBaseURLValidatorNormalizesAndRejectsAPIKeyEndpoints(t *testing.T) {
	validate := providerBaseURLValidator(egress.OperatorURLPolicy{AllowInsecureHTTP: true}.Validate)
	record := &provider.Record{
		Type: provider.ProviderTypeAPIKey,
		Credentials: map[string]any{
			"base_url": " https://api.example.test/v1/ ",
			"api_base_urls": map[string]any{
				"responses": "https://responses.example.test/v1/",
			},
		},
	}

	require.NoError(t, validate(record))
	require.Equal(t, "https://api.example.test/v1", record.Credentials["base_url"])
	require.Equal(t, map[string]any{
		"responses": "https://responses.example.test/v1",
	}, record.Credentials["api_base_urls"])

	record.Credentials["base_url"] = "https://user@api.example.test/v1"
	err := validate(record)
	require.Error(t, err)
	require.Contains(t, err.Error(), "base_url")

	oauth := &provider.Record{Type: provider.ProviderTypeOAuth, Credentials: map[string]any{"base_url": "not a URL"}}
	require.NoError(t, validate(oauth))
}
