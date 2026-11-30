package ops

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
)

// feishu_notification.go stores Feishu alert preferences and delegates webhook
// delivery through a narrow sender port.
// @project-doc docs/operations/ops_monitoring_and_alerting.md#feishu_alert_notifications
// The webhook URL contains a bot credential, and the optional signing secret
// authorizes messages independently of administrator access. Reads therefore
// keep raw values inside Ops while API handlers receive a presence-only view;
// alert and test sends share the same configured adapter without exposing
// transport details to settings callers.

const (
	opsFeishuWebhookHost       = "open.feishu.cn"                      // official group bot host
	opsFeishuWebhookPathPrefix = "/open-apis/bot/v2/hook/"             // custom bot route prefix
	opsFeishuTestMessage       = "TokenRouter Feishu bot test message" // saved-config test content
)

// SetFeishuWebhookSender binds the outbound adapter before application services
// accept requests or start alert evaluation. Nil removes delivery while leaving
// stored settings intact, and replacing the adapter during concurrent sends is
// unsupported because the dependency is retained without synchronization.
func (s *OpsService) SetFeishuWebhookSender(sender FeishuWebhookSender) {
	if s == nil {
		return
	}
	s.feishuWebhookSender = sender
}

// GetFeishuNotificationConfig reads private delivery preferences from the
// settings repository. Missing or malformed values return disabled defaults,
// and a missing key receives a best-effort default write; other storage errors
// propagate to the caller.
func (s *OpsService) GetFeishuNotificationConfig(ctx context.Context) (*OpsFeishuNotificationConfig, error) {
	defaultConfig := &OpsFeishuNotificationConfig{}
	if s == nil || s.settingRepo == nil {
		return defaultConfig, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	raw, err := s.settingRepo.GetValue(ctx, SettingKeyOpsFeishuNotificationConfig)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			if encoded, marshalErr := json.Marshal(defaultConfig); marshalErr == nil {
				_ = s.settingRepo.Set(ctx, SettingKeyOpsFeishuNotificationConfig, string(encoded))
			}
			return defaultConfig, nil
		}
		return nil, err
	}

	config := &OpsFeishuNotificationConfig{}
	if err := json.Unmarshal([]byte(raw), config); err != nil {
		return defaultConfig, nil
	}
	normalizeOpsFeishuNotificationConfig(config)
	return config, nil
}

// GetFeishuNotificationConfigView returns delivery preferences without webhook
// credentials. The service getter retains the raw values for the evaluator,
// while administrators receive only configured-state booleans.
func (s *OpsService) GetFeishuNotificationConfigView(ctx context.Context) (*OpsFeishuNotificationConfigView, error) {
	config, err := s.GetFeishuNotificationConfig(ctx)
	if err != nil {
		return nil, err
	}
	return opsFeishuNotificationConfigView(config), nil
}

