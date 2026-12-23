package feishu

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/infra/httpclient"
)

// sender.go sends text messages and static interactive cards to a Feishu group bot.
// @project-doc docs/operations/ops_monitoring_and_alerting.md#feishu_alert_notifications
// It accepts only the official HTTPS webhook host, optionally signs each
// payload, and treats transport, HTTP, and Feishu API failures as delivery
// errors without returning credentials or response bodies. Cards contain only
// display elements, so this outbound adapter has no callback or action route.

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

// Card describes one static Feishu notification card without interactive actions.
type Card struct {
	Title    string      // plain-text card heading
	Template string      // Feishu header color name
	Summary  string      // primary markdown text
	Fields   []CardField // optional detail columns
	Footer   string      // optional card note
}

// CardField pairs a display label with one compact value.
type CardField struct {
	Label string // field heading
	Value string // field detail
}

// feishuMessageRequest contains the bot text payload and optional signature fields.
type feishuMessageRequest struct {
	MessageType string         `json:"msg_type"`            // Feishu message kind
	Content     *feishuContent `json:"content,omitempty"`   // plain-text message body
	Card        map[string]any `json:"card,omitempty"`      // interactive card body
	Timestamp   string         `json:"timestamp,omitempty"` // signed-request timestamp
	Sign        string         `json:"sign,omitempty"`      // signed-request digest
}

// feishuContent contains the plain text accepted by the legacy message path.
type feishuContent struct {
	Text string `json:"text"` // plain-text message content
}

// feishuMessageResponse carries only the API result code needed for acceptance.
type feishuMessageResponse struct {
	Code *int `json:"code"` // zero denotes an accepted Feishu message
}

// NewSender retains the supplied HTTP executor or obtains the shared client with
// a bounded timeout when client is nil. A standard client is shallow-copied before
// its redirect policy changes, preserving shared transport and timeout state
// without mutating the caller's client. If shared-client construction fails, the
// returned sender reports that it is unavailable when sending. Other injected
// executors remain caller-owned and should provide equivalent timeout and redirect
// behavior outside isolated tests.
func NewSender(client HTTPDoer) *Sender {
	if client == nil {
		sharedClient, err := httpclient.GetClient(httpclient.Options{Timeout: webhookRequestTimeout})
		if err == nil {
			client = sharedClient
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
// nonblank text and the exact official HTTPS endpoint; an optional signing secret
// adds Feishu's timestamp and HMAC-SHA256 fields. Failures omit the credential-
// bearing URL and response body, leaving retry policy to the caller.
func (s *Sender) Send(ctx context.Context, webhookURL, signSecret, message string) error {
	if strings.TrimSpace(message) == "" {
		return errors.New("feishu webhook message is empty")
	}
	return s.send(ctx, webhookURL, signSecret, feishuMessageRequest{
		MessageType: "text",
		Content:     &feishuContent{Text: message},
	})
}

// SendCard posts one action-free interactive card to an approved Feishu bot.
// A title is required; summary, fields, and footer are display-only text. The
// optional signature and transport checks are identical to the legacy text
// path, and all failures omit saved credentials and response bodies.
func (s *Sender) SendCard(ctx context.Context, webhookURL, signSecret string, card Card) error {
	if strings.TrimSpace(card.Title) == "" {
		return errors.New("feishu card title is empty")
	}
	card.Title = truncateCardText(strings.TrimSpace(card.Title), 128)
	card.Summary = truncateCardText(strings.TrimSpace(card.Summary), 4000)
	card.Footer = truncateCardText(strings.TrimSpace(card.Footer), 512)
	if card.Template == "" {
		card.Template = "blue"
	}
	card.Template = strings.TrimSpace(card.Template)
	if !isValidCardTemplate(card.Template) {
		return errors.New("feishu card template is invalid")
	}
	card.Fields = normalizeCardFields(card.Fields)
	return s.send(ctx, webhookURL, signSecret, feishuMessageRequest{
		MessageType: "interactive",
		Card:        cardPayload(card),
	})
}

// send prepares one signed webhook request and accepts only successful Feishu responses.
//
// The caller context bounds the operation, while endpoint validation prevents
// arbitrary hosts and redirect following from escaping the configured Feishu
// destination. Response bodies remain bounded and are never returned to callers,
// so delivery diagnostics cannot disclose webhook credentials or provider data.
func (s *Sender) send(ctx context.Context, webhookURL, signSecret string, payload feishuMessageRequest) error {
	if s == nil || s.client == nil {
		return errors.New("feishu webhook sender is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !isValidWebhookURL(webhookURL) {
		return errors.New("feishu webhook URL is invalid")
	}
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

// cardPayload creates a schema-one card with no action or callback elements.
func cardPayload(card Card) map[string]any {
	elements := make([]map[string]any, 0, 4)
	if card.Summary != "" {
		elements = append(elements, map[string]any{
			"tag": "div",
			"text": map[string]string{
				"tag":     "lark_md",
				"content": escapeCardMarkdown(card.Summary),
			},
		})
	}
	if len(card.Fields) > 0 {
		fields := make([]map[string]any, 0, len(card.Fields))
		for _, field := range card.Fields {
			fields = append(fields, map[string]any{
				"is_short": true,
				"text": map[string]string{
					"tag":     "lark_md",
					"content": fmt.Sprintf("**%s**\n%s", escapeCardMarkdown(field.Label), escapeCardMarkdown(field.Value)),
				},
			})
		}
		elements = append(elements, map[string]any{"tag": "div", "fields": fields})
	}
	if card.Footer != "" {
		elements = append(elements, map[string]any{
			"tag": "note",
			"elements": []map[string]string{{
				"tag":     "plain_text",
				"content": card.Footer,
			}},
		})
	}
	return map[string]any{
		"config": map[string]bool{"wide_screen_mode": true},
		"header": map[string]any{
			"template": card.Template,
			"title": map[string]string{
				"tag":     "plain_text",
				"content": card.Title,
			},
		},
		"elements": elements,
	}
}

// normalizeCardFields keeps nonempty detail rows within Feishu card limits.
func normalizeCardFields(fields []CardField) []CardField {
	// Bound field count and text size before the serialized card reaches Feishu.
	const maxCardFields = 32
	normalized := make([]CardField, 0, min(len(fields), maxCardFields))
	for _, field := range fields {
		label := truncateCardText(strings.TrimSpace(field.Label), 128)
		value := truncateCardText(strings.TrimSpace(field.Value), 1024)
		if label == "" || value == "" {
			continue
		}
		normalized = append(normalized, CardField{Label: label, Value: value})
		if len(normalized) == maxCardFields {
			break
		}
	}
	return normalized
}

// truncateCardText clips display strings on UTF-8 boundaries before JSON encoding.
func truncateCardText(value string, maxBytes int) string {
	if len(value) <= maxBytes {
		return value
	}
	// Clip at a complete UTF-8 character so the card remains valid JSON text.
	for maxBytes > 0 && (value[maxBytes]&0xc0) == 0x80 {
		maxBytes--
	}
	return value[:maxBytes]
}

// escapeCardMarkdown prevents values from becoming Feishu markup or bot mentions.
func escapeCardMarkdown(value string) string {
	value = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(value)
	return strings.ReplaceAll(value, "@all", "＠all")
}

// isValidCardTemplate accepts Feishu's supported preset header colors.
func isValidCardTemplate(value string) bool {
	switch value {
	case "blue", "wathet", "turquoise", "green", "yellow", "orange", "red", "carmine", "violet", "purple", "indigo", "grey":
		return true
	default:
		return false
	}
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
