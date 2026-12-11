package ops

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

// notification_center_test.go verifies secret-safe channel persistence and
// fan-out behavior without contacting SMTP or a Feishu group bot.

// opsNotificationSenderStub records outbound calls and returns configured errors.
type opsNotificationSenderStub struct {
	emailRecipients []string // attempted email destinations
	feishuChannels  []string // attempted Feishu route identities
	emailErr        error    // configured email delivery result
	feishuErr       error    // configured card delivery result
}

// SendEmail records one selected destination and returns the fixture outcome.
func (s *opsNotificationSenderStub) SendEmail(_ context.Context, recipient string, _ OpsNotificationEmail) error {
	s.emailRecipients = append(s.emailRecipients, recipient)
	return s.emailErr
}

// SendFeishuCard records the route ID while retaining the private channel only
// for the current call, then returns the configured card-delivery result.
func (s *opsNotificationSenderStub) SendFeishuCard(_ context.Context, channel OpsNotificationChannel, _ OpsNotificationMessage) error {
	s.feishuChannels = append(s.feishuChannels, channel.ID)
	return s.feishuErr
}

// TestOpsNotificationCenterDispatchFansOutToSelectedChannels persists two
// routes and verifies both email addresses and one static-card route are tried.
func TestOpsNotificationCenterDispatchFansOutToSelectedChannels(t *testing.T) {
	settings := newRuntimeSettingRepoStub()
	sender := &opsNotificationSenderStub{}
	service := &OpsService{settingRepo: settings}
	service.SetOpsNotificationCenter(NewOpsNotificationCenter(settings, sender))
	_, err := service.UpdateOpsNotificationCenterConfig(context.Background(), &OpsNotificationCenterConfigUpdateRequest{
		Channels: []OpsNotificationChannelUpdate{
			{
				ID: "ops-email", Name: "Ops Email", Type: OpsNotificationChannelEmail, Enabled: true,
				Events:     []OpsNotificationEvent{OpsNotificationEventAlert},
				Recipients: []string{"first@example.com", "second@example.com"}, MinSeverity: "warning",
			},
			{
				ID: "ops-feishu", Name: "Ops Feishu", Type: OpsNotificationChannelFeishu, Enabled: true,
				Events: []OpsNotificationEvent{OpsNotificationEventAlert}, MinSeverity: "critical",
				WebhookURL: "https://open.feishu.cn/open-apis/bot/v2/hook/test-token",
				SignSecret: "private-" + "signature",
			},
		},
	})
	require.NoError(t, err)
	config, err := service.GetOpsNotificationCenterConfig(context.Background())
	require.NoError(t, err)
	require.Len(t, config.Channels, 2)
	require.True(t, config.Channels[0].Enabled)
	require.Equal(t, []OpsNotificationEvent{OpsNotificationEventAlert}, config.Channels[0].Events)

	result, handled, err := service.DispatchOpsNotification(context.Background(), OpsNotificationMessage{
		Event: OpsNotificationEventAlert, Severity: "P0",
		AllowedChannelTypes: []OpsNotificationChannelType{OpsNotificationChannelEmail, OpsNotificationChannelFeishu},
		Email:               &OpsNotificationEmail{Subject: "alert", HTML: "<p>alert</p>"},
	})
	require.NoError(t, err)
	require.True(t, handled)
	require.Equal(t, 3, result.Attempted)
	require.Equal(t, 3, result.Delivered)
	require.True(t, result.EmailDelivered)
	require.True(t, result.FeishuDelivered)
	require.Equal(t, []string{"first@example.com", "second@example.com"}, sender.emailRecipients)
	require.Equal(t, []string{"ops-feishu"}, sender.feishuChannels)
}

