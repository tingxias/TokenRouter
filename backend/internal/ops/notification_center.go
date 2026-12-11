package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// notification_center.go stores operational delivery channels, resolves legacy
// settings, and routes admin-only events to email or Feishu adapters. User
// messages remain in the notification email service and never enter this
// dispatcher.
// @project-doc docs/operations/ops_monitoring_and_alerting.md#ops_notification_center
//
// Each channel owns its event subscriptions and private credentials, while
// source services continue to decide when an alert, report, quota threshold,
// provider-balance event, or payment/refund lifecycle event exists. The center
// projects existing alert, report, quota, and provider-balance destinations
// on read until an administrator saves an explicit channel list. During that
// compatibility period, legacy alert rules may still limit delivery by
// channel type. Once a channel list is saved, its event subscriptions and
// channel settings determine destinations; rule-level notification flags only
// enable or disable the alert event. Feishu messages carry static cards, with
// no inbound event or action path.

const (
	// SettingKeyOpsNotificationCenterConfig identifies saved operations
	// destinations and event subscriptions.
	SettingKeyOpsNotificationCenterConfig = "ops_notification_center_config"

	// OpsNotificationEventAlert selects newly firing Ops alert events.
	OpsNotificationEventAlert OpsNotificationEvent = "ops.alert"
	// OpsNotificationEventReport selects scheduled Ops reports.
	OpsNotificationEventReport OpsNotificationEvent = "ops.report"
	// OpsNotificationEventProviderQuota selects provider quota threshold notices.
	OpsNotificationEventProviderQuota OpsNotificationEvent = "provider.quota_alert"
	// OpsNotificationEventUpstreamBalance selects provider wallet-balance notices.
	OpsNotificationEventUpstreamBalance OpsNotificationEvent = "provider.upstream_balance_low"
	// OpsNotificationEventPaymentLifecycle selects payment and refund state events.
	OpsNotificationEventPaymentLifecycle OpsNotificationEvent = "payment.lifecycle"

	// OpsNotificationChannelEmail routes events to administrator email recipients.
	OpsNotificationChannelEmail OpsNotificationChannelType = "email"
	// OpsNotificationChannelFeishu routes events to a Feishu group bot.
	OpsNotificationChannelFeishu OpsNotificationChannelType = "feishu"

	maxOpsNotificationChannels = 20
)

var opsNotificationChannelIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// OpsNotificationEvent identifies one operations-only event family.
type OpsNotificationEvent string

// OpsNotificationChannelType identifies the outbound adapter used by a channel.
type OpsNotificationChannelType string

// OpsNotificationChannel stores one private delivery destination and its routes.
type OpsNotificationChannel struct {
	ID               string                     `json:"id"`                            // stable channel identifier
	Name             string                     `json:"name"`                          // administrator display name
	Type             OpsNotificationChannelType `json:"type"`                          // outbound channel adapter
	Enabled          bool                       `json:"enabled"`                       // channel delivery switch
	Events           []OpsNotificationEvent     `json:"events"`                        // subscribed operations events
	Recipients       []string                   `json:"recipients,omitempty"`          // email destination addresses
	MinSeverity      string                     `json:"min_severity,omitempty"`        // alert severity floor
	RateLimitPerHour int                        `json:"rate_limit_per_hour,omitempty"` // per-channel email attempt limit
	WebhookURL       string                     `json:"webhook_url,omitempty"`         // private Feishu bot endpoint
	SignSecret       string                     `json:"sign_secret,omitempty"`         // private Feishu signature secret
}

