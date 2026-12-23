package payment

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// fulfillment_test.go checks first-payment transaction binding against
// adapter-confirmed merchant numbers and operations notifications after
// conditional payment-state transitions. These pure checks complement
// PostgreSQL tests that exercise competing callbacks, queries, and entitlement
// grants through the public payment flow.

// paymentLifecycleStoreFixture records conditional order writes for notification checks.
type paymentLifecycleStoreFixture struct {
	FulfillmentStore
	order           *Order
	orderErr        error
	transitionCount int
	transitionRows  int
}

// Order returns the configured error to stop before entitlement fulfillment.
func (s *paymentLifecycleStoreFixture) Order(context.Context, int64) (*Order, error) {
	if s.orderErr != nil {
		return nil, s.orderErr
	}
	return s.order, nil
}

// TransitionOrder records a successful paid transition in the test order.
func (s *paymentLifecycleStoreFixture) TransitionOrder(_ context.Context, change OrderTransition) (int, error) {
	s.transitionCount++
	if s.transitionRows == 0 {
		return 0, nil
	}
	s.order.Status = change.Status
	if change.PayAmount != nil {
		s.order.PayAmount = *change.PayAmount
	}
	if change.PaidAt != nil {
		s.order.PaidAt = change.PaidAt
	}
	if change.TradeNo != "" {
		s.order.PaymentTradeNo = change.TradeNo
	}
	return s.transitionRows, nil
}

// HasAudit reports no prior success action for completion notification tests.
func (s *paymentLifecycleStoreFixture) HasAudit(context.Context, int64, string) (bool, error) {
	return false, nil
}

// ForceExpire records the administrative pending-to-expired transition.
func (s *paymentLifecycleStoreFixture) ForceExpire(_ context.Context, _ int64, _ string) error {
	s.order.Status = OrderStatusExpired
	return nil
}

// TouchPending accepts cancellation retry bookkeeping in the test fixture.
func (s *paymentLifecycleStoreFixture) TouchPending(context.Context, int64, time.Time) error {
	return nil
}

// TestEasyPayMerchantNumberBindingLimits permits a confirmed initial echo only
// before payment in recoverable states. Other references, providers, and
// settled observations retain their original transaction binding.
func TestEasyPayMerchantNumberBindingLimits(t *testing.T) {
	confirmed := map[string]string{EasyPayConfirmedMerchantOrderNo: "merchant-order"}
	for _, status := range []string{OrderStatusPending, OrderStatusProcessing, OrderStatusExpired, OrderStatusCancelled} {
		t.Run(status, func(t *testing.T) {
			order := &Order{OutTradeNo: "merchant-order", PaymentTradeNo: "merchant-order", Status: status}
			require.NoError(t, validatePaymentTradeNumber(order, TypeEasyPay, "real-trade", confirmed))
			require.Error(t, validatePaymentTradeNumber(order, TypeEasyPay, "real-trade", nil))
			require.Error(t, validatePaymentTradeNumber(order, TypeEPUSDT, "real-trade", confirmed))
			require.Error(t, validatePaymentTradeNumber(order, TypeEasyPay, "", confirmed))
			require.Error(t, validatePaymentTradeNumber(order, TypeEasyPay, "real-trade",
				map[string]string{EasyPayConfirmedMerchantOrderNo: "another-order"}))
			now := time.Now()
			order.PaidAt = &now
			require.Error(t, validatePaymentTradeNumber(order, TypeEasyPay, "real-trade", confirmed))
			order.PaidAt = nil
			order.PaymentTradeNo = "different-create-reference"
			require.Error(t, validatePaymentTradeNumber(order, TypeEasyPay, "real-trade", confirmed))
		})
	}
	for _, status := range []string{OrderStatusPaid, OrderStatusRecharging, OrderStatusCompleted, OrderStatusFailed, OrderStatusRefunded, "UNKNOWN"} {
		order := &Order{OutTradeNo: "merchant-order", PaymentTradeNo: "merchant-order", Status: status}
		require.Error(t, validatePaymentTradeNumber(order, TypeEasyPay, "real-trade", confirmed), status)
		require.NoError(t, validatePaymentTradeNumber(order, TypeEasyPay, "merchant-order", nil), status)
	}
}