// TestOpsNotificationCenterSavedRoutesOwnDestinations sends an email-only source gate with an empty saved email route.
// The subscribed Feishu channel still receives the event, and the legacy recipient is not reused.
func TestOpsNotificationCenterSavedRoutesOwnDestinations(t *testing.T) {
	settings := newRuntimeSettingRepoStub()
	sender := &opsNotificationSenderStub{}
	service := &OpsService{settingRepo: settings}
	service.SetOpsNotificationCenter(NewOpsNotificationCenter(settings, sender))
	_, err := service.UpdateOpsNotificationCenterConfig(context.Background(), &OpsNotificationCenterConfigUpdateRequest{
		Channels: []OpsNotificationChannelUpdate{
			{
				ID: "ops-email", Name: "Ops Email", Type: OpsNotificationChannelEmail, Enabled: true,
				Events: []OpsNotificationEvent{OpsNotificationEventAlert},
			},
			{
				ID: "ops-feishu", Name: "Ops Feishu", Type: OpsNotificationChannelFeishu, Enabled: true,
				Events:     []OpsNotificationEvent{OpsNotificationEventAlert},
				WebhookURL: "https://open.feishu.cn/open-apis/bot/v2/hook/test-token",
			},
		},
	})
	require.NoError(t, err)

	result, handled, err := service.DispatchOpsNotification(context.Background(), OpsNotificationMessage{
		Event:               OpsNotificationEventAlert,
		AllowedChannelTypes: []OpsNotificationChannelType{OpsNotificationChannelEmail},
		FallbackRecipients:  []string{"legacy@example.com"},
		Email:               &OpsNotificationEmail{Subject: "alert", HTML: "<p>alert</p>"},
	})
	require.NoError(t, err)
	require.True(t, handled)
	require.Equal(t, 1, result.Attempted)
	require.Empty(t, sender.emailRecipients)
	require.Equal(t, []string{"ops-feishu"}, sender.feishuChannels)
}

// TestOpsNotificationCenterConfigHidesAndRetainsSecrets confirms blank updates
// preserve saved credentials while GET responses expose only presence flags.
func TestOpsNotificationCenterConfigHidesAndRetainsSecrets(t *testing.T) {
	settings := newRuntimeSettingRepoStub()
	service := &OpsService{settingRepo: settings}
	service.SetOpsNotificationCenter(NewOpsNotificationCenter(settings, &opsNotificationSenderStub{}))
	request := &OpsNotificationCenterConfigUpdateRequest{Channels: []OpsNotificationChannelUpdate{{
		ID: "feishu", Name: "Feishu", Type: OpsNotificationChannelFeishu, Enabled: true,
		Events:     []OpsNotificationEvent{OpsNotificationEventReport},
		WebhookURL: "https://open.feishu.cn/open-apis/bot/v2/hook/test-token",
		SignSecret: "private-" + "signature",
	}}}
	_, err := service.UpdateOpsNotificationCenterConfig(context.Background(), request)
	require.NoError(t, err)

	view, err := service.GetOpsNotificationCenterConfig(context.Background())
	require.NoError(t, err)
	require.Len(t, view.Channels, 1)
	require.True(t, view.Channels[0].WebhookConfigured)
	require.True(t, view.Channels[0].SignSecretConfigured)
	viewJSON, err := json.Marshal(view)
	require.NoError(t, err)
	require.NotContains(t, string(viewJSON), "private-"+"signature")

	request.Channels[0].WebhookURL = ""
	request.Channels[0].SignSecret = ""
	_, err = service.UpdateOpsNotificationCenterConfig(context.Background(), request)
	require.NoError(t, err)
	raw, err := settings.GetValue(context.Background(), SettingKeyOpsNotificationCenterConfig)
	require.NoError(t, err)
	saved := &OpsNotificationCenterConfig{}
	require.NoError(t, json.Unmarshal([]byte(raw), saved))
	require.Equal(t, "private-"+"signature", saved.Channels[0].SignSecret)
	require.Equal(t, "https://open.feishu.cn/open-apis/bot/v2/hook/test-token", saved.Channels[0].WebhookURL)
}