// OpsNotificationChannelView excludes secret values while retaining channel routing.
type OpsNotificationChannelView struct {
	ID                   string                     `json:"id"`                            // stable channel identifier
	Name                 string                     `json:"name"`                          // administrator display name
	Type                 OpsNotificationChannelType `json:"type"`                          // outbound channel adapter
	Enabled              bool                       `json:"enabled"`                       // channel delivery switch
	Events               []OpsNotificationEvent     `json:"events"`                        // subscribed operations events
	Recipients           []string                   `json:"recipients,omitempty"`          // email destination addresses
	MinSeverity          string                     `json:"min_severity,omitempty"`        // alert severity floor
	RateLimitPerHour     int                        `json:"rate_limit_per_hour,omitempty"` // per-channel email attempt limit
	WebhookConfigured    bool                       `json:"webhook_configured"`            // saved endpoint presence
	SignSecretConfigured bool                       `json:"sign_secret_configured"`        // saved signature presence
}

// OpsNotificationChannelUpdate contains one replacement channel from an administrator.
type OpsNotificationChannelUpdate struct {
	ID               string                     `json:"id"`                            // stable channel identifier
	Name             string                     `json:"name"`                          // administrator display name
	Type             OpsNotificationChannelType `json:"type"`                          // outbound channel adapter
	Enabled          bool                       `json:"enabled"`                       // requested delivery switch
	Events           []OpsNotificationEvent     `json:"events"`                        // requested event subscriptions
	Recipients       []string                   `json:"recipients,omitempty"`          // email destination addresses
	MinSeverity      string                     `json:"min_severity,omitempty"`        // alert severity floor
	RateLimitPerHour int                        `json:"rate_limit_per_hour,omitempty"` // per-channel email attempt limit
	WebhookURL       string                     `json:"webhook_url,omitempty"`         // optional endpoint replacement
	SignSecret       string                     `json:"sign_secret,omitempty"`         // optional signature replacement
	ClearWebhook     bool                       `json:"clear_webhook,omitempty"`       // explicitly remove saved endpoint
	ClearSignSecret  bool                       `json:"clear_sign_secret,omitempty"`   // explicitly remove saved signature
}

// OpsNotificationCenterConfigView returns editable channels without credentials.
type OpsNotificationCenterConfigView struct {
	Channels []OpsNotificationChannelView `json:"channels"` // configured destination list
}

// OpsNotificationCenterConfigUpdateRequest replaces the complete channel list.
type OpsNotificationCenterConfigUpdateRequest struct {
	Channels []OpsNotificationChannelUpdate `json:"channels"` // requested destination list
}

// OpsNotificationField holds one label and value displayed in a static card.
type OpsNotificationField struct {
	Label string `json:"label"` // card field label
	Value string `json:"value"` // card field value
}

// OpsNotificationEmail contains template data and a safe plain-HTML fallback.
type OpsNotificationEmail struct {
	Template             Notification                               // notification template request
	TemplateForRecipient func(context.Context, string) Notification // optional recipient-specific template data
	Subject              string                                     // fallback email subject
	HTML                 string                                     // fallback email body
}

// OpsNotificationMessage carries one event and optional compatibility gates to the dispatcher.
type OpsNotificationMessage struct {
	Event               OpsNotificationEvent         // selected event route
	Title               string                       // card title
	Summary             string                       // card summary text
	Fields              []OpsNotificationField       // card detail fields
	Footer              string                       // card footer text
	Severity            string                       // alert severity filter value
	AllowedChannelTypes []OpsNotificationChannelType // legacy source channel gates before center settings are saved
	// FallbackRecipients apply only while center settings are absent. Saved
	// channels with no recipients remain inactive instead of reusing old addresses.
	FallbackRecipients []string              // compatibility recipients
	Email              *OpsNotificationEmail // optional email rendering data
}

// OpsNotificationDispatchResult reports matched routes and delivery attempts.
type OpsNotificationDispatchResult struct {
	Matched         int  // configured event routes
	Attempted       int  // outbound channel attempts
	Delivered       int  // successful outbound channel attempts
	EmailDelivered  bool // at least one email destination accepted
	FeishuDelivered bool // at least one Feishu destination accepted
}

