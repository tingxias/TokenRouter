package payment

import "time"

// lifecycle_notifications.go forwards persisted payment and refund outcomes
// to the optional operations notification port. The callback is independent of
// customer-facing email delivery and is ignored when the application has not
// bound an operations notifier.

// notifyPaymentLifecycle submits one committed order transition when a notifier is configured.
func (s *OrderLifecycle) notifyPaymentLifecycle(event PaymentLifecycleEvent) {
	if s == nil || s.Fulfillment == nil || s.runtime.PaymentLifecycle == nil {
		return
	}
	s.runtime.PaymentLifecycle(event)
}

// notifyPaymentLifecycle submits one persisted fulfillment transition to the
// operations notifier when that optional integration is configured.
func (s *Fulfillment) notifyPaymentLifecycle(event PaymentLifecycleEvent) {
	if s == nil || s.runtime.PaymentLifecycle == nil {
		return
	}
	s.runtime.PaymentLifecycle(event)
}

// notifyRefundLifecycle constructs and submits one committed refund transition.
func (s *RefundWorkflow) notifyRefundLifecycle(order *Order, eventType PaymentLifecycleEventType, status, previousStatus, actor, reason string, refundAmount float64) {
	if s == nil || order == nil || s.runtime.PaymentLifecycle == nil {
		return
	}
	now := time.Now()
	if s.runtime.Now != nil {
		now = s.runtime.Now()
	}
	s.runtime.PaymentLifecycle(PaymentLifecycleEvent{
		Type:           eventType,
		OrderID:        order.ID,
		UserID:         order.UserID,
		OutTradeNo:     order.OutTradeNo,
		TradeNo:        order.PaymentTradeNo,
		OrderType:      order.OrderType,
		PaymentType:    GetBasePaymentType(order.PaymentType),
		Status:         status,
		PreviousStatus: previousStatus,
		Reason:         reason,
		Actor:          actor,
		Amount:         order.PayAmount,
		RefundAmount:   refundAmount,
		Currency:       PaymentOrderCurrency(order),
		OccurredAt:     now,
	})
}
