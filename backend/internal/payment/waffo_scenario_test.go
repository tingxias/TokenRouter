package payment

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// waffo_scenario_test.go checks merchant identity and configuration rules shared
// across Waffo checkout, order recovery, and provider administration. Its local
// scenarios verify non-secret snapshots, method routing, and refund constraints
// without contacting Waffo.

// TestWaffoOrderBindingRetainsPublicMerchantIdentity builds a Waffo order
// snapshot with merchant configuration. It checks that recovery metadata stays
// complete and excludes the private signing key.
func TestWaffoOrderBindingRetainsPublicMerchantIdentity(t *testing.T) {
	selection := &InstanceSelection{
		ProviderKey: TypeWaffo,
		InstanceID:  "17",
		PaymentMode: "redirect",
		Config: map[string]string{
			"merchantId":  "MER_0123456789abcdefghijkl",
			"privateKey":  "test-private-key",
			"storeId":     "STO_0123456789abcdefghijkl",
			"productId":   "PROD_0123456789abcdefghijkl",
			"currency":    "USD",
			"environment": "test",
			"taxCategory": "digital_goods",
		},
	}
	order := &Order{
		OutTradeNo: "tr_merchant_order",
		ProviderSnapshot: BuildPaymentOrderProviderSnapshot(selection, CreateOrderRequest{
			PaymentType: TypeWaffo,
		}),
	}

	require.Equal(t, "MER_0123456789abcdefghijkl", order.ProviderSnapshot["merchant_id"])
	require.Equal(t, "STO_0123456789abcdefghijkl", order.ProviderSnapshot["waffo_store_id"])
	require.Equal(t, "PROD_0123456789abcdefghijkl", order.ProviderSnapshot["waffo_product_id"])
	require.Equal(t, "test", order.ProviderSnapshot["waffo_environment"])
	require.Equal(t, "digital_goods", order.ProviderSnapshot["waffo_tax_category"])
	require.NotContains(t, order.ProviderSnapshot, "privateKey")
	require.NoError(t, ValidateProviderSnapshotMetadata(order, TypeWaffo, map[string]string{
		"merchant_id":          "MER_0123456789abcdefghijkl",
		"store_id":             "STO_0123456789abcdefghijkl",
		"product_id":           "PROD_0123456789abcdefghijkl",
		"environment":          "test",
		"currency":             "USD",
		"tax_category":         "digital_goods",
		"provider_instance_id": "17",
	}))
	require.Error(t, ValidateProviderSnapshotMetadata(order, TypeWaffo, map[string]string{
		"merchant_id":          "MER_0123456789abcdefghijkl",
		"store_id":             "STO_other",
		"product_id":           "PROD_0123456789abcdefghijkl",
		"environment":          "test",
		"currency":             "USD",
		"tax_category":         "digital_goods",
		"provider_instance_id": "17",
	}))
	require.Equal(t, "tr_merchant_order", PaymentOrderQueryReference(order, nil))
}

// TestWaffoConfigurationUsesHostedMethodAndRemainsNonRefundable checks public
// secret masking, protected merchant fields, method routing, and fee support.
// It also verifies that the hosted method keeps refund configuration disabled.
func TestWaffoConfigurationUsesHostedMethodAndRemainsNonRefundable(t *testing.T) {
	service := &ConfigService{}
	masked := service.ConfigDecryptAndMaskConfig(TypeWaffo, `{"merchantId":"MER_123","privateKey":"secret","storeId":"STO_123"}`)

	require.Equal(t, "MER_123", masked["merchantId"])
	require.NotContains(t, masked, "privateKey")
	for _, field := range []string{
		"merchantId",
		"privateKey",
		"storeId",
		"productId",
		"currency",
		"environment",
		"taxCategory",
	} {
		require.True(t, ConfigHasPendingOrderProtectedConfigChange(TypeWaffo, map[string]string{field: "old"}, map[string]string{field: "new"}), field)
	}
	require.NoError(t, ConfigValidateProviderRequest(TypeWaffo, "Waffo", TypeWaffo))
	require.Error(t, ConfigValidateProviderRequest(TypeWaffo, "Waffo", TypeEPUSDT))
	require.True(t, ConfigIsSupportedMethodFeeMethod(TypeWaffo))
	require.Equal(t, "USD", ProviderConfigCurrency(TypeWaffo, map[string]string{"currency": "USD"}))

	_, err := service.CreateProviderInstance(context.Background(), CreateProviderInstanceRequest{
		ProviderKey: TypeWaffo,
		Name:        "Waffo",
		SupportedTypes: []string{
			TypeWaffo,
		},
		RefundEnabled: true,
	})
	require.ErrorContains(t, err, "REFUND_UNSUPPORTED")
}
