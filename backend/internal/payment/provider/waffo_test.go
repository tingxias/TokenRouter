package provider

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/waffo-com/waffo-pancake-sdk-go"

	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// waffo_test.go verifies Pancake configuration, one-time checkout creation,
// merchant order reconciliation, signed completion callbacks, and refund
// rejection against local fixtures. The cases protect order identity, amount
// matching, callback verification, and hosted checkout behavior without
// contacting Waffo.

const (
	waffoTestMerchantID = "MER_0123456789abcdefghijkl"
	waffoTestStoreID    = "STO_0123456789abcdefghijkl"
	waffoTestProductID  = "PROD_0123456789abcdefghijkl"
)

// TestNewWaffoValidatesMerchantConfiguration checks identifiers, supported
// currencies, environment, and tax category before accepting an adapter.
func TestNewWaffoValidatesMerchantConfiguration(t *testing.T) {
	t.Parallel()

	validConfig := waffoTestConfig(t)
	tests := []struct {
		name      string
		field     string
		value     string
		wantError string
	}{
		{name: "store ID", field: "storeId", value: "store", wantError: "storeId"},
		{name: "product ID", field: "productId", value: "PROD_bad", wantError: "productId"},
		{name: "currency", field: "currency", value: "CAD", wantError: "currency"},
		{name: "environment", field: "environment", value: "sandbox", wantError: "environment"},
		{name: "tax category", field: "taxCategory", value: "other", wantError: "taxCategory"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config := cloneWaffoConfig(validConfig)
			config[test.field] = test.value

			_, err := NewWaffo("17", config)

			require.ErrorContains(t, err, test.wantError)
		})
	}

	provider, err := NewWaffo("17", validConfig)
	require.NoError(t, err)
	require.Equal(t, payment.TypeWaffo, provider.ProviderKey())
	require.Equal(t, []payment.PaymentType{payment.TypeWaffo}, provider.SupportedTypes())
	require.Equal(t, "USD", provider.MerchantIdentityMetadata()["currency"])
	require.Equal(t, "Waffo"+" Pancake", provider.Name())
}

