package app

import (
	"context"
	"fmt"
	"html"
	"log/slog"
	"strconv"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/notification"
	"github.com/TokenFlux/TokenRouter/internal/notification/contract"
	"github.com/TokenFlux/TokenRouter/internal/ops"
)

// ops_billing_notifications.go routes administrator quota events through Ops
// while leaving user balance-low notices on their existing email delivery path.
// @project-doc docs/operations/ops_monitoring_and_alerting.md#ops_notification_center

// opsBillingAlertSender keeps user balance email delivery unchanged and
// delegates provider quota events to the administrator notification center.
type opsBillingAlertSender struct {
	legacy     *notification.AlertDelivery // existing user and compatibility delivery
	opsService *ops.OpsService             // centralized operations routes
}

// SendBalanceLowEmails preserves the existing account-owner email notification.
func (s *opsBillingAlertSender) SendBalanceLowEmails(recipients []string, userID int64, userName, balanceCurrency string, balance, threshold float64, siteName, rechargeURL string) {
	if s == nil || s.legacy == nil {
		return
	}
	s.legacy.SendBalanceLowEmails(recipients, userID, userName, balanceCurrency, balance, threshold, siteName, rechargeURL)
}

// SendQuotaAlertEmails converts a committed quota crossing into a provider-quota event and submits it to Ops.
// The center owns email and Feishu selection when bound; a handled dispatch suppresses the legacy sender even
// when a selected route fails, preventing duplicate delivery. The legacy sender is used only when no center
// handles the event, and its email body remains available as a template fallback when the adapter exists.
func (s *opsBillingAlertSender) SendQuotaAlertEmails(recipients []string, providerID int64, providerName, platform string, dimension contract.QuotaDimension, used float64, siteName string) {
	if s == nil {
		return
	}
	dimensionName := dimension.Name
	threshold := fmt.Sprintf("$%.2f", dimension.Threshold)
	if dimension.ThresholdType == "percentage" {
		threshold = fmt.Sprintf("%.0f%%", dimension.Threshold)
	}
	remaining := dimension.Limit - used
	if remaining < 0 {
		remaining = 0
	}
	dimensionLabel := dimensionName
	variables := map[string]string{
		"provider_id":     strconv.FormatInt(providerID, 10),
		"provider_name":   providerName,
		"platform":        platform,
		"quota_dimension": dimensionLabel,
		"quota_used":      fmt.Sprintf("%.2f", used),
		"quota_limit":     fmt.Sprintf("%.2f", dimension.Limit),
		"quota_remaining": fmt.Sprintf("%.2f", remaining),
		"quota_threshold": threshold,
	}
	// This fallback body lets the center render email when the legacy AlertDelivery renderer is unavailable.
	emailHTML := "<p>Provider quota alert</p>" +
		"<p>Provider: " + html.EscapeString(providerName) + "</p>" +
		"<p>Platform: " + html.EscapeString(platform) + "</p>" +
		"<p>Dimension: " + html.EscapeString(dimensionLabel) + "</p>" +
		"<p>Used: " + html.EscapeString(fmt.Sprintf("%.2f", used)) + "</p>" +
		"<p>Limit: " + html.EscapeString(fmt.Sprintf("%.2f", dimension.Limit)) + "</p>" +
		"<p>Remaining: " + html.EscapeString(fmt.Sprintf("%.2f", remaining)) + "</p>" +
		"<p>Threshold: " + html.EscapeString(threshold) + "</p>"
	if s.legacy != nil {
		emailHTML = s.legacy.BuildQuotaAlertEmailBody(
			providerID,
			html.EscapeString(providerName),
			html.EscapeString(platform),
			html.EscapeString(dimensionLabel),
			used,
			dimension.Limit,
			remaining,
			threshold,
			html.EscapeString(siteName),
		)
	}
	message := ops.OpsNotificationMessage{
		Event:   ops.OpsNotificationEventProviderQuota,
		Title:   "提供商额度预警",
		Summary: fmt.Sprintf("%s · %s", providerName, dimensionLabel),
		Fields: []ops.OpsNotificationField{
			{Label: "提供商", Value: providerName},
			{Label: "平台", Value: platform},
			{Label: "额度维度", Value: dimensionLabel},
			{Label: "已使用", Value: fmt.Sprintf("$%.2f", used)},
			{Label: "限额", Value: fmt.Sprintf("$%.2f", dimension.Limit)},
			{Label: "剩余额度", Value: fmt.Sprintf("$%.2f", remaining)},
			{Label: "预警阈值", Value: threshold},
		},
		Footer:             "TokenRouter · 运维通知",
		FallbackRecipients: recipients,
		Email: &ops.OpsNotificationEmail{
			Template: ops.Notification{
				Event:       notification.NotificationEmailEventProviderQuotaAlert,
				SourceType:  "provider_quota",
				SourceID:    fmt.Sprintf("%d-%s", providerID, dimensionName),
				ReminderKey: time.Now().UTC().Format("2006-01-02"),
				Variables:   variables,
			},
			Subject: fmt.Sprintf("[%s] 提供商限额告警 / Provider Quota Alert - %s", notification.SanitizeEmailHeader(siteName), notification.SanitizeEmailHeader(providerName)),
			HTML:    emailHTML,
		},
	}
	if s.opsService != nil {
		if _, handled, err := s.opsService.DispatchOpsNotification(context.Background(), message); handled {
			if err != nil {
				slog.Warn("operations provider quota notification failed", "provider_id", providerID, "dimension", dimensionName, "error", err)
			}
			return
		}
	}
	if s.legacy != nil {
		s.legacy.SendQuotaAlertEmails(recipients, providerID, providerName, platform, dimension, used, siteName)
	}
}
