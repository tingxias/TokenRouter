package app

import (
	"context"
	"fmt"
	"html"
	"log/slog"
	"strings"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/app/lifecycle"
	"github.com/TokenFlux/TokenRouter/internal/ops"
	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// ops_payment_notifications.go sends committed payment and refund lifecycle
// events through the administrator notification center. It keeps customer
// emails on their existing path and builds an escaped email fallback for the
// selectable operations event.
// @project-doc docs/operations/ops_monitoring_and_alerting.md#ops_notification_center
//
// Payment notification work uses the shared lifecycle tracker and an
// independent timeout, so delivery can finish after the payment request ends
// without changing committed order, refund, or entitlement work.

// providePaymentLifecycleNotifier binds payment lifecycle events to the shared
// operations event routes.
func providePaymentLifecycleNotifier(opsService *ops.OpsService, tasks *lifecycle.Tasks) payment.PaymentLifecycleNotifier {
	if opsService == nil || tasks == nil {
		return nil
	}
	return func(event payment.PaymentLifecycleEvent) {
		accepted := tasks.Go("payment-lifecycle-ops-notification", func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			_, handled, err := opsService.DispatchOpsNotification(ctx, paymentLifecycleOpsMessage(event))
			if err != nil {
				slog.Error("payment lifecycle operations notification failed",
					"orderID", event.OrderID,
					"outTradeNo", event.OutTradeNo,
					"eventType", event.Type,
					"error", err,
				)
				return
			}
			if !handled {
				slog.Warn("payment lifecycle operations notification center is unavailable",
					"orderID", event.OrderID,
					"outTradeNo", event.OutTradeNo,
					"eventType", event.Type,
				)
			}
		})
		if !accepted {
			slog.Warn("payment lifecycle operations notification was not scheduled",
				"orderID", event.OrderID,
				"outTradeNo", event.OutTradeNo,
				"eventType", event.Type,
			)
		}
	}
}

// paymentLifecycleOpsMessage builds shared card details and an escaped email fallback.
func paymentLifecycleOpsMessage(event payment.PaymentLifecycleEvent) ops.OpsNotificationMessage {
	title := paymentLifecycleTitle(event)
	fields := []ops.OpsNotificationField{{Label: "订单 ID", Value: fmt.Sprintf("%d", event.OrderID)}}
	if event.OutTradeNo != "" {
		fields = append(fields, ops.OpsNotificationField{Label: "订单号", Value: event.OutTradeNo})
	}
	if event.UserID > 0 {
		fields = append(fields, ops.OpsNotificationField{Label: "用户 ID", Value: fmt.Sprintf("%d", event.UserID)})
	}
	if event.OrderType != "" {
		fields = append(fields, ops.OpsNotificationField{Label: "订单类型", Value: paymentOrderTypeLabel(event.OrderType)})
	}
	if event.PaymentType != "" {
		fields = append(fields, ops.OpsNotificationField{Label: "支付方式", Value: event.PaymentType})
	}
	if event.Status != "" || event.PreviousStatus != "" {
		fields = append(fields, ops.OpsNotificationField{
			Label: "状态变化",
			Value: fmt.Sprintf("%s → %s", event.PreviousStatus, event.Status),
		})
	}
	if event.TradeNo != "" {
		fields = append(fields, ops.OpsNotificationField{Label: "上游交易号", Value: event.TradeNo})
	}
	if event.Amount != 0 {
		fields = append(fields, ops.OpsNotificationField{
			Label: "支付金额",
			Value: paymentLifecycleAmount(event.Amount, event.Currency),
		})
	}
	if event.RefundAmount != 0 {
		fields = append(fields, ops.OpsNotificationField{
			Label: "退款金额",
			Value: paymentLifecycleAmount(event.RefundAmount, event.Currency),
		})
	}
	if event.Reason != "" {
		fields = append(fields, ops.OpsNotificationField{Label: "说明", Value: event.Reason})
	}
	if event.Actor != "" {
		fields = append(fields, ops.OpsNotificationField{Label: "操作方", Value: event.Actor})
	}
	if !event.OccurredAt.IsZero() {
		fields = append(fields, ops.OpsNotificationField{Label: "发生时间", Value: event.OccurredAt.UTC().Format(time.RFC3339)})
	}

	var body strings.Builder
	fmt.Fprintf(&body, "<h2>%s</h2><table>", html.EscapeString(title))
	for _, field := range fields {
		fmt.Fprintf(&body, "<tr><th>%s</th><td>%s</td></tr>",
			html.EscapeString(field.Label),
			html.EscapeString(field.Value),
		)
	}
	_, _ = body.WriteString("</table>")

	return ops.OpsNotificationMessage{
		Event:   ops.OpsNotificationEventPaymentLifecycle,
		Title:   title,
		Summary: paymentLifecycleSummary(event),
		Fields:  fields,
		Footer:  "TokenRouter · 运维通知",
		Email: &ops.OpsNotificationEmail{
			Subject: "TokenRouter " + title + "通知",
			HTML:    body.String(),
		},
	}
}

// paymentLifecycleAmount formats one order or refund quantity with its currency.
func paymentLifecycleAmount(amount float64, currency string) string {
	formatted := payment.FormatAmountForCurrency(amount, currency)
	if currency = strings.TrimSpace(currency); currency != "" {
		return currency + " " + formatted
	}
	return formatted
}

// paymentLifecycleSummary identifies the affected order when its merchant number is unavailable.
func paymentLifecycleSummary(event payment.PaymentLifecycleEvent) string {
	orderNumber := strings.TrimSpace(event.OutTradeNo)
	if orderNumber == "" {
		orderNumber = fmt.Sprintf("订单 ID %d", event.OrderID)
	}
	if event.Status == "" {
		return orderNumber
	}
	return orderNumber + " · " + event.Status
}

// paymentLifecycleTitle provides a stable operations label for each lifecycle outcome.
func paymentLifecycleTitle(event payment.PaymentLifecycleEvent) string {
	switch event.Type {
	case payment.PaymentLifecycleEventPaid:
		return "用户支付成功"
	case payment.PaymentLifecycleEventProcessing:
		return "支付处理中"
	case payment.PaymentLifecycleEventCancelled:
		return "支付订单已取消"
	case payment.PaymentLifecycleEventExpired:
		return "支付订单已过期"
	case payment.PaymentLifecycleEventFailed:
		return "支付失败"
	case payment.PaymentLifecycleEventCancelFailed:
		return "取消支付失败"
	case payment.PaymentLifecycleEventCheckoutFailed:
		return "支付发起失败"
	case payment.PaymentLifecycleEventFulfillmentFailed:
		return "支付成功但权益履约失败"
	case payment.PaymentLifecycleEventCompleted:
		return "订单履约完成"
	case payment.PaymentLifecycleEventRefundRequested:
		return "用户申请退款"
	case payment.PaymentLifecycleEventRefunding:
		return "退款处理中"
	case payment.PaymentLifecycleEventRefundPending:
		return "退款待上游确认"
	case payment.PaymentLifecycleEventRefunded:
		if event.Status == payment.OrderStatusPartiallyRefunded {
			return "部分退款成功"
		}
		return "退款成功"
	case payment.PaymentLifecycleEventRefundFailed:
		return "退款失败"
	default:
		return "支付订单状态变化"
	}
}

// paymentOrderTypeLabel maps the persisted entitlement category to its operations label.
func paymentOrderTypeLabel(orderType string) string {
	switch orderType {
	case payment.OrderTypeBalance:
		return "余额充值"
	case payment.OrderTypeSubscription:
		return "订阅"
	default:
		return orderType
	}
}