// UpdateFeishuNotificationConfig merges credential inputs with the saved
// configuration and persists a sanitized view. Blank credentials preserve
// existing values unless their clear flag is set; enabling delivery requires
// a valid official webhook endpoint.
func (s *OpsService) UpdateFeishuNotificationConfig(ctx context.Context, request *OpsFeishuNotificationConfigUpdateRequest) (*OpsFeishuNotificationConfigView, error) {
	if s == nil || s.settingRepo == nil {
		return nil, errors.New("setting repository not initialized")
	}
	if request == nil {
		return nil, errors.New("invalid request")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	config, err := s.GetFeishuNotificationConfig(ctx)
	if err != nil {
		return nil, err
	}
	config.Enabled = request.Enabled
	config.MinSeverity = strings.TrimSpace(request.MinSeverity)
	if value := strings.TrimSpace(request.WebhookURL); value != "" {
		config.WebhookURL = value
	} else if request.ClearWebhook {
		config.WebhookURL = ""
	}
	if value := strings.TrimSpace(request.SignSecret); value != "" {
		config.SignSecret = value
	} else if request.ClearSignSecret {
		config.SignSecret = ""
	}
	normalizeOpsFeishuNotificationConfig(config)
	if err := validateOpsFeishuNotificationConfig(config); err != nil {
		return nil, err
	}

	encoded, err := json.Marshal(config)
	if err != nil {
		return nil, err
	}
	if err := s.settingRepo.Set(ctx, SettingKeyOpsFeishuNotificationConfig, string(encoded)); err != nil {
		return nil, err
	}
	return opsFeishuNotificationConfigView(config), nil
}

// SendFeishuNotification delivers one alert or test message with the supplied
// private config. Missing sender or endpoint returns an error without creating
// background work, and the injected adapter owns transport validation.
func (s *OpsService) SendFeishuNotification(ctx context.Context, config *OpsFeishuNotificationConfig, message string) error {
	if s == nil || s.feishuWebhookSender == nil {
		return errors.New("feishu webhook sender is unavailable")
	}
	if config == nil || strings.TrimSpace(config.WebhookURL) == "" {
		return errors.New("feishu webhook is not configured")
	}
	return s.feishuWebhookSender.Send(ctx, config.WebhookURL, config.SignSecret, message)
}

// SendFeishuNotificationTest sends a fixed diagnostic message using saved
// credentials, independent of the alert enable switch. The management handler
// checks administrator and monitoring access before calling this method.
func (s *OpsService) SendFeishuNotificationTest(ctx context.Context) error {
	config, err := s.GetFeishuNotificationConfig(ctx)
	if err != nil {
		return err
	}
	return s.SendFeishuNotification(ctx, config, opsFeishuTestMessage)
}

// normalizeOpsFeishuNotificationConfig trims stored strings before validation
// and view projection while leaving the credential values unchanged otherwise.
func normalizeOpsFeishuNotificationConfig(config *OpsFeishuNotificationConfig) {
	if config == nil {
		return
	}
	config.MinSeverity = strings.TrimSpace(config.MinSeverity)
	config.WebhookURL = strings.TrimSpace(config.WebhookURL)
	config.SignSecret = strings.TrimSpace(config.SignSecret)
}

// validateOpsFeishuNotificationConfig requires an official endpoint when enabled
// and accepts only the configured alert severity vocabulary.
func validateOpsFeishuNotificationConfig(config *OpsFeishuNotificationConfig) error {
	if config == nil {
		return errors.New("invalid config")
	}
	if config.Enabled && config.WebhookURL == "" {
		return errors.New("webhook_url is required when Feishu notifications are enabled")
	}
	if config.WebhookURL != "" && !isOpsFeishuWebhookURL(config.WebhookURL) {
		return errors.New("webhook_url must be an HTTPS Feishu group bot URL")
	}
	switch config.MinSeverity {
	case "", "critical", "warning", "info":
	default:
		return errors.New("min_severity must be one of: critical, warning, info, or empty")
	}
	return nil
}

// isOpsFeishuWebhookURL restricts saved endpoints to the official Feishu bot host.
func isOpsFeishuWebhookURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Host != opsFeishuWebhookHost {
		return false
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" ||
		!strings.HasPrefix(parsed.Path, opsFeishuWebhookPathPrefix) {
		return false
	}
	token := strings.TrimPrefix(parsed.Path, opsFeishuWebhookPathPrefix)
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

// opsFeishuNotificationConfigView copies public preferences and derives secret
// presence flags without retaining the credential strings in the response.
func opsFeishuNotificationConfigView(config *OpsFeishuNotificationConfig) *OpsFeishuNotificationConfigView {
	if config == nil {
		return &OpsFeishuNotificationConfigView{}
	}
	return &OpsFeishuNotificationConfigView{
		Enabled:              config.Enabled,
		MinSeverity:          config.MinSeverity,
		WebhookConfigured:    config.WebhookURL != "",
		SignSecretConfigured: config.SignSecret != "",
	}
}