// TestToPaidNotifiesOnlyAfterFirstPaidTransition confirms that a successful
// conditional transition emits one event and an already-paid replay emits none.
func TestToPaidNotifiesOnlyAfterFirstPaidTransition(t *testing.T) {
	paidAt := time.Date(2026, time.December, 11, 10, 30, 0, 0, time.UTC)
	order := &Order{
		ID:               41,
		UserID:           7,
		OutTradeNo:       "tr_payment_41",
		OrderType:        OrderTypeBalance,
		PaymentType:      TypeStripe,
		PaymentTradeNo:   "stripe-trade-41",
		Status:           OrderStatusPending,
		PayAmount:        12.5,
		ProviderSnapshot: map[string]any{"currency": "USD"},
	}
	store := &paymentLifecycleStoreFixture{
		order:          order,
		orderErr:       errors.New("stop before fulfillment"),
		transitionRows: 1,
	}
	var events []PaymentLifecycleEvent
	service := NewFulfillment(store, nil, nil, nil, nil, FulfillmentRuntime{
		Now:              func() time.Time { return paidAt },
		PaymentLifecycle: func(event PaymentLifecycleEvent) { events = append(events, event) },
	})

	err := service.ToPaid(context.Background(), order, "stripe-trade-41", 12.5, TypeStripe, nil)
	require.ErrorContains(t, err, "stop before fulfillment")
	require.Equal(t, OrderStatusPaid, order.Status)
	require.Equal(t, 1, store.transitionCount)
	require.Equal(t, []PaymentLifecycleEvent{{
		Type:           PaymentLifecycleEventPaid,
		OrderID:        41,
		UserID:         7,
		OutTradeNo:     "tr_payment_41",
		TradeNo:        "stripe-trade-41",
		OrderType:      OrderTypeBalance,
		PaymentType:    TypeStripe,
		Amount:         12.5,
		Currency:       "USD",
		Status:         OrderStatusPaid,
		PreviousStatus: OrderStatusPending,
		Actor:          TypeStripe,
		OccurredAt:     paidAt,
	}}, events)

	err = service.ToPaid(context.Background(), order, "stripe-trade-41", 12.5, TypeStripe, nil)
	require.ErrorContains(t, err, "stop before fulfillment")
	require.Equal(t, 1, store.transitionCount)
	require.Len(t, events, 1)
}

// TestPaymentProgressAndFailureNotifyAfterConditionalTransitions checks
// processing, upstream failure, and completed fulfillment status events.
func TestPaymentProgressAndFailureNotifyAfterConditionalTransitions(t *testing.T) {
	occurredAt := time.Date(2026, time.December, 11, 11, 15, 0, 0, time.UTC)
	tests := []struct {
		name       string
		status     string
		transition func(*Fulfillment, *Order) error
		wantType   PaymentLifecycleEventType
		wantStatus string
	}{
		{
			name:   "processing",
			status: OrderStatusPending,
			transition: func(service *Fulfillment, order *Order) error {
				return service.MarkPaymentProcessing(context.Background(), order, "stripe-session", TypeStripe, nil)
			},
			wantType:   PaymentLifecycleEventProcessing,
			wantStatus: OrderStatusProcessing,
		},
		{
			name:   "provider failure",
			status: OrderStatusPending,
			transition: func(service *Fulfillment, order *Order) error {
				return service.MarkPaymentFailed(context.Background(), order, "stripe-session", TypeStripe)
			},
			wantType:   PaymentLifecycleEventFailed,
			wantStatus: OrderStatusExpired,
		},
		{
			name:   "fulfillment completed",
			status: OrderStatusRecharging,
			transition: func(service *Fulfillment, order *Order) error {
				return service.MarkCompleted(context.Background(), order, &FulfillmentLease{}, "RECHARGE_SUCCESS")
			},
			wantType:   PaymentLifecycleEventCompleted,
			wantStatus: OrderStatusCompleted,
		},
		{
			name:   "fulfillment failed",
			status: OrderStatusRecharging,
			transition: func(service *Fulfillment, order *Order) error {
				service.MarkFailed(context.Background(), order.ID, &FulfillmentLease{}, errors.New("grant failure"))
				return nil
			},
			wantType:   PaymentLifecycleEventFulfillmentFailed,
			wantStatus: OrderStatusFailed,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			order := &Order{
				ID: 52, UserID: 9, OutTradeNo: "tr_payment_52", OrderType: OrderTypeBalance,
				PaymentType: TypeStripe, PaymentTradeNo: "stripe-session", Status: test.status,
				PayAmount: 20, ProviderSnapshot: map[string]any{"currency": "USD"},
			}
			store := &paymentLifecycleStoreFixture{order: order, transitionRows: 1}
			var events []PaymentLifecycleEvent
			service := NewFulfillment(store, nil, nil, nil, nil, FulfillmentRuntime{
				Now:              func() time.Time { return occurredAt },
				PaymentLifecycle: func(event PaymentLifecycleEvent) { events = append(events, event) },
			})

			require.NoError(t, test.transition(service, order))
			require.Len(t, events, 1)
			require.Equal(t, test.wantType, events[0].Type)
			require.Equal(t, test.wantStatus, events[0].Status)
			require.Equal(t, test.status, events[0].PreviousStatus)
			require.Equal(t, occurredAt, events[0].OccurredAt)
		})
	}
}

