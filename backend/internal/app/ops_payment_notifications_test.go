package app

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/ops"
	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// ops_payment_notifications_test.go checks lifecycle titles and ensures
// customer-controlled payment details are escaped in the operations email.

// TestPaymentLifecycleOpsMessageCoversAllEventTypes maps each payment outcome
// into the shared selectable operations event family.
func TestPaymentLifecycleOpsMessageCoversAllEventTypes(t *testing.T) {
	tests := []struct {
		eventType payment.PaymentLifecycleEventType
		title     string
	}{
		{payment.PaymentLifecycleEventPaid, "用户支付成功"},
		{payment.PaymentLifecycleEventProcessing, "支付处理中"},
		{payment.PaymentLifecycleEventCancelled, "支付订单已取消"},
		{payment.PaymentLifecycleEventExpired, "支付订单已过期"},
		{payment.PaymentLifecycleEventFailed, "支付失败"},
		{payment.PaymentLifecycleEventCancelFailed, "取消支付失败"},
		{payment.PaymentLifecycleEventCheckoutFailed, "支付发起失败"},
		{payment.PaymentLifecycleEventFulfillmentFailed, "支付成功但权益履约失败"},
		{payment.PaymentLifecycleEventCompleted, "订单履约完成"},
		{payment.PaymentLifecycleEventRefundRequested, "用户申请退款"},
		{payment.PaymentLifecycleEventRefunding, "退款处理中"},
		{payment.PaymentLifecycleEventRefundPending, "退款待上游确认"},
		{payment.PaymentLifecycleEventRefunded, "退款成功"},
		{payment.PaymentLifecycleEventRefundFailed, "退款失败"},
	}
	for _, test := range tests {
		t.Run(string(test.eventType), func(t *testing.T) {
			message := paymentLifecycleOpsMessage(payment.PaymentLifecycleEvent{
				Type:       test.eventType,
				OrderID:    41,
				OutTradeNo: "tr_payment_41",
				Status:     payment.OrderStatusPaid,
			})

			require.Equal(t, ops.OpsNotificationEventPaymentLifecycle, message.Event)
			require.Equal(t, test.title, message.Title)
			require.Equal(t, "tr_payment_41 · "+payment.OrderStatusPaid, message.Summary)
			require.NotNil(t, message.Email)
		})
	}

	partial := paymentLifecycleOpsMessage(payment.PaymentLifecycleEvent{
		Type:   payment.PaymentLifecycleEventRefunded,
		Status: payment.OrderStatusPartiallyRefunded,
	})
	require.Equal(t, "部分退款成功", partial.Title)
}

// TestPaymentLifecycleOpsMessageEscapesUntrustedFields protects the HTML email
// fallback when upstream or user-supplied values contain markup.
func TestPaymentLifecycleOpsMessageEscapesUntrustedFields(t *testing.T) {
	message := paymentLifecycleOpsMessage(payment.PaymentLifecycleEvent{
		Type:       payment.PaymentLifecycleEventRefundRequested,
		OrderID:    41,
		OutTradeNo: "<order>",
		Reason:     "<img src=x onerror=alert(1)>",
		OccurredAt: time.Date(2026, time.December, 11, 12, 0, 0, 0, time.UTC),
	})

	require.Contains(t, message.Email.HTML, "&lt;order&gt;")
	require.Contains(t, message.Email.HTML, "&lt;img src=x onerror=alert(1)&gt;")
	require.NotContains(t, message.Email.HTML, "<img")
	require.True(t, strings.Contains(message.Email.HTML, "发生时间"))
}