// OpsNotificationChannelSender delivers rendered email or a Feishu card.
type OpsNotificationChannelSender interface {
	// SendEmail delivers one recipient using the supplied template or HTML fallback.
	SendEmail(context.Context, string, OpsNotificationEmail) error
	// SendFeishuCard delivers one static card using the channel's private credentials.
	SendFeishuCard(context.Context, OpsNotificationChannel, OpsNotificationMessage) error
}

// OpsNotificationCenter owns event routing, secret-safe settings, and delivery limits.
type OpsNotificationCenter struct {
	settings Settings                         // persisted operations preferences
	sender   OpsNotificationChannelSender     // application outbound adapters
	limitMu  sync.Mutex                       // protects per-channel limiter creation
	limiters map[string]*slidingWindowLimiter // email attempt windows
}

// OpsNotificationCenterConfig contains private channel settings used during dispatch.
type OpsNotificationCenterConfig struct {
	Channels []OpsNotificationChannel `json:"channels"` // private delivery destinations
}

// NewOpsNotificationCenter binds storage and outbound adapters without starting work.
func NewOpsNotificationCenter(settings Settings, sender OpsNotificationChannelSender) *OpsNotificationCenter {
	return &OpsNotificationCenter{
		settings: settings,
		sender:   sender,
		limiters: make(map[string]*slidingWindowLimiter),
	}
}

// SetOpsNotificationCenter binds the shared operations dispatcher before consumers start.
func (s *OpsService) SetOpsNotificationCenter(center *OpsNotificationCenter) {
	if s == nil {
		return
	}
	s.opsNotificationCenter = center
}

// GetOpsNotificationCenterConfig returns saved routes or a secret-safe legacy projection.
func (s *OpsService) GetOpsNotificationCenterConfig(ctx context.Context) (*OpsNotificationCenterConfigView, error) {
	if s == nil || s.opsNotificationCenter == nil {
		return &OpsNotificationCenterConfigView{Channels: []OpsNotificationChannelView{}}, nil
	}
	config, _, err := s.opsNotificationCenter.loadConfig(ctx)
	if err != nil {
		return nil, err
	}
	return opsNotificationCenterConfigView(config), nil
}

// UpdateOpsNotificationCenterConfig validates and replaces all saved destinations.
func (s *OpsService) UpdateOpsNotificationCenterConfig(ctx context.Context, request *OpsNotificationCenterConfigUpdateRequest) (*OpsNotificationCenterConfigView, error) {
	if s == nil || s.opsNotificationCenter == nil {
		return nil, errors.New("operations notification center is unavailable")
	}
	return s.opsNotificationCenter.updateConfig(ctx, request)
}

// DispatchOpsNotification sends one event and reports whether a center owns the attempt.
func (s *OpsService) DispatchOpsNotification(ctx context.Context, message OpsNotificationMessage) (OpsNotificationDispatchResult, bool, error) {
	if s == nil || s.opsNotificationCenter == nil || s.opsNotificationCenter.sender == nil {
		return OpsNotificationDispatchResult{}, false, nil
	}
	result, err := s.opsNotificationCenter.dispatch(ctx, message)
	return result, true, err
}

// TestOpsNotificationChannel sends a fixed diagnostic through one saved channel.
func (s *OpsService) TestOpsNotificationChannel(ctx context.Context, channelID string) error {
	if s == nil || s.opsNotificationCenter == nil {
		return errors.New("operations notification center is unavailable")
	}
	return s.opsNotificationCenter.testChannel(ctx, channelID)
}

// loadConfig reads saved routes or derives destinations from existing settings.
func (c *OpsNotificationCenter) loadConfig(ctx context.Context) (*OpsNotificationCenterConfig, bool, error) {
	if c == nil || c.settings == nil {
		return &OpsNotificationCenterConfig{Channels: []OpsNotificationChannel{}}, false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	raw, err := c.settings.GetValue(ctx, SettingKeyOpsNotificationCenterConfig)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			config, legacyErr := c.legacyConfig(ctx)
			return config, false, legacyErr
		}
		return nil, false, err
	}
	config := &OpsNotificationCenterConfig{}
	if err := json.Unmarshal([]byte(raw), config); err != nil {
		return nil, true, fmt.Errorf("decode operations notification center settings: %w", err)
	}
	normalizeOpsNotificationCenterConfig(config)
	return config, true, nil
}