// TestOrderLifecycleTransitionsSubmitOperationsEvents checks cancellation,
// administrative expiration, and upstream cancellation failure notices.
func TestOrderLifecycleTransitionsSubmitOperationsEvents(t *testing.T) {
	occurredAt := time.Date(2026, time.December, 11, 11, 30, 0, 0, time.UTC)
	tests := []struct {
		name       string
		run        func(*OrderLifecycle, *Order) error
		wantType   PaymentLifecycleEventType
		wantStatus string
	}{
		{
			name: "cancelled",
			run: func(service *OrderLifecycle, order *Order) error {
				_, err := service.FinalizePendingOrder(context.Background(), order, OrderStatusCancelled, "user:9", "user cancelled order")
				return err
			},
			wantType:   PaymentLifecycleEventCancelled,
			wantStatus: OrderStatusCancelled,
		},
		{
			name: "force expired",
			run: func(service *OrderLifecycle, order *Order) error {
				return service.ForceExpireOrder(context.Background(), order.ID, "operator expired order")
			},
			wantType:   PaymentLifecycleEventExpired,
			wantStatus: OrderStatusExpired,
		},
		{
			name: "cancel failed",
			run: func(service *OrderLifecycle, order *Order) error {
				service.RecordPaymentCancelFailure(context.Background(), order, nil, "stripe-trade", errors.New("upstream failure"), nil)
				return nil
			},
			wantType:   PaymentLifecycleEventCancelFailed,
			wantStatus: OrderStatusPending,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			order := &Order{
				ID: 61, UserID: 9, OutTradeNo: "tr_payment_61", OrderType: OrderTypeBalance,
				PaymentType: TypeStripe, PaymentTradeNo: "stripe-trade", Status: OrderStatusPending,
				PayAmount: 25, ProviderSnapshot: map[string]any{"currency": "USD"},
			}
			store := &paymentLifecycleStoreFixture{order: order, transitionRows: 1}
			var events []PaymentLifecycleEvent
			core := NewFulfillment(store, nil, nil, nil, nil, FulfillmentRuntime{
				Now:              func() time.Time { return occurredAt },
				PaymentLifecycle: func(event PaymentLifecycleEvent) { events = append(events, event) },
			})
			service := NewOrderLifecycle(core, nil, nil)

			require.NoError(t, test.run(service, order))
			require.Len(t, events, 1)
			require.Equal(t, test.wantType, events[0].Type)
			require.Equal(t, test.wantStatus, events[0].Status)
			require.Equal(t, occurredAt, events[0].OccurredAt)
		})
	}
}
