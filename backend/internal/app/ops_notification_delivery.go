package app

import (
	"context"
	"errors"
	"strings"

	"github.com/TokenFlux/TokenRouter/internal/notification"
	notificationfeishu "github.com/TokenFlux/TokenRouter/internal/notification/provider/feishu"
	"github.com/TokenFlux/TokenRouter/internal/ops"
)

// ops_notification_delivery.go adapts central operations messages to existing
// notification templates, SMTP, and the Feishu webhook sender. This boundary
// keeps operational channel choices inside Ops while user-directed email paths
// continue to call their existing notification services directly.
// @project-doc docs/operations/ops_monitoring_and_alerting.md#ops_notification_center

// opsNotificationChannelDelivery implements the outbound adapters used by Ops.
type opsNotificationChannelDelivery struct {
	mailer       *notification.Mailer                   // SMTP fallback sender
	emailService *notification.NotificationEmailService // operations template renderer
	feishuSender *notificationfeishu.Sender             // static-card webhook sender
}

// SendEmail delivers one operations email using its template or plain HTML fallback.
//
// The center supplies one selected recipient and keeps event routing out of the
// notification service. Template failures fall back only when notification
// classification marks them safe for a second rendering path; transport errors
// return directly because their remote acceptance may be uncertain.
func (s *opsNotificationChannelDelivery) SendEmail(ctx context.Context, recipient string, message ops.OpsNotificationEmail) error {
	if s == nil || s.mailer == nil {
		return errors.New("operations email sender is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	recipient = strings.TrimSpace(recipient)
	if recipient == "" {
		return errors.New("operations email recipient is empty")
	}
	if s.emailService != nil && strings.TrimSpace(message.Template.Event) != "" {
		template := message.Template
		template.RecipientEmail = recipient
		template.RecipientName = notification.EmailRecipientName(recipient)
		if strings.TrimSpace(template.Locale) == "" {
			template.Locale = s.emailService.ResolveRecipientLocale(ctx, 0, recipient)
		}
		err := s.emailService.Send(ctx, notification.SendRequest{
			Event:            template.Event,
			Locale:           template.Locale,
			RecipientEmail:   template.RecipientEmail,
			RecipientName:    template.RecipientName,
			SourceType:       template.SourceType,
			SourceID:         template.SourceID,
			ReminderKey:      template.ReminderKey,
			Variables:        template.Variables,
			RawHTMLVariables: template.RawHTMLVariables,
		})
		if err == nil || !notification.ShouldFallbackNotificationEmail(err) {
			return err
		}
	}
	if strings.TrimSpace(message.Subject) == "" || strings.TrimSpace(message.HTML) == "" {
		return errors.New("operations email content is incomplete")
	}
	return s.mailer.SendEmail(ctx, recipient, message.Subject, message.HTML)
}

// SendFeishuCard delivers one static card with display-only alert information.
// It passes the private channel credentials only to the adapter and returns its
// sanitized error so the Ops producer can record a failed attempt without
// exposing webhook values in operational logs.
func (s *opsNotificationChannelDelivery) SendFeishuCard(ctx context.Context, channel ops.OpsNotificationChannel, message ops.OpsNotificationMessage) error {
	if s == nil || s.feishuSender == nil {
		return errors.New("feishu card sender is unavailable")
	}
	return s.feishuSender.SendCard(ctx, channel.WebhookURL, channel.SignSecret, notificationfeishu.Card{
		Title:    message.Title,
		Template: opsNotificationCardTemplate(message),
		Summary:  message.Summary,
		Fields:   opsNotificationCardFields(message.Fields),
		Footer:   message.Footer,
	})
}

// opsNotificationCardTemplate selects a Feishu header color from event severity.
func opsNotificationCardTemplate(message ops.OpsNotificationMessage) string {
	if message.Event == ops.OpsNotificationEventAlert {
		switch strings.ToLower(strings.TrimSpace(message.Severity)) {
		case "critical", "p0":
			return "red"
		case "warning", "p1":
			return "orange"
		}
	}
	if message.Event == ops.OpsNotificationEventProviderQuota ||
		message.Event == ops.OpsNotificationEventUpstreamBalance {
		return "orange"
	}
	return "blue"
}

// opsNotificationCardFields converts domain card rows without changing their order.
func opsNotificationCardFields(fields []ops.OpsNotificationField) []notificationfeishu.CardField {
	result := make([]notificationfeishu.CardField, 0, len(fields))
	for _, field := range fields {
		result = append(result, notificationfeishu.CardField{Label: field.Label, Value: field.Value})
	}
	return result
}