// TestWaffoCreatePaymentUsesStableMerchantOrderReference captures signed API
// requests and confirms the original TokenRouter order controls both amount
// and idempotency identity across a safe retry.
func TestWaffoCreatePaymentUsesStableMerchantOrderReference(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	var requests []pancake.CreateCheckoutSessionParams
	var idempotencyKeys []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/actions/checkout/create-session" {
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read checkout request: %v", err)
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		var request pancake.CreateCheckoutSessionParams
		if err := json.Unmarshal(body, &request); err != nil {
			t.Errorf("decode checkout request: %v", err)
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		mu.Lock()
		requests = append(requests, request)
		idempotencyKeys = append(idempotencyKeys, r.Header.Get("X-Idempotency-Key"))
		mu.Unlock()
		if r.Header.Get("X-Merchant-Id") != waffoTestMerchantID || r.Header.Get("X-Signature") == "" {
			t.Errorf("merchant authentication headers are missing")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"sessionId":"SES_1","checkoutUrl":"https://pancake.waffo.ai/store/demo/checkout/SES_1","expiresAt":"2099-01-01T00:10:00Z"}}`))
	}))
	defer server.Close()

	provider, _ := newWaffoTestProvider(t, server)
	for range 2 {
		response, err := provider.CreatePayment(context.Background(), payment.CreatePaymentRequest{
			OrderID:   "tr_merchant_order",
			Amount:    "19.99",
			ReturnURL: "https://tokenrouter.example.com/payment/result",
			UserEmail: "buyer@example.com",
		})
		require.NoError(t, err)
		require.Equal(t, "https://pancake.waffo.ai/store/demo/checkout/SES_1", response.PayURL)
		require.Empty(t, response.TradeNo)
		require.Equal(t, "USD", response.Currency)
		require.Equal(t, "2099-01-01T00:10:00Z", response.ExpiresAt.Format(time.RFC3339))
	}

	mu.Lock()
	capturedRequests := append([]pancake.CreateCheckoutSessionParams(nil), requests...)
	capturedIdempotencyKeys := append([]string(nil), idempotencyKeys...)
	mu.Unlock()

	require.Len(t, capturedRequests, 2)
	require.Equal(t, waffoTestProductID, capturedRequests[0].ProductID)
	require.Equal(t, "19.99", capturedRequests[0].PriceSnapshot.Amount)
	require.Equal(t, pancake.TaxCategoryDigitalGoods, capturedRequests[0].PriceSnapshot.TaxCategory)
	require.Equal(t, "tr_merchant_order", *capturedRequests[0].OrderMerchantExternalID)
	require.Equal(t, "buyer@example.com", *capturedRequests[0].BuyerEmail)
	require.Equal(t, "17", capturedRequests[0].Metadata["tokenrouter_provider_instance_id"])
	require.Equal(t, waffoIdempotencyKey("tr_merchant_order"), capturedIdempotencyKeys[0])
	require.Equal(t, capturedIdempotencyKeys[0], capturedIdempotencyKeys[1])
}

// TestWaffoQueryOrderConfirmsOnlyTheBoundSuccessfulPayment observes a completed
// order and verifies the query returns its authoritative Waffo payment ID and
// the local pre-tax checkout amount.
func TestWaffoQueryOrderConfirmsOnlyTheBoundSuccessfulPayment(t *testing.T) {
	t.Parallel()

	queryBodyChannel := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/graphql" {
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read GraphQL request: %v", err)
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		var queryBody map[string]any
		if err := json.Unmarshal(body, &queryBody); err != nil {
			t.Errorf("decode GraphQL request: %v", err)
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		queryBodyChannel <- queryBody
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"onetimeOrders":[{"id":"ORD_0123456789abcdefghijkl","status":"completed","testMode":true,"currency":"USD","orderMerchantExternalId":"tr_merchant_order","priceSnapshot":{"currency":"USD","subtotal":"19.99","total":"19.99","taxCategory":"digital_goods"},"onetimeProduct":{"id":"PROD_0123456789abcdefghijkl"},"payments":[{"id":"PAY_0123456789abcdefghijkl","status":"succeeded","snapshotAmountDetails":{"currency":"USD","subtotal":"19.99","total":"19.99","taxCategory":"digital_goods"}}]}]}}`))
	}))
	defer server.Close()

	provider, _ := newWaffoTestProvider(t, server)
	result, err := provider.QueryOrder(context.Background(), "tr_merchant_order")
	queryBody := <-queryBodyChannel

	require.NoError(t, err)
	variables, ok := queryBody["variables"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "tr_merchant_order", variables["ref"])
	require.Equal(t, payment.ProviderStatusPaid, result.Status)
	require.Equal(t, "PAY_0123456789abcdefghijkl", result.TradeNo)
	require.Equal(t, 19.99, result.Amount)
	require.Equal(t, waffoTestStoreID, result.Metadata["store_id"])
	require.Equal(t, "digital_goods", result.Metadata["tax_category"])
	require.Equal(t, "PAY_0123456789abcdefghijkl", result.Metadata["payment_id"])
}

