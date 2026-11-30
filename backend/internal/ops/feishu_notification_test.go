package ops

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// feishu_notification_test.go verifies credential-preserving settings updates
// and the shared sender path used by alert and test deliveries.
// A serial in-memory settings repository keeps persistence transitions visible,
// while a recording sender proves the service forwards stored credentials only
// to its injected adapter and never includes them in public views.

// feishuNotificationSenderStub records webhook arguments and returns a selected result.
type feishuNotificationSenderStub struct {
	calls      int    // number of send attempts
	webhookURL string // latest credential-bearing endpoint
	signSecret string // latest optional signature secret
	message    string // latest text payload
	err        error  // configured sender result
}

// Send records the supplied message and credentials before returning the configured result.
func (s *feishuNotificationSenderStub) Send(_ context.Context, webhookURL, signSecret, message string) error {
	s.calls++
	s.webhookURL = webhookURL
	s.signSecret = signSecret
	s.message = message
	return s.err
}

// TestFeishuSettingsRetainCredentialsAndHideThemFromViews saves, updates, and
// tests a group bot while verifying that credential-bearing values stay private.
func TestFeishuSettingsRetainCredentialsAndHideThemFromViews(t *testing.T) {
	repository := newRuntimeSettingRepoStub()
	service := &OpsService{settingRepo: repository}
	sender := &feishuNotificationSenderStub{}
	service.SetFeishuWebhookSender(sender)

	webhookURL := "https://open.feishu.cn/open-apis/bot/v2/hook/webhookToken123"
	signSecret := "signature-secret"
	view, err := service.UpdateFeishuNotificationConfig(context.Background(), &OpsFeishuNotificationConfigUpdateRequest{
		Enabled:     true,
		MinSeverity: "warning",
		WebhookURL:  webhookURL,
		SignSecret:  signSecret,
	})
	require.NoError(t, err)
	require.True(t, view.Enabled)
	require.True(t, view.WebhookConfigured)
	require.True(t, view.SignSecretConfigured)

	viewJSON, err := json.Marshal(view)
	require.NoError(t, err)
	require.NotContains(t, string(viewJSON), webhookURL)
	require.NotContains(t, string(viewJSON), signSecret)

	view, err = service.UpdateFeishuNotificationConfig(context.Background(), &OpsFeishuNotificationConfigUpdateRequest{
		Enabled:     true,
		MinSeverity: "info",
	})
	require.NoError(t, err)
	require.True(t, view.WebhookConfigured)
	require.True(t, view.SignSecretConfigured)
	require.Equal(t, "info", view.MinSeverity)

	view, err = service.UpdateFeishuNotificationConfig(context.Background(), &OpsFeishuNotificationConfigUpdateRequest{
		Enabled:         true,
		MinSeverity:     "info",
		ClearSignSecret: true,
	})
	require.NoError(t, err)
	require.True(t, view.WebhookConfigured)
	require.False(t, view.SignSecretConfigured)

	require.NoError(t, service.SendFeishuNotificationTest(context.Background()))
	require.Equal(t, 1, sender.calls)
	require.Equal(t, webhookURL, sender.webhookURL)
	require.Empty(t, sender.signSecret)
	require.Contains(t, sender.message, "test message")
}

// TestUpdateFeishuNotificationConfigRejectsUnsafeEndpoints prevents settings
// from accepting non-HTTPS, non-Feishu, or ambiguous webhook destinations.
func TestUpdateFeishuNotificationConfigRejectsUnsafeEndpoints(t *testing.T) {
	for _, webhookURL := range []string{
		"http://open.feishu.cn/open-apis/bot/v2/hook/token",
		"https://example.com/open-apis/bot/v2/hook/token",
		"https://open.feishu.cn:8443/open-apis/bot/v2/hook/token",
		"https://open.feishu.cn/open-apis/bot/v2/hook/token?redirect=internal",
	} {
		repository := newRuntimeSettingRepoStub()
		service := &OpsService{settingRepo: repository}
		_, err := service.UpdateFeishuNotificationConfig(context.Background(), &OpsFeishuNotificationConfigUpdateRequest{
			Enabled:    true,
			WebhookURL: webhookURL,
		})
		require.Error(t, err)
	}
}

// TestUpdateFeishuNotificationConfigPrefersReplacementCredentials verifies that
// a newly typed credential replaces the saved value even when a stale clear
// checkbox remains selected in the same settings form.
func TestUpdateFeishuNotificationConfigPrefersReplacementCredentials(t *testing.T) {
	repository := newRuntimeSettingRepoStub()
	service := &OpsService{settingRepo: repository}
	_, err := service.UpdateFeishuNotificationConfig(context.Background(), &OpsFeishuNotificationConfigUpdateRequest{
		Enabled:    true,
		WebhookURL: "https://open.feishu.cn/open-apis/bot/v2/hook/oldToken123",
		SignSecret: "old-sign-secret",
	})
	require.NoError(t, err)

	_, err = service.UpdateFeishuNotificationConfig(context.Background(), &OpsFeishuNotificationConfigUpdateRequest{
		Enabled:         true,
		WebhookURL:      "https://open.feishu.cn/open-apis/bot/v2/hook/newToken456",
		SignSecret:      "new-sign-secret",
		ClearWebhook:    true,
		ClearSignSecret: true,
	})
	require.NoError(t, err)

	config, err := service.GetFeishuNotificationConfig(context.Background())
	require.NoError(t, err)
	require.Equal(t, "https://open.feishu.cn/open-apis/bot/v2/hook/newToken456", config.WebhookURL)
	require.Equal(t, "new-sign-secret", config.SignSecret)
}