// updateConfig retains omitted secrets for matching IDs before validation and persistence.
func (c *OpsNotificationCenter) updateConfig(ctx context.Context, request *OpsNotificationCenterConfigUpdateRequest) (*OpsNotificationCenterConfigView, error) {
	if c == nil || c.settings == nil {
		return nil, errors.New("setting repository not initialized")
	}
	if request == nil {
		return nil, errors.New("invalid request")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	current, _, err := c.loadConfig(ctx)
	if err != nil {
		return nil, err
	}
	existing := make(map[string]OpsNotificationChannel, len(current.Channels))
	for _, channel := range current.Channels {
		existing[channel.ID] = channel
	}
	config := &OpsNotificationCenterConfig{Channels: make([]OpsNotificationChannel, 0, len(request.Channels))}
	for _, update := range request.Channels {
		channel := OpsNotificationChannel{
			ID:               strings.TrimSpace(update.ID),
			Name:             strings.TrimSpace(update.Name),
			Type:             update.Type,
			Enabled:          update.Enabled,
			Events:           slices.Clone(update.Events),
			Recipients:       slices.Clone(update.Recipients),
			MinSeverity:      strings.TrimSpace(update.MinSeverity),
			RateLimitPerHour: update.RateLimitPerHour,
		}
		if old, ok := existing[channel.ID]; ok && channel.Type == OpsNotificationChannelFeishu {
			channel.WebhookURL = old.WebhookURL
			channel.SignSecret = old.SignSecret
		}
		if value := strings.TrimSpace(update.WebhookURL); value != "" {
			channel.WebhookURL = value
		} else if update.ClearWebhook {
			channel.WebhookURL = ""
		}
		if value := strings.TrimSpace(update.SignSecret); value != "" {
			channel.SignSecret = value
		} else if update.ClearSignSecret {
			channel.SignSecret = ""
		}
		config.Channels = append(config.Channels, channel)
	}
	normalizeOpsNotificationCenterConfig(config)
	if err := validateOpsNotificationCenterConfig(config); err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(config)
	if err != nil {
		return nil, err
	}
	if err := c.settings.Set(ctx, SettingKeyOpsNotificationCenterConfig, string(encoded)); err != nil {
		return nil, err
	}
	return opsNotificationCenterConfigView(config), nil
}

// dispatch sends an operational message to every enabled channel subscribed to its event.
// It applies source channel restrictions only while legacy settings are projected, preserving
// old alert-rule behavior until an administrator saves the notification center. Saved channel
// subscriptions and channel settings then decide delivery, so source rules cannot override
// selected destinations. Compatibility recipients apply only before settings are saved, and
// failures from one route are collected while later routes continue.
func (c *OpsNotificationCenter) dispatch(ctx context.Context, message OpsNotificationMessage) (OpsNotificationDispatchResult, error) {
	var result OpsNotificationDispatchResult
	if c == nil || c.sender == nil {
		return result, errors.New("operations notification sender is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	config, saved, err := c.loadConfig(ctx)
	if err != nil {
		return result, err
	}
	var sendErrors []error
	for _, channel := range config.Channels {
		if !slices.Contains(channel.Events, message.Event) {
			continue
		}
		result.Matched++
		if !channel.Enabled || (!saved && !opsNotificationChannelAllowed(channel.Type, message.AllowedChannelTypes)) {
			continue
		}
		if message.Event == OpsNotificationEventAlert &&
			!shouldSendOpsAlertByMinSeverity(channel.MinSeverity, message.Severity) {
			continue
		}
		switch channel.Type {
		case OpsNotificationChannelEmail:
			recipients := channel.Recipients
			if len(recipients) == 0 && !saved {
				recipients = message.FallbackRecipients
			}
			for _, recipient := range normalizeOpsNotificationEmails(recipients) {
				if !c.allowEmail(channel, time.Now().UTC()) {
					continue
				}
				result.Attempted++
				email := opsNotificationEmailForRecipient(message.Email, ctx, recipient)
				if err := c.sender.SendEmail(ctx, recipient, email); err != nil {
					sendErrors = append(sendErrors, fmt.Errorf("email channel %q: %w", channel.ID, err))
					continue
				}
				result.Delivered++
				result.EmailDelivered = true
			}
		case OpsNotificationChannelFeishu:
			result.Attempted++
			if err := c.sender.SendFeishuCard(ctx, channel, message); err != nil {
				sendErrors = append(sendErrors, fmt.Errorf("feishu channel %q: %w", channel.ID, err))
				continue
			}
			result.Delivered++
			result.FeishuDelivered = true
		}
	}
	return result, errors.Join(sendErrors...)
}

// testChannel sends one test message without requiring the channel to be enabled.
func (c *OpsNotificationCenter) testChannel(ctx context.Context, channelID string) error {
	if c == nil || c.sender == nil {
		return errors.New("operations notification sender is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	config, _, err := c.loadConfig(ctx)
	if err != nil {
		return err
	}
	channelID = strings.TrimSpace(channelID)
	for _, channel := range config.Channels {
		if channel.ID != channelID {
			continue
		}
		message := OpsNotificationMessage{
			Event:   OpsNotificationEventAlert,
			Title:   "TokenRouter 运维通知测试",
			Summary: "此消息用于确认通知渠道配置可以正常投递。",
			Fields:  []OpsNotificationField{{Label: "渠道", Value: channel.Name}},
			Footer:  "TokenRouter · Ops",
			Email: &OpsNotificationEmail{
				Subject: "[TokenRouter] Operations notification test",
				HTML:    "<p>TokenRouter operations notification channel test succeeded.</p>",
			},
		}
		switch channel.Type {
		case OpsNotificationChannelFeishu:
			if strings.TrimSpace(channel.WebhookURL) == "" {
				return errors.New("feishu webhook is not configured")
			}
			return c.sender.SendFeishuCard(ctx, channel, message)
		case OpsNotificationChannelEmail:
			recipients := normalizeOpsNotificationEmails(channel.Recipients)
			if len(recipients) == 0 {
				return errors.New("email channel has no recipients")
			}
			var sendErrors []error
			for _, recipient := range recipients {
				if err := c.sender.SendEmail(ctx, recipient, *message.Email); err != nil {
					sendErrors = append(sendErrors, err)
				}
			}
			return errors.Join(sendErrors...)
		default:
			return errors.New("unsupported operations notification channel")
		}
	}
	return errors.New("operations notification channel not found")
}

// legacyConfig projects saved email, Feishu, quota, and provider settings as editable routes.
func (c *OpsNotificationCenter) legacyConfig(ctx context.Context) (*OpsNotificationCenterConfig, error) {
	config := &OpsNotificationCenterConfig{Channels: []OpsNotificationChannel{}}
	emailConfig := defaultOpsEmailNotificationConfig()
	if raw, err := c.settings.GetValue(ctx, SettingKeyOpsEmailNotificationConfig); err == nil {
		if json.Unmarshal([]byte(raw), emailConfig) != nil {
			emailConfig = defaultOpsEmailNotificationConfig()
		}
		normalizeOpsEmailNotificationConfig(emailConfig)
	} else if !errors.Is(err, ErrSettingNotFound) {
		return nil, err
	}
	if emailConfig.Alert.Enabled || len(emailConfig.Alert.Recipients) > 0 {
		config.Channels = append(config.Channels, OpsNotificationChannel{
			ID:               "legacy-alert-email",
			Name:             "运维告警邮件",
			Type:             OpsNotificationChannelEmail,
			Enabled:          emailConfig.Alert.Enabled,
			Events:           []OpsNotificationEvent{OpsNotificationEventAlert},
			Recipients:       normalizeOpsNotificationEmails(emailConfig.Alert.Recipients),
			MinSeverity:      emailConfig.Alert.MinSeverity,
			RateLimitPerHour: emailConfig.Alert.RateLimitPerHour,
		})
	}
	if emailConfig.Report.Enabled || len(emailConfig.Report.Recipients) > 0 {
		config.Channels = append(config.Channels, OpsNotificationChannel{
			ID:         "legacy-report-email",
			Name:       "运维报告邮件",
			Type:       OpsNotificationChannelEmail,
			Enabled:    true,
			Events:     []OpsNotificationEvent{OpsNotificationEventReport},
			Recipients: normalizeOpsNotificationEmails(emailConfig.Report.Recipients),
		})
	}
	if raw, err := c.settings.GetValue(ctx, SettingKeyOpsFeishuNotificationConfig); err == nil {
		legacy := &OpsFeishuNotificationConfig{}
		if json.Unmarshal([]byte(raw), legacy) == nil && strings.TrimSpace(legacy.WebhookURL) != "" {
			config.Channels = append(config.Channels, OpsNotificationChannel{
				ID:          "legacy-feishu-alert",
				Name:        "飞书告警机器人",
				Type:        OpsNotificationChannelFeishu,
				Enabled:     legacy.Enabled,
				Events:      []OpsNotificationEvent{OpsNotificationEventAlert},
				MinSeverity: legacy.MinSeverity,
				WebhookURL:  strings.TrimSpace(legacy.WebhookURL),
				SignSecret:  strings.TrimSpace(legacy.SignSecret),
			})
		}
	} else if !errors.Is(err, ErrSettingNotFound) {
		return nil, err
	}
	if raw, err := c.settings.GetValue(ctx, "provider_quota_notify_emails"); err == nil {
		recipients := parseOpsNotificationLegacyEmails(raw)
		if len(recipients) > 0 {
			config.Channels = append(config.Channels, OpsNotificationChannel{
				ID:         "legacy-provider-quota-email",
				Name:       "提供商额度邮件",
				Type:       OpsNotificationChannelEmail,
				Enabled:    true,
				Events:     []OpsNotificationEvent{OpsNotificationEventProviderQuota},
				Recipients: recipients,
			})
		}
	} else if !errors.Is(err, ErrSettingNotFound) {
		return nil, err
	}
	config.Channels = append(config.Channels, OpsNotificationChannel{
		ID:      "legacy-upstream-balance-email",
		Name:    "上游余额邮件",
		Type:    OpsNotificationChannelEmail,
		Enabled: true,
		Events:  []OpsNotificationEvent{OpsNotificationEventUpstreamBalance},
	})
	normalizeOpsNotificationCenterConfig(config)
	return config, nil
}

// allowEmail reserves one channel attempt when its configured hourly limit is positive.
func (c *OpsNotificationCenter) allowEmail(channel OpsNotificationChannel, now time.Time) bool {
	if channel.RateLimitPerHour <= 0 {
		return true
	}
	c.limitMu.Lock()
	limiter := c.limiters[channel.ID]
	if limiter == nil {
		limiter = newSlidingWindowLimiter(channel.RateLimitPerHour, time.Hour)
		c.limiters[channel.ID] = limiter
	}
	c.limitMu.Unlock()
	limiter.SetLimit(channel.RateLimitPerHour)
	return limiter.Allow(now)
}

// opsNotificationCenterConfigView copies public channel data and records secret presence.
func opsNotificationCenterConfigView(config *OpsNotificationCenterConfig) *OpsNotificationCenterConfigView {
	view := &OpsNotificationCenterConfigView{Channels: make([]OpsNotificationChannelView, 0)}
	if config == nil {
		return view
	}
	for _, channel := range config.Channels {
		view.Channels = append(view.Channels, OpsNotificationChannelView{
			ID:                   channel.ID,
			Name:                 channel.Name,
			Type:                 channel.Type,
			Enabled:              channel.Enabled,
			Events:               slices.Clone(channel.Events),
			Recipients:           slices.Clone(channel.Recipients),
			MinSeverity:          channel.MinSeverity,
			RateLimitPerHour:     channel.RateLimitPerHour,
			WebhookConfigured:    strings.TrimSpace(channel.WebhookURL) != "",
			SignSecretConfigured: strings.TrimSpace(channel.SignSecret) != "",
		})
	}
	return view
}

// normalizeOpsNotificationCenterConfig trims channel fields and removes duplicate subscriptions.
func normalizeOpsNotificationCenterConfig(config *OpsNotificationCenterConfig) {
	if config == nil {
		return
	}
	for index := range config.Channels {
		channel := &config.Channels[index]
		channel.ID = strings.TrimSpace(channel.ID)
		channel.Name = strings.TrimSpace(channel.Name)
		channel.MinSeverity = strings.TrimSpace(channel.MinSeverity)
		channel.WebhookURL = strings.TrimSpace(channel.WebhookURL)
		channel.SignSecret = strings.TrimSpace(channel.SignSecret)
		channel.Recipients = normalizeOpsNotificationEmails(channel.Recipients)
		channel.Events = normalizeOpsNotificationEvents(channel.Events)
	}
}

// validateOpsNotificationCenterConfig rejects unsafe, ambiguous, or unsupported channel settings.
func validateOpsNotificationCenterConfig(config *OpsNotificationCenterConfig) error {
	if config == nil {
		return errors.New("invalid operations notification configuration")
	}
	if len(config.Channels) > maxOpsNotificationChannels {
		return fmt.Errorf("at most %d notification channels are allowed", maxOpsNotificationChannels)
	}
	seenIDs := make(map[string]struct{}, len(config.Channels))
	for _, channel := range config.Channels {
		if !opsNotificationChannelIDPattern.MatchString(channel.ID) {
			return errors.New("channel id must contain 1 to 64 letters, digits, underscores, or hyphens")
		}
		if _, exists := seenIDs[channel.ID]; exists {
			return errors.New("channel ids must be unique")
		}
		seenIDs[channel.ID] = struct{}{}
		if channel.Name == "" || len(channel.Name) > 100 {
			return errors.New("channel name must contain 1 to 100 characters")
		}
		switch channel.Type {
		case OpsNotificationChannelEmail:
			if channel.WebhookURL != "" || channel.SignSecret != "" {
				return errors.New("email channels cannot contain Feishu credentials")
			}
			if channel.RateLimitPerHour < 0 || channel.RateLimitPerHour > 100000 {
				return errors.New("rate_limit_per_hour must be between 0 and 100000")
			}
			for _, recipient := range channel.Recipients {
				if !isValidOpsNotificationEmail(recipient) {
					return errors.New("email recipient is invalid")
				}
			}
		case OpsNotificationChannelFeishu:
			if len(channel.Recipients) > 0 || channel.RateLimitPerHour != 0 {
				return errors.New("feishu channels cannot contain email settings")
			}
			if channel.Enabled && channel.WebhookURL == "" {
				return errors.New("webhook_url is required when a Feishu channel is enabled")
			}
			if channel.WebhookURL != "" && !isOpsFeishuWebhookURL(channel.WebhookURL) {
				return errors.New("webhook_url must be an HTTPS Feishu group bot URL")
			}
		default:
			return errors.New("channel type must be email or feishu")
		}
		switch channel.MinSeverity {
		case "", "critical", "warning", "info":
		default:
			return errors.New("min_severity must be critical, warning, info, or empty")
		}
		for _, event := range channel.Events {
			if !isSupportedOpsNotificationEvent(event) {
				return fmt.Errorf("unsupported notification event %q", event)
			}
		}
	}
	return nil
}

// normalizeOpsNotificationEvents trims aliases and deduplicates selected event names.
func normalizeOpsNotificationEvents(events []OpsNotificationEvent) []OpsNotificationEvent {
	normalized := make([]OpsNotificationEvent, 0, len(events))
	seen := make(map[OpsNotificationEvent]struct{}, len(events))
	for _, event := range events {
		event = OpsNotificationEvent(strings.TrimSpace(string(event)))
		if event == "payment.order_paid" {
			event = OpsNotificationEventPaymentLifecycle
		}
		if event == "" {
			continue
		}
		if _, exists := seen[event]; exists {
			continue
		}
		seen[event] = struct{}{}
		normalized = append(normalized, event)
	}
	return normalized
}

// normalizeOpsNotificationEmails trims and deduplicates addresses case-insensitively.
func normalizeOpsNotificationEmails(addresses []string) []string {
	normalized := make([]string, 0, len(addresses))
	seen := make(map[string]struct{}, len(addresses))
	for _, address := range addresses {
		address = strings.TrimSpace(address)
		if address == "" {
			continue
		}
		key := strings.ToLower(address)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		normalized = append(normalized, address)
	}
	return normalized
}

// parseOpsNotificationLegacyEmails accepts historic JSON rows and comma-separated addresses.
func parseOpsNotificationLegacyEmails(raw string) []string {
	type legacyRecipient struct {
		Email    string `json:"email"`
		Disabled bool   `json:"disabled"`
		Verified bool   `json:"verified"`
	}
	var entries []json.RawMessage
	if json.Unmarshal([]byte(raw), &entries) == nil {
		addresses := make([]string, 0, len(entries))
		for _, entry := range entries {
			var email string
			if json.Unmarshal(entry, &email) == nil {
				addresses = append(addresses, email)
				continue
			}
			var recipient legacyRecipient
			if json.Unmarshal(entry, &recipient) == nil && !recipient.Disabled &&
				(recipient.Verified || !strings.Contains(string(entry), `"verified"`)) {
				addresses = append(addresses, recipient.Email)
			}
		}
		return normalizeOpsNotificationEmails(addresses)
	}
	return normalizeOpsNotificationEmails(strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r'
	}))
}

// isValidOpsNotificationEmail accepts one bare email address without display text.
func isValidOpsNotificationEmail(address string) bool {
	parsed, err := mail.ParseAddress(strings.TrimSpace(address))
	return err == nil && parsed.Address == strings.TrimSpace(address) &&
		!strings.ContainsAny(address, "\r\n")
}

// isSupportedOpsNotificationEvent reports whether an event has a current operations producer.
func isSupportedOpsNotificationEvent(event OpsNotificationEvent) bool {
	switch event {
	case OpsNotificationEventAlert, OpsNotificationEventReport,
		OpsNotificationEventProviderQuota, OpsNotificationEventUpstreamBalance,
		OpsNotificationEventPaymentLifecycle:
		return true
	default:
		return false
	}
}

// opsNotificationChannelAllowed reports whether a projected legacy channel passes its source restriction.
func opsNotificationChannelAllowed(channelType OpsNotificationChannelType, allowed []OpsNotificationChannelType) bool {
	return len(allowed) == 0 || slices.Contains(allowed, channelType)
}

// opsNotificationEmailForRecipient builds recipient-specific template data when requested.
func opsNotificationEmailForRecipient(email *OpsNotificationEmail, ctx context.Context, recipient string) OpsNotificationEmail {
	if email == nil {
		return OpsNotificationEmail{}
	}
	copy := *email
	if copy.TemplateForRecipient != nil {
		copy.Template = copy.TemplateForRecipient(ctx, recipient)
	}
	copy.Template.RecipientEmail = recipient
	return copy
}