// TestOpsNotificationCenterContinuesAfterDeliveryFailure retains successful
// channel attempts while surfacing a combined error to the event producer.
func TestOpsNotificationCenterContinuesAfterDeliveryFailure(t *testing.T) {
	settings := newRuntimeSettingRepoStub()
	sender := &opsNotificationSenderStub{emailErr: errors.New("smtp failed")}
	service := &OpsService{settingRepo: settings}
	service.SetOpsNotificationCenter(NewOpsNotificationCenter(settings, sender))
	_, err := service.UpdateOpsNotificationCenterConfig(context.Background(), &OpsNotificationCenterConfigUpdateRequest{
		Channels: []OpsNotificationChannelUpdate{
			{
				ID: "email", Name: "Email", Type: OpsNotificationChannelEmail, Enabled: true,
				Events:     []OpsNotificationEvent{OpsNotificationEventProviderQuota},
				Recipients: []string{"ops@example.com"},
			},
			{
				ID: "feishu", Name: "Feishu", Type: OpsNotificationChannelFeishu, Enabled: true,
				Events:     []OpsNotificationEvent{OpsNotificationEventProviderQuota},
				WebhookURL: "https://open.feishu.cn/open-apis/bot/v2/hook/test-token",
			},
		},
	})
	require.NoError(t, err)

	result, handled, err := service.DispatchOpsNotification(context.Background(), OpsNotificationMessage{
		Event: OpsNotificationEventProviderQuota,
		Email: &OpsNotificationEmail{Subject: "quota", HTML: "<p>quota</p>"},
	})
	require.True(t, handled)
	require.ErrorContains(t, err, "smtp failed")
	require.Equal(t, 2, result.Attempted)
	require.Equal(t, 1, result.Delivered)
	require.False(t, result.EmailDelivered)
	require.True(t, result.FeishuDelivered)
	require.Equal(t, []string{"feishu"}, sender.feishuChannels)
}

// TestOpsNotificationCenterRoutesPaymentLifecycle accepts the selectable
// payment lifecycle event and sends it to a subscribed Feishu channel.
func TestOpsNotificationCenterRoutesPaymentLifecycle(t *testing.T) {
	settings := newRuntimeSettingRepoStub()
	sender := &opsNotificationSenderStub{}
	service := &OpsService{settingRepo: settings}
	service.SetOpsNotificationCenter(NewOpsNotificationCenter(settings, sender))
	_, err := service.UpdateOpsNotificationCenterConfig(context.Background(), &OpsNotificationCenterConfigUpdateRequest{
		Channels: []OpsNotificationChannelUpdate{{
			ID: "payment-feishu", Name: "Payment Feishu", Type: OpsNotificationChannelFeishu,
			Enabled: true, Events: []OpsNotificationEvent{OpsNotificationEventPaymentLifecycle},
			WebhookURL: "https://open.feishu.cn/open-apis/bot/v2/hook/test-token",
		}},
	})
	require.NoError(t, err)

	result, handled, err := service.DispatchOpsNotification(context.Background(), OpsNotificationMessage{
		Event: OpsNotificationEventPaymentLifecycle,
		Title: "用户支付成功",
	})
	require.NoError(t, err)
	require.True(t, handled)
	require.Equal(t, 1, result.Attempted)
	require.Equal(t, []string{"payment-feishu"}, sender.feishuChannels)
}

// TestNormalizeOpsNotificationEventsMigratesPaidSubscription retains channels
// that were subscribed to the original payment-success event.
func TestNormalizeOpsNotificationEventsMigratesPaidSubscription(t *testing.T) {
	require.Equal(t, []OpsNotificationEvent{OpsNotificationEventPaymentLifecycle}, normalizeOpsNotificationEvents([]OpsNotificationEvent{
		"payment.order_paid",
		OpsNotificationEventPaymentLifecycle,
	}))
}