// TestSendFeishuNotificationReturnsSenderFailure preserves delivery errors for
// the evaluator while keeping sender ownership in the injected adapter.
func TestSendFeishuNotificationReturnsSenderFailure(t *testing.T) {
	expected := errors.New("delivery unavailable")
	repository := newRuntimeSettingRepoStub()
	service := &OpsService{settingRepo: repository}
	sender := &feishuNotificationSenderStub{err: expected}
	service.SetFeishuWebhookSender(sender)

	err := service.SendFeishuNotification(context.Background(), &OpsFeishuNotificationConfig{
		WebhookURL: "https://open.feishu.cn/open-apis/bot/v2/hook/webhookToken123",
	}, "alert")
	require.ErrorIs(t, err, expected)
	require.Equal(t, 1, sender.calls)
}

// TestMaybeSendAlertFeishuRespectsDeliveryPolicies exercises global enablement,
// per-rule choice, severity filtering, runtime silencing, accepted delivery, and
// failure handling through the evaluator's actual notification decision path.
func TestMaybeSendAlertFeishuRespectsDeliveryPolicies(t *testing.T) {
	tests := []struct {
		name        string
		enabled     bool
		notify      bool
		minSeverity string
		severity    string
		silenced    bool
		sendErr     error
		wantSent    bool
		wantCalls   int
	}{
		{
			name:        "delivers allowed rule",
			enabled:     true,
			notify:      true,
			minSeverity: "warning",
			severity:    "P0",
			wantSent:    true,
			wantCalls:   1,
		},
		{
			name:      "global channel disabled",
			notify:    true,
			severity:  "P0",
			wantCalls: 0,
		},
		{
			name:      "rule channel disabled",
			enabled:   true,
			severity:  "P0",
			wantCalls: 0,
		},
		{
			name:        "severity below configured floor",
			enabled:     true,
			notify:      true,
			minSeverity: "warning",
			severity:    "P2",
			wantCalls:   0,
		},
		{
			name:      "runtime silence suppresses message",
			enabled:   true,
			notify:    true,
			severity:  "P0",
			silenced:  true,
			wantCalls: 0,
		},
		{
			name:      "delivery failure is not accepted",
			enabled:   true,
			notify:    true,
			severity:  "P0",
			sendErr:   errors.New("delivery unavailable"),
			wantCalls: 1,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			repository := newRuntimeSettingRepoStub()
			service := &OpsService{settingRepo: repository}
			_, err := service.UpdateFeishuNotificationConfig(context.Background(), &OpsFeishuNotificationConfigUpdateRequest{
				Enabled:     test.enabled,
				MinSeverity: test.minSeverity,
				WebhookURL:  "https://open.feishu.cn/open-apis/bot/v2/hook/webhookToken123",
			})
			require.NoError(t, err)

			sender := &feishuNotificationSenderStub{err: test.sendErr}
			service.SetFeishuWebhookSender(sender)
			evaluator := &OpsAlertEvaluatorService{opsService: service}
			rule := &OpsAlertRule{
				ID:           17,
				Name:         "queue delay",
				Severity:     test.severity,
				MetricType:   "queue_depth",
				Operator:     ">",
				Threshold:    10,
				NotifyFeishu: test.notify,
			}
			event := &OpsAlertEvent{
				ID:             41,
				Severity:       test.severity,
				Status:         OpsAlertStatusFiring,
				MetricValue:    float64Ptr(15),
				ThresholdValue: float64Ptr(10),
				Description:    "queue depth exceeded",
				FiredAt:        time.Date(2026, time.November, 30, 9, 0, 0, 0, time.UTC),
			}
			runtimeSettings := &OpsAlertRuntimeSettings{}
			if test.silenced {
				runtimeSettings.Silencing = OpsAlertSilencingSettings{
					Enabled:            true,
					GlobalUntilRFC3339: time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
				}
			}

			sent := evaluator.maybeSendAlertFeishu(context.Background(), runtimeSettings, rule, event)
			require.Equal(t, test.wantSent, sent)
			require.Equal(t, test.wantCalls, sender.calls)
			require.False(t, event.EmailSent)
			if test.wantSent {
				require.Contains(t, sender.message, "queue delay")
				require.Contains(t, sender.message, "queue depth exceeded")
				require.Empty(t, sender.signSecret)
			}
		})
	}
}
