package anthropic

import (
	"context"
	"errors"
	"net/http"
	"testing"

	protocolanthropic "github.com/TokenFlux/TokenRouter/internal/protocol/anthropic"
)

// request_builder_scenario_test.go exercises request.go, request_passthrough.go,
// and count_tokens_request.go. It verifies group policy checks against headers
// after provider overrides and filtering across Messages and counting requests.

// TestRequestBuildersCheckAppliedProviderBeta ensures group policy validation
// evaluates the beta header after provider overrides in each supported builder.
// It covers both passthrough and ordinary construction for Messages and counting.
func TestRequestBuildersCheckAppliedProviderBeta(t *testing.T) {
	blockedBeta := protocolanthropic.BetaContext1M
	safeBeta := "interleaved-thinking-2025-05-14"
	errBlockedBeta := errors.New("provider beta is blocked")

	tests := []struct {
		name  string
		build func(context.Context, []byte, RequestOptions) error
	}{
		{
			name: "messages",
			build: func(ctx context.Context, body []byte, options RequestOptions) error {
				_, _, err := BuildRequest(ctx, body, "token", "apikey", "claude-opus-4-6", false, false, options)
				return err
			},
		},
		{
			name: "messages passthrough",
			build: func(ctx context.Context, body []byte, options RequestOptions) error {
				_, _, err := BuildRequestPassthrough(ctx, body, "token", options)
				return err
			},
		},
		{
			name: "count tokens",
			build: func(ctx context.Context, body []byte, options RequestOptions) error {
				_, _, err := BuildCountTokensRequest(ctx, body, "token", "apikey", "claude-opus-4-6", false, options)
				return err
			},
		},
		{
			name: "count tokens passthrough",
			build: func(ctx context.Context, body []byte, options RequestOptions) error {
				_, err := BuildCountTokensRequestPassthrough(ctx, body, "token", options)
				return err
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			options := RequestOptions{
				URL: func() (string, error) {
					return "https://provider.example/v1/messages", nil
				},
				FastMode: func(_ context.Context, body []byte, headers http.Header) ([]byte, http.Header, error) {
					return body, headers, nil
				},
				FilterSet: func(context.Context) map[string]struct{} {
					return nil
				},
				OriginalPolicy: func(context.Context, string, string) (map[string]struct{}, error) {
					return nil, nil
				},
				BetaOverride: func() (string, bool) {
					return safeBeta, true
				},
				CheckFinalBeta: func(_ context.Context, betaHeader string) error {
					if ContainsBetaToken(betaHeader, blockedBeta) {
						return errBlockedBeta
					}
					return nil
				},
				ApplyOverrides: func(headers http.Header) {
					SetHeaderRaw(headers, "anthropic-beta", blockedBeta)
				},
			}

			err := test.build(context.Background(), []byte(`{"model":"claude-opus-4-6","max_tokens":32,"messages":[{"role":"user","content":"hi"}]}`), options)
			if !errors.Is(err, errBlockedBeta) {
				t.Fatalf("expected final provider beta to be blocked, got %v", err)
			}
		})
	}
}
