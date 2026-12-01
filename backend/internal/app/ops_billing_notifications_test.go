package app

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/notification/contract"
	notificationtestkit "github.com/TokenFlux/TokenRouter/internal/notification/testkit"
	"github.com/TokenFlux/TokenRouter/internal/ops"
)

// ops_billing_notifications_test.go verifies quota delivery through central Ops routes.
// In-memory settings and a recording channel sender keep these checks independent from external systems.

// opsQuotaNotificationSender records selected Feishu routes for quota assertions.
type opsQuotaNotificationSender struct {
	feishuChannels []string // recorded Feishu channel identifiers
}

// SendEmail accepts calls without recording because this test selects only Feishu.
func (s *opsQuotaNotificationSender) SendEmail(context.Context, string, ops.OpsNotificationEmail) error {
	return nil
}

// SendFeishuCard records the destination selected for one static card attempt.
func (s *opsQuotaNotificationSender) SendFeishuCard(_ context.Context, channel ops.OpsNotificationChannel, _ ops.OpsNotificationMessage) error {
	s.feishuChannels = append(s.feishuChannels, channel.ID)
	return nil
}

// TestOpsQuotaNotificationDoesNotRequireLegacyEmailSender sends a provider quota event with no mail adapter.
// The saved Feishu route must still receive the event and suppress the legacy email fallback.
func TestOpsQuotaNotificationDoesNotRequireLegacyEmailSender(t *testing.T) {
	ctx := context.Background()
	settings := notificationtestkit.NewMemorySettings()
	sender := &opsQuotaNotificationSender{}
	opsService := &ops.OpsService{}
	opsService.SetOpsNotificationCenter(ops.NewOpsNotificationCenter(settings, sender))
	_, err := opsService.UpdateOpsNotificationCenterConfig(ctx, &ops.OpsNotificationCenterConfigUpdateRequest{
		Channels: []ops.OpsNotificationChannelUpdate{{
			ID: "quota-feishu", Name: "Quota Feishu", Type: ops.OpsNotificationChannelFeishu,
			Enabled: true, Events: []ops.OpsNotificationEvent{ops.OpsNotificationEventProviderQuota},
			WebhookURL: "https://open.feishu.cn/open-apis/bot/v2/hook/test-token",
		}},
	})
	require.NoError(t, err)

	alertSender := &opsBillingAlertSender{opsService: opsService}
	alertSender.SendQuotaAlertEmails(
		nil,
		17,
		"Example provider",
		"openai",
		contract.QuotaDimension{Name: "monthly", Threshold: 80, ThresholdType: "percentage", Limit: 500},
		420,
		"TokenRouter",
	)

	require.Equal(t, []string{"quota-feishu"}, sender.feishuChannels)
}
