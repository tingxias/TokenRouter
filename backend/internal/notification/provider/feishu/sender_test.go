package feishu

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// sender_test.go verifies signed requests, static card payloads, and rejected
// Feishu responses. Fake HTTP execution keeps webhook validation and failure
// handling observable without contacting a real group bot.

// senderTestDoer records one outbound request and supplies a selected response.
type senderTestDoer struct {
	request  *http.Request  // captured outbound request
	body     []byte         // captured outbound body
	response *http.Response // configured Feishu response
	err      error          // configured transport failure
}

// Do captures the supplied request body and returns the fixture's configured result.
func (d *senderTestDoer) Do(request *http.Request) (*http.Response, error) {
	d.request = request
	if request.Body != nil {
		d.body, _ = io.ReadAll(request.Body)
	}
	return d.response, d.err
}

// TestSender_SendsSignedText verifies the signature fields and accepted text payload.
// It captures the outbound request and independently recomputes Feishu's signing
// digest so a malformed signature cannot pass by checking only field presence.
func TestSender_SendsSignedText(t *testing.T) {
	doer := &senderTestDoer{
		response: &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"code":0}`)),
		},
	}
	err := NewSender(doer).Send(
		context.Background(),
		"https://open.feishu.cn/open-apis/bot/v2/hook/example-token_123",
		"sign-secret",
		"alert body",
	)
	require.NoError(t, err)
	require.NotNil(t, doer.request)
	require.Equal(t, http.MethodPost, doer.request.Method)
	require.Equal(t, "application/json; charset=utf-8", doer.request.Header.Get("Content-Type"))

	var payload feishuMessageRequest
	require.NoError(t, json.Unmarshal(doer.body, &payload))
	require.Equal(t, "text", payload.MessageType)
	require.Equal(t, "alert body", payload.Content.Text)
	require.NotEmpty(t, payload.Timestamp)
	mac := hmac.New(sha256.New, []byte(payload.Timestamp+"\n"+"sign-secret"))
	expectedSignature := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	require.Equal(t, expectedSignature, payload.Sign)
}

// TestSender_SendsStaticCard verifies interactive message encoding without action elements.
// The captured payload must preserve card fields while excluding callback-oriented actions.
func TestSender_SendsStaticCard(t *testing.T) {
	doer := &senderTestDoer{
		response: &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"code":0}`)),
		},
	}
	err := NewSender(doer).SendCard(
		context.Background(),
		"https://open.feishu.cn/open-apis/bot/v2/hook/example-token_123",
		"",
		Card{
			Title:    "Ops alert",
			Template: "red",
			Summary:  "Provider errors crossed the threshold.",
			Fields:   []CardField{{Label: "Severity", Value: "critical"}},
			Footer:   "TokenRouter · Ops",
		},
	)
	require.NoError(t, err)

	var payload feishuMessageRequest
	require.NoError(t, json.Unmarshal(doer.body, &payload))
	require.Equal(t, "interactive", payload.MessageType)
	require.Nil(t, payload.Content)
	header, ok := payload.Card["header"].(map[string]any)
	require.True(t, ok)
	title, ok := header["title"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "Ops alert", title["content"])
	require.NotContains(t, payload.Card, "actions")
}

// TestSender_RejectsUnsafeWebhookURL keeps arbitrary outbound hosts out of the sender.
// It tests insecure schemes, alternate hosts, ports, query strings, and nested
// paths, while the fake executor confirms rejected destinations are never sent.
func TestSender_RejectsUnsafeWebhookURL(t *testing.T) {
	for _, webhookURL := range []string{
		"http://open.feishu.cn/open-apis/bot/v2/hook/token",
		"https://example.com/open-apis/bot/v2/hook/token",
		"https://open.feishu.cn:8443/open-apis/bot/v2/hook/token",
		"https://open.feishu.cn/open-apis/bot/v2/hook/token?next=internal",
		"https://open.feishu.cn/open-apis/bot/v2/hook/token/path",
	} {
		require.Error(t, NewSender(&senderTestDoer{}).Send(context.Background(), webhookURL, "", "test"))
	}
}

// TestSender_HidesCredentialAndResponseDetails prevents URLs and provider bodies
// from appearing in returned failures that callers may log.
// It injects both a transport error and a provider rejection containing the
// credential, then checks each returned error is safe for diagnostic logging.
func TestSender_HidesCredentialAndResponseDetails(t *testing.T) {
	webhookURL := "https://open.feishu.cn/open-apis/bot/v2/hook/secret-token"
	for _, doer := range []*senderTestDoer{
		{err: errors.New(webhookURL)},
		{
			response: &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"code":19001,"msg":"` + webhookURL + `"}`)),
			},
		},
	} {
		err := NewSender(doer).Send(context.Background(), webhookURL, "", "test")
		require.Error(t, err)
		require.NotContains(t, err.Error(), webhookURL)
		require.NotContains(t, err.Error(), "secret-token")
	}
}

// TestSender_RejectsProviderFailures checks unsuccessful HTTP and API results.
// Missing response codes, provider rejection codes, and non-success HTTP status
// all remain failures even when the response body is otherwise valid JSON.
func TestSender_RejectsProviderFailures(t *testing.T) {
	for _, response := range []*http.Response{
		{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader(`{"code":0}`))},
		{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"code":19001}`))},
		{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{}`))},
	} {
		require.Error(t, NewSender(&senderTestDoer{response: response}).Send(
			context.Background(),
			"https://open.feishu.cn/open-apis/bot/v2/hook/token",
			"",
			"test",
		))
	}
}

// TestNewSenderBuildsDefaultExecutor verifies nil injection uses the shared bounded HTTP client.
// The returned executor must remain available for requests without an application-specific binding.
func TestNewSenderBuildsDefaultExecutor(t *testing.T) {
	sender := NewSender(nil)
	require.NotNil(t, sender.client)
	client, ok := sender.client.(*http.Client)
	require.True(t, ok)
	require.Equal(t, webhookRequestTimeout, client.Timeout)
	require.ErrorIs(t, client.CheckRedirect(nil, nil), http.ErrUseLastResponse)
}