// TestWaffoQueryOrderRecognizesAnAbsentMerchantOrder keeps an exact external
// order miss distinct from transport and malformed-response failures.
func TestWaffoQueryOrderRecognizesAnAbsentMerchantOrder(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"onetimeOrders":[]}}`))
	}))
	defer server.Close()

	provider, _ := newWaffoTestProvider(t, server)
	_, err := provider.QueryOrder(context.Background(), "tr_not_created")

	require.ErrorIs(t, err, payment.ErrProviderOrderNotFound)
}

// TestWaffoVerifyNotificationRequiresSignedAndConfirmedOrder accepts a signed
// completion only after a merchant query confirms the same payment identity,
// amount, store, product, environment, and tax category.
func TestWaffoVerifyNotificationRequiresSignedAndConfirmedOrder(t *testing.T) {
	t.Parallel()

	var queried atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/graphql" {
			http.NotFound(w, r)
			return
		}
		queried.Store(true)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"onetimeOrders":[{"id":"ORD_0123456789abcdefghijkl","status":"completed","testMode":true,"currency":"USD","orderMerchantExternalId":"tr_merchant_order","priceSnapshot":{"currency":"USD","subtotal":"19.99","total":"21.99","taxCategory":"digital_goods"},"onetimeProduct":{"id":"PROD_0123456789abcdefghijkl"},"payments":[{"id":"PAY_0123456789abcdefghijkl","status":"succeeded","snapshotAmountDetails":{"currency":"USD","subtotal":"19.99","total":"21.99","taxCategory":"digital_goods"}}]}]}}`))
	}))
	defer server.Close()

	provider, webhookPrivateKey := newWaffoTestProvider(t, server)
	payload, signature := signWaffoTestEvent(t, webhookPrivateKey, map[string]any{
		"id":        "evt_1",
		"timestamp": "2099-01-01T00:00:00Z",
		"eventType": "order.completed",
		"eventId":   "PAY_0123456789abcdefghijkl",
		"storeId":   waffoTestStoreID,
		"storeName": "Test Store",
		"mode":      "test",
		"data": map[string]any{
			"orderId":                 "ORD_0123456789abcdefghijkl",
			"orderStatus":             "completed",
			"orderMerchantExternalId": "tr_merchant_order",
			"currency":                "USD",
			"orderMetadata": map[string]string{
				"tokenrouter_provider_instance_id": "17",
				"tokenrouter_product_id":           waffoTestProductID,
				"tokenrouter_currency":             "USD",
				"tokenrouter_tax_category":         "digital_goods",
			},
			"chargedAmount": "21.99",
			"listPrice": map[string]any{
				"total":     "21.99",
				"subtotal":  "19.99",
				"taxAmount": "2.00",
			},
			"paymentId":     "PAY_0123456789abcdefghijkl",
			"paymentStatus": "succeeded",
		},
	})
	notification, err := provider.VerifyNotification(context.Background(), payload, map[string]string{
		"x-waffo-signature": signature,
	})

	require.NoError(t, err)
	require.True(t, queried.Load())
	require.Equal(t, "tr_merchant_order", notification.OrderID)
	require.Equal(t, "PAY_0123456789abcdefghijkl", notification.TradeNo)
	require.Equal(t, 19.99, notification.Amount)
	require.Equal(t, payment.NotificationStatusSuccess, notification.Status)
	require.Equal(t, "test", notification.Metadata["environment"])
	require.Equal(t, "PAY_0123456789abcdefghijkl", notification.Metadata["payment_id"])

	_, err = provider.VerifyNotification(context.Background(), payload, map[string]string{
		"x-waffo-signature": "t=1,v1=invalid",
	})
	require.ErrorContains(t, err, "signature verification failed")
}

// TestWaffoRejectsRefunds sends a refund request directly to the adapter.
// It requires an unsupported result when callers bypass administrator capability
// settings.
func TestWaffoRejectsRefunds(t *testing.T) {
	t.Parallel()

	provider, err := NewWaffo("17", waffoTestConfig(t))
	require.NoError(t, err)

	_, err = provider.Refund(context.Background(), payment.RefundRequest{
		TradeNo: "PAY_0123456789abcdefghijkl",
		Amount:  "19.99",
		Reason:  "test",
	})

	require.ErrorContains(t, err, "not supported")
}

