package app

import (
	"context"
	"errors"
	"html"
	"strconv"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/app/lifecycle"
	"github.com/TokenFlux/TokenRouter/internal/notification"
	"github.com/TokenFlux/TokenRouter/internal/ops"
	"github.com/TokenFlux/TokenRouter/internal/provider"
	providerpostgres "github.com/TokenFlux/TokenRouter/internal/provider/postgres"
)

// provider_balance_alert.go binds periodic wallet monitoring to notification
// templates and the application lifecycle. The provider module chooses when a
// reminder is due and which balance crossed its threshold. Notification receives
// presentation variables and its delivery outcome is returned to the monitor
// for latest-attempt status.
// @project-doc docs/interfaces/upstream_usage.md#upstream_balance_alerts

// provideBalanceAlertMonitor binds durable claims, shared usage queries, and Ops delivery.
// The monitor starts after assembly and stops before the upstream query service
// and shared dependencies. SQL claims own recurring delivery identity, so this
// sender omits notification source markers rather than allocating daily or
// per-round settings keys. Each SMTP invocation belongs to one consumed round;
// failures propagate for status recording and do not trigger transport retries.
func provideBalanceAlertMonitor(store *providerpostgres.ProviderStore, queries *provider.UpstreamUsageService, mail *notification.NotificationEmailService, opsService *ops.OpsService, manager *lifecycle.Manager) *provider.BalanceAlertMonitor {
	send := func(ctx context.Context, p *provider.Record, c provider.BalanceAlertConfig, result *provider.UpstreamUsageQueryResult) error {
		balance := strconv.FormatFloat(*result.Balance.Remaining, 'f', -1, 64)
		threshold := strconv.FormatFloat(c.Threshold, 'f', -1, 64)
		observedAt := result.ObservedAt.UTC().Format(time.RFC3339)
		variables := map[string]string{
			"provider_id":   strconv.FormatInt(p.ID, 10),
			"provider_name": p.Name,
			"balance":       balance,
			"threshold":     threshold,
			"unit":          result.Unit,
			"observed_at":   observedAt,
		}
		message := ops.OpsNotificationMessage{
			Event:   ops.OpsNotificationEventUpstreamBalance,
			Title:   "上游余额预警",
			Summary: p.Name + " · " + balance + " " + result.Unit,
			Fields: []ops.OpsNotificationField{
				{Label: "提供商", Value: p.Name},
				{Label: "当前余额", Value: balance + " " + result.Unit},
				{Label: "预警阈值", Value: threshold + " " + result.Unit},
				{Label: "检查时间", Value: observedAt},
			},
			Footer:             "TokenRouter · 运维通知",
			FallbackRecipients: []string{c.RecipientEmail},
			Email: &ops.OpsNotificationEmail{
				Template: ops.Notification{Event: notification.NotificationEmailEventProviderUpstreamBalanceLow, Variables: variables},
				Subject:  "[TokenRouter] 上游余额预警 - " + p.Name,
				HTML:     "<p>上游余额已低于预警阈值，请检查提供商账户。</p><p>Provider: " + html.EscapeString(p.Name) + "</p><p>Balance: " + html.EscapeString(balance) + " " + html.EscapeString(result.Unit) + "</p><p>Threshold: " + html.EscapeString(threshold) + " " + html.EscapeString(result.Unit) + "</p><p>Checked: " + html.EscapeString(observedAt) + "</p>",
			},
		}
		if opsService != nil {
			dispatch, handled, err := opsService.DispatchOpsNotification(ctx, message)
			if handled {
				if err != nil {
					return err
				}
				if dispatch.Attempted == 0 {
					return errors.New("no enabled operations notification channel matched upstream balance alert")
				}
				return nil
			}
		}
		return mail.Send(ctx, notification.SendRequest{
			Event:          notification.NotificationEmailEventProviderUpstreamBalanceLow,
			RecipientEmail: c.RecipientEmail,
			RecipientName:  notification.EmailRecipientName(c.RecipientEmail),
			Variables:      variables,
		})
	}
	monitor := provider.NewBalanceAlertMonitor(store, queries, send)
	manager.Register(lifecycle.Hook{Name: "ProviderBalanceAlerts", StartOrder: 980, StopOrder: shutdownStageProducers, Start: monitor.StartContext, Stop: monitor.StopContext})
	return monitor
}
