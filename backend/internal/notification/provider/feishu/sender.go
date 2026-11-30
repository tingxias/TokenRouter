package feishu

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// sender.go sends text alerts to a configured Feishu group bot.
// @project-doc docs/operations/ops_monitoring_and_alerting.md#feishu_alert_notifications
// It accepts only the official HTTPS webhook host, optionally signs each
// payload, and treats transport, HTTP, and Feishu API failures as delivery
// errors without returning credentials or response bodies.

// Feishu webhook requests use a fixed endpoint shape, bounded response reads,
// and a short total timeout so alert evaluation cannot retain network work
// indefinitely.
const (
	webhookHost             = "open.feishu.cn"          // official Feishu webhook host
	webhookPathPrefix       = "/open-apis/bot/v2/hook/" // custom bot endpoint prefix
	maxWebhookResponseBytes = 64 * 1024                 // maximum accepted response size
	webhookRequestTimeout   = 10 * time.Second          // maximum request duration
)

// HTTPDoer executes one prepared request and returns its response for delivery checks.
type HTTPDoer interface {
	// Do sends the request and leaves response-body ownership with the caller.
	Do(*http.Request) (*http.Response, error)
}

// Sender posts text messages to Feishu using an injected or safe default client.
type Sender struct {
	client HTTPDoer // request executor with redirect policy
}

// feishuMessageRequest contains the bot text payload and optional signature fields.
type feishuMessageRequest struct {
	MessageType string `json:"msg_type"` // Feishu message kind
	Content     struct {
		Text string `json:"text"` // plain-text alert content
	} `json:"content"` // message body
	Timestamp string `json:"timestamp,omitempty"` // signed-request timestamp
	Sign      string `json:"sign,omitempty"`      // signed-request digest
}

// feishuMessageResponse carries only the API result code needed for acceptance.
type feishuMessageResponse struct {
	Code *int `json:"code"` // zero denotes an accepted Feishu message
}

// NewSender retains the supplied HTTP executor or creates a bounded client that
// refuses redirects. A supplied standard client is shallow-copied before its
// redirect policy changes, preserving shared transport and timeout state without
// mutating the caller's client. Other injected executors remain caller-owned and
// should provide equivalent timeout and redirect behavior outside isolated tests.
func NewSender(client HTTPDoer) *Sender {
	if client == nil {
		client = &http.Client{
			Timeout: webhookRequestTimeout,
		}
	}
	if standardClient, ok := client.(*http.Client); ok {
		copy := *standardClient
		copy.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
		client = &copy
	}
	return &Sender{client: client}
}

// Send posts one text message to an approved Feishu group webhook. It requires
// a nonblank message and a URL on the exact official HTTPS endpoint; an optional
// signing secret adds Feishu's timestamp and HMAC-SHA256 signature fields.
//
// The request uses the caller's context, and every failure is returned without
// exposing the credential-bearing webhook URL or Feishu response body. A nil
// sender, missing executor, rejected HTTP status, malformed response, or
// nonzero API code rejects the attempt; the caller decides whether to retry.
func (s *Sender) Send(ctx context.Context, webhookURL, signSecret, message string) error {
	if s == nil || s.client == nil {
		return errors.New("feishu webhook sender is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(message) == "" {
		return errors.New("feishu webhook message is empty")
	}
	if !isValidWebhookURL(webhookURL) {
		return errors.New("feishu webhook URL is invalid")
	}

	payload := feishuMessageRequest{MessageType: "text"}
	payload.Content.Text = message
	if signSecret = strings.TrimSpace(signSecret); signSecret != "" {
		payload.Timestamp = strconv.FormatInt(time.Now().Unix(), 10)
		payload.Sign = signatureFor(payload.Timestamp, signSecret)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return errors.New("feishu webhook request could not be encoded")
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSpace(webhookURL), bytes.NewReader(body))
	if err != nil {
		return errors.New("feishu webhook request could not be created")
	}
	request.Header.Set("Content-Type", "application/json; charset=utf-8")

	response, err := s.client.Do(request)
	if err != nil {
		return errors.New("feishu webhook request failed")
	}
	if response == nil || response.Body == nil {
		return errors.New("feishu webhook returned an invalid response")
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return errors.New("feishu webhook returned an unsuccessful HTTP status")
	}
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, maxWebhookResponseBytes+1))
	if err != nil || len(responseBody) > maxWebhookResponseBytes {
		return errors.New("feishu webhook response could not be read")
	}

	var result feishuMessageResponse
	if err := json.Unmarshal(responseBody, &result); err != nil || result.Code == nil || *result.Code != 0 {
		return errors.New("feishu webhook rejected the message")
	}
	return nil
}

// isValidWebhookURL accepts only HTTPS custom-bot URLs on the official host.
func isValidWebhookURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme != "https" || parsed.Host != webhookHost {
		return false
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}
	if !strings.HasPrefix(parsed.Path, webhookPathPrefix) {
		return false
	}
	token := strings.TrimPrefix(parsed.Path, webhookPathPrefix)
	if token == "" || strings.Contains(token, "/") {
		return false
	}
	for _, char := range token {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') || char == '-' || char == '_' {
			continue
		}
		return false
	}
	return true
}

// signatureFor returns Feishu's base64 HMAC-SHA256 signing value for a timestamp.
func signatureFor(timestamp, secret string) string {
	key := []byte(timestamp + "\n" + secret)
	mac := hmac.New(sha256.New, key)
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}