// TestValidateWaffoCheckoutURLRejectsNonProviderDestinations prevents unsafe
// redirect targets from being returned by an otherwise authenticated API.
func TestValidateWaffoCheckoutURLRejectsNonProviderDestinations(t *testing.T) {
	t.Parallel()

	for _, raw := range []string{
		"http://pancake.waffo.ai/checkout",
		"https://waffo.ai.example.com/checkout",
		"https://user@pancake.waffo.ai/checkout",
		"https://pancake.waffo.ai:444/checkout",
		"https://pancake.waffo.ai/checkout?next=https://attacker.example",
		"https://pancake.waffo.ai/checkout#fragment",
		"javascript:alert(1)",
	} {
		t.Run(raw, func(t *testing.T) {
			_, err := validateWaffoCheckoutURL(raw)
			require.Error(t, err)
		})
	}

	validURL, err := validateWaffoCheckoutURL("https://pancake.waffo.ai/checkout")
	require.NoError(t, err)
	require.Equal(t, "https://pancake.waffo.ai/checkout", validURL)
}

// waffoTestConfig creates a complete isolated merchant configuration with a
// generated signing key so tests never depend on live credentials.
func waffoTestConfig(t *testing.T) map[string]string {
	t.Helper()
	privateKey := generateWaffoTestPrivateKey(t)
	return map[string]string{
		"merchantId":  waffoTestMerchantID,
		"privateKey":  privateKey,
		"storeId":     waffoTestStoreID,
		"productId":   waffoTestProductID,
		"currency":    "USD",
		"environment": "test",
		"taxCategory": "digital_goods",
	}
}

// cloneWaffoConfig copies the mutable test configuration before one validation
// case changes a single merchant field.
func cloneWaffoConfig(config map[string]string) map[string]string {
	cloned := make(map[string]string, len(config))
	maps.Copy(cloned, config)
	return cloned
}

// newWaffoTestProvider builds a valid adapter and replaces its API client with a
// trusted local transport and generated webhook verification key.
func newWaffoTestProvider(t *testing.T, server *httptest.Server) (*Waffo, *rsa.PrivateKey) {
	t.Helper()
	config := waffoTestConfig(t)
	webhookPrivateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	webhookPublicKeyDER, err := x509.MarshalPKIXPublicKey(&webhookPrivateKey.PublicKey)
	require.NoError(t, err)
	webhookPublicKey := pem.EncodeToMemory(&pem.Block{
		Type:  "PUBLIC KEY",
		Bytes: webhookPublicKeyDER,
	})
	client, err := pancake.New(pancake.Config{
		MerchantID:       config["merchantId"],
		PrivateKey:       config["privateKey"],
		BaseURL:          server.URL,
		HTTPClient:       server.Client(),
		WebhookPublicKey: pancake.WebhookPublicKeys{Shared: string(webhookPublicKey)},
	})
	require.NoError(t, err)
	provider, err := NewWaffo("17", config)
	require.NoError(t, err)
	provider.client = client
	return provider, webhookPrivateKey
}

// generateWaffoTestPrivateKey returns a fresh PKCS#1 PEM signing key accepted
// by the Pancake SDK constructor.
func generateWaffoTestPrivateKey(t *testing.T) string {
	t.Helper()
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(privateKey),
	}))
}

// signWaffoTestEvent serializes a callback payload and signs its exact bytes
// using the SDK's timestamp-prefixed webhook verification format.
func signWaffoTestEvent(t *testing.T, privateKey *rsa.PrivateKey, event map[string]any) (string, string) {
	t.Helper()
	payload, err := json.Marshal(event)
	require.NoError(t, err)
	timestamp := strconv.FormatInt(time.Now().UnixMilli(), 10)
	hash := sha256.Sum256([]byte(timestamp + "." + string(payload)))
	signatureBytes, err := rsa.SignPKCS1v15(rand.Reader, privateKey, crypto.SHA256, hash[:])
	require.NoError(t, err)
	signature := fmt.Sprintf("t=%s,v1=%s", timestamp, base64.StdEncoding.EncodeToString(signatureBytes))
	return string(payload), signature
}
