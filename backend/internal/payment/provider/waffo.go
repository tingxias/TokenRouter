package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"github.com/waffo-com/waffo-pancake-sdk-go"

	"github.com/TokenFlux/TokenRouter/internal/payment"
	"github.com/TokenFlux/TokenRouter/internal/pkg/apperror"
)

// waffo.go implements one-time Waffo hosted checkout for balance recharge and
// individual TokenRouter subscription purchases. Merchant API-key signing
// creates a hosted session with the local order number as its external identity
// and an order-scoped idempotency key. Subscription renewals remain separate
// purchases; the adapter does not create Waffo recurring subscriptions. The
// returned session ID is deliberately not persisted as a payment trade number:
// Waffo's order/payment IDs differ, while all recovery queries can reliably use
// the merchant external order number.
//
// Payment callbacks are verified from the exact request body and Waffo
// signature header. Signed store, environment, event, product, instance
// metadata, currency, tax category, pre-tax subtotal, tax-inclusive total and
// payment identity are checked before producing a notification. Merchant
// GraphQL reads independently bind the unique order and verify both price
// representations. Ambiguous API outcomes retain the local pending order, and
// refunds remain unsupported.

// The request budget bounds merchant calls, and the default tax category gives
// administrators a valid classification when they omit the optional setting.
const (
	waffoHTTPTimeout    = 15 * time.Second // per merchant API request budget
	waffoDefaultTaxType = "digital_goods"  // default checkout tax classification
)

// Waffo compile-time assignments keep the adapter compatible with payment
// dispatch and saved merchant-identity comparisons.
var (
	_ payment.Provider                 = (*Waffo)(nil)
	_ payment.MerchantIdentityProvider = (*Waffo)(nil)
)

// Waffo creates hosted one-time checkout sessions and verifies merchant-bound
// payment observations for one configured Pancake store and product.
type Waffo struct {
	instanceID  string              // selected TokenRouter provider instance
	client      *pancake.Client     // signed Waffo merchant API client
	merchantID  string              // configured Waffo merchant identity
	storeID     string              // configured Waffo store
	productID   string              // configured one-time product
	currency    string              // normalized checkout currency
	environment pancake.Environment // signature key and expected store mode
	taxCategory pancake.TaxCategory // immutable checkout tax treatment
}

// waffoOrderQuery contains the merchant-scoped one-time order records selected
// by exact external order identity.
type waffoOrderQuery struct {
	OnetimeOrders []waffoOrderRecord `json:"onetimeOrders"` // matching one-time orders
}

// waffoOrderRecord retains the product, price and payment facts needed to
// validate a single merchant order observation.
type waffoOrderRecord struct {
	ID                      string             `json:"id"`                      // provider order identity
	Status                  string             `json:"status"`                  // provider order state
	TestMode                bool               `json:"testMode"`                // test or production marker
	Currency                string             `json:"currency"`                // order currency
	OrderMerchantExternalID *string            `json:"orderMerchantExternalId"` // merchant-owned order identity
	PriceSnapshot           waffoPriceSnapshot `json:"priceSnapshot"`           // locked order price and tax
	OnetimeProduct          struct {
		ID string `json:"id"` // configured one-time product identity
	} `json:"onetimeProduct"` // product selected by the cashier
	Payments []waffoPaymentQuery `json:"payments"` // payment attempts attached to the order
}

// waffoPriceSnapshot carries the pre-tax subtotal, tax-inclusive total, and tax
// classification the merchant locked into the one-time order or payment.
type waffoPriceSnapshot struct {
	Currency    string `json:"currency"`    // price snapshot currency
	Subtotal    string `json:"subtotal"`    // pre-tax merchant price
	Total       string `json:"total"`       // tax-inclusive expected payment
	TaxCategory string `json:"taxCategory"` // locked tax classification
}

// waffoPaymentQuery retains the successful payment identity and its locked
// price facts from the merchant GraphQL response.
type waffoPaymentQuery struct {
	ID                    string             `json:"id"`                    // provider payment identity
	Status                string             `json:"status"`                // provider payment state
	SnapshotAmountDetails waffoPriceSnapshot `json:"snapshotAmountDetails"` // payment amount and tax
}

// NewWaffo validates a complete one-time merchant configuration before
// publishing the adapter. Credentials and merchant IDs are constructor-owned,
// the SDK parses the private key eagerly, and webhook signatures use the SDK's
// environment-specific Waffo public keys.
func NewWaffo(instanceID string, config map[string]string) (*Waffo, error) {
	merchantID := strings.TrimSpace(config["merchantId"])
	privateKey := strings.TrimSpace(config["privateKey"])
	storeID := strings.TrimSpace(config["storeId"])
	productID := strings.TrimSpace(config["productId"])
	if merchantID == "" || privateKey == "" || storeID == "" || productID == "" {
		return nil, fmt.Errorf("waffo merchantId, privateKey, storeId, and productId are required")
	}

	currency, err := payment.NormalizePaymentCurrency(config["currency"])
	if err != nil {
		return nil, fmt.Errorf("waffo currency: %w", err)
	}
	if !waffoCurrencySupported(currency) {
		return nil, fmt.Errorf("waffo currency must be one of CNY, EUR, GBP, HKD, JPY, or USD")
	}
	if !waffoShortIDMatches(storeID, "STO") {
		return nil, fmt.Errorf("waffo storeId must use the Waffo STO_ identifier format")
	}
	if !waffoShortIDMatches(productID, "PROD") {
		return nil, fmt.Errorf("waffo productId must use the Waffo PROD_ identifier format")
	}
	environment := pancake.Environment(strings.ToLower(strings.TrimSpace(config["environment"])))
	if environment != pancake.EnvironmentTest && environment != pancake.EnvironmentProd {
		return nil, fmt.Errorf("waffo environment must be test or prod")
	}
	taxCategory := pancake.TaxCategory(strings.ToLower(strings.TrimSpace(config["taxCategory"])))
	if !waffoTaxCategorySupported(taxCategory) {
		return nil, fmt.Errorf("waffo taxCategory is not supported")
	}

	httpClient := &http.Client{
		Timeout: waffoHTTPTimeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	client, err := pancake.New(pancake.Config{
		MerchantID: merchantID,
		PrivateKey: privateKey,
		HTTPClient: httpClient,
	})
	if err != nil {
		return nil, fmt.Errorf("waffo merchant client configuration: %w", err)
	}
	return &Waffo{
		instanceID:  strings.TrimSpace(instanceID),
		client:      client,
		merchantID:  merchantID,
		storeID:     storeID,
		productID:   productID,
		currency:    currency,
		environment: environment,
		taxCategory: taxCategory,
	}, nil
}

// Name returns the fixed display label used for this hosted payment adapter.
func (w *Waffo) Name() string { return "Waffo" + " Pancake" }

// ProviderKey returns the exact instance key used by payment routing and
// webhook dispatch.
func (w *Waffo) ProviderKey() string { return payment.TypeWaffo }

// SupportedTypes returns the Waffo hosted checkout payment method.
func (w *Waffo) SupportedTypes() []payment.PaymentType {
	return []payment.PaymentType{payment.TypeWaffo}
}

// MerchantIdentityMetadata returns a fresh non-secret map used by later order
// snapshots. The provider-instance key is validated separately from current
// adapter metadata because it belongs to the saved order binding.
func (w *Waffo) MerchantIdentityMetadata() map[string]string {
	return map[string]string{
		"merchant_id":          w.merchantID,
		"store_id":             w.storeID,
		"product_id":           w.productID,
		"environment":          string(w.environment),
		"currency":             w.currency,
		"tax_category":         string(w.taxCategory),
		"provider_instance_id": w.instanceID,
	}
}

// CreatePayment creates an API-key-authenticated Waffo one-time checkout.
// The local order number is sent both as the merchant external ID and in signed
// metadata; a stable idempotency key lets callers safely retry uncertain
// creation without issuing a second checkout.
func (w *Waffo) CreatePayment(ctx context.Context, req payment.CreatePaymentRequest) (*payment.CreatePaymentResponse, error) {
	orderID := strings.TrimSpace(req.OrderID)
	if orderID == "" {
		return nil, fmt.Errorf("waffo checkout requires a merchant order number")
	}
	if _, err := payment.AmountToMinorUnit(req.Amount, w.currency); err != nil {
		return nil, fmt.Errorf("waffo checkout amount: %w", err)
	}
	if strings.TrimSpace(req.ReturnURL) == "" {
		return nil, fmt.Errorf("waffo checkout requires a return URL")
	}

	metadata := map[string]string{
		"tokenrouter_provider_instance_id": w.instanceID,
		"tokenrouter_product_id":           w.productID,
		"tokenrouter_currency":             w.currency,
		"tokenrouter_tax_category":         string(w.taxCategory),
	}
	session, err := w.client.Checkout.CreateSession(ctx, pancake.CreateCheckoutSessionParams{
		ProductID:               w.productID,
		Currency:                w.currency,
		PriceSnapshot:           &pancake.PriceSnapshot{Amount: strings.TrimSpace(req.Amount), TaxCategory: w.taxCategory},
		SuccessURL:              pancake.Ptr(strings.TrimSpace(req.ReturnURL)),
		BuyerEmail:              optionalWaffoText(req.UserEmail),
		Metadata:                metadata,
		OrderMerchantExternalID: pancake.Ptr(orderID),
	}, pancake.WithIdempotencyKey(waffoIdempotencyKey(orderID)))
	if err != nil {
		return nil, apperror.ServiceUnavailable(payment.CodePaymentCreateUnconfirmed, "waffo checkout creation could not be confirmed").WithCause(err)
	}
	if session == nil {
		return nil, apperror.ServiceUnavailable(payment.CodePaymentCreateUnconfirmed, "waffo checkout creation could not be confirmed")
	}
	checkoutURL, err := validateWaffoCheckoutURL(session.CheckoutURL)
	if err != nil || strings.TrimSpace(session.SessionID) == "" {
		if err == nil {
			err = fmt.Errorf("waffo checkout response is missing a session identity")
		}
		return nil, apperror.ServiceUnavailable(payment.CodePaymentCreateUnconfirmed, "waffo checkout creation could not be confirmed").WithCause(err)
	}
	expiresAt, _ := time.Parse(time.RFC3339, strings.TrimSpace(session.ExpiresAt))
	return &payment.CreatePaymentResponse{
		PayURL:    checkoutURL,
		Currency:  w.currency,
		ExpiresAt: expiresAt,
	}, nil
}

// QueryOrder resolves the unique one-time order by merchant external identity.
// GraphQL errors, ambiguous/missing results, and inconsistent binding metadata
// remain errors so lifecycle recovery cannot mistake an unknown order for an
// unpaid or successful payment.
func (w *Waffo) QueryOrder(ctx context.Context, tradeNo string) (*payment.QueryOrderResponse, error) {
	orderRef := strings.TrimSpace(tradeNo)
	if orderRef == "" {
		return nil, fmt.Errorf("waffo order reference is required")
	}

	result, err := pancake.GraphQLQuery[waffoOrderQuery](ctx, w.client, pancake.GraphQLParams{
		Query: `query ($storeId: String!, $ref: String!) {
			onetimeOrders(storeId: $storeId, limit: 2, filter: { orderMerchantExternalId: { eq: $ref } }) {
				id status testMode currency orderMerchantExternalId
				priceSnapshot { currency subtotal total taxCategory }
				onetimeProduct { id }
				payments { id status snapshotAmountDetails { currency subtotal total taxCategory } }
			}
		}`,
		Variables: map[string]any{"storeId": w.storeID, "ref": orderRef},
	})
	if err != nil {
		return nil, fmt.Errorf("waffo order query: %w", err)
	}
	if len(result.Errors) > 0 {
		return nil, fmt.Errorf("waffo order query returned GraphQL errors: %s", result.Errors[0].Message)
	}
	if len(result.Data.OnetimeOrders) == 0 {
		return nil, payment.ErrProviderOrderNotFound
	}
	if len(result.Data.OnetimeOrders) != 1 {
		return nil, fmt.Errorf("waffo order query returned multiple matching orders")
	}
	record := result.Data.OnetimeOrders[0]
	if record.OrderMerchantExternalID == nil || *record.OrderMerchantExternalID != orderRef {
		return nil, fmt.Errorf("waffo order external identity mismatch")
	}
	if record.TestMode != (w.environment == pancake.EnvironmentTest) {
		return nil, fmt.Errorf("waffo order environment mismatch")
	}
	if !strings.EqualFold(record.Currency, w.currency) ||
		record.OnetimeProduct.ID != w.productID ||
		!strings.EqualFold(record.PriceSnapshot.Currency, w.currency) ||
		!strings.EqualFold(record.PriceSnapshot.TaxCategory, string(w.taxCategory)) {
		return nil, fmt.Errorf("waffo order does not match configured store, product, currency, or tax category")
	}
	amount, err := decimal.NewFromString(strings.TrimSpace(record.PriceSnapshot.Subtotal))
	if err != nil || !amount.IsPositive() {
		return nil, fmt.Errorf("waffo order has an invalid price snapshot subtotal")
	}
	orderTotal, totalErr := decimal.NewFromString(strings.TrimSpace(record.PriceSnapshot.Total))
	if totalErr != nil || orderTotal.LessThan(amount) {
		return nil, fmt.Errorf("waffo order has an invalid tax-inclusive price snapshot total")
	}
	metadata := w.MerchantIdentityMetadata()
	metadata["order_total"] = orderTotal.String()
	switch record.Status {
	case string(pancake.OnetimeOrderStatusPending):
		return &payment.QueryOrderResponse{
			Status: payment.ProviderStatusPending, Amount: amount.InexactFloat64(), Metadata: metadata,
		}, nil
	case string(pancake.OnetimeOrderStatusCanceled):
		return &payment.QueryOrderResponse{
			Status: payment.ProviderStatusFailed, Amount: amount.InexactFloat64(), Metadata: metadata,
		}, nil
	case string(pancake.OnetimeOrderStatusCompleted):
		var succeeded *waffoPaymentQuery
		for index := range record.Payments {
			if record.Payments[index].Status != string(pancake.PaymentStatusSucceeded) {
				continue
			}
			if succeeded != nil {
				return nil, fmt.Errorf("waffo order has multiple successful payments")
			}
			succeeded = &record.Payments[index]
		}
		if succeeded == nil || strings.TrimSpace(succeeded.ID) == "" {
			return nil, fmt.Errorf("waffo completed order has no successful payment")
		}
		paymentAmount := succeeded.SnapshotAmountDetails.Subtotal
		if strings.TrimSpace(paymentAmount) == "" {
			paymentAmount = record.PriceSnapshot.Subtotal
		}
		paymentTotal, totalErr := decimal.NewFromString(strings.TrimSpace(succeeded.SnapshotAmountDetails.Total))
		parsedPaymentAmount, err := decimal.NewFromString(strings.TrimSpace(paymentAmount))
		if totalErr != nil || paymentTotal.LessThan(amount) || !paymentTotal.Equal(orderTotal) ||
			err != nil || !parsedPaymentAmount.Equal(amount) ||
			!strings.EqualFold(succeeded.SnapshotAmountDetails.Currency, w.currency) ||
			!strings.EqualFold(succeeded.SnapshotAmountDetails.TaxCategory, string(w.taxCategory)) {
			return nil, fmt.Errorf("waffo successful payment does not match its order price snapshot")
		}
		metadata["payment_id"] = succeeded.ID
		metadata["payment_total"] = paymentTotal.String()
		return &payment.QueryOrderResponse{
			TradeNo: succeeded.ID, Status: payment.ProviderStatusPaid,
			Amount: parsedPaymentAmount.InexactFloat64(), Metadata: metadata,
		}, nil
	default:
		return nil, fmt.Errorf("waffo order has unsupported status %q", record.Status)
	}
}

// VerifyNotification authenticates the original Waffo callback body and checks
// its envelope and paid-order fields. Only order.completed creates a payment
// notification; other valid events are acknowledged as irrelevant.
func (w *Waffo) VerifyNotification(ctx context.Context, rawBody string, headers map[string]string) (*payment.PaymentNotification, error) {
	event, err := w.client.Webhooks.Verify(rawBody, headers["x-waffo-signature"], &pancake.VerifyWebhookOptions{
		Environment: w.environment,
	})
	if err != nil {
		return nil, fmt.Errorf("waffo webhook signature verification failed: %w", err)
	}
	if event.StoreID != w.storeID || event.Mode != w.environment {
		return nil, fmt.Errorf("waffo webhook store or environment does not match this provider")
	}
	if event.EventType != string(pancake.WebhookEventTypeOrderCompleted) {
		return nil, nil
	}

	var data pancake.WebhookEventData
	if err := json.Unmarshal(event.Data, &data); err != nil {
		return nil, fmt.Errorf("decode waffo order.completed data: %w", err)
	}
	if data.OrderMerchantExternalID == nil || strings.TrimSpace(*data.OrderMerchantExternalID) == "" {
		return nil, fmt.Errorf("waffo callback is missing the merchant order identity")
	}
	if data.OrderMetadata["tokenrouter_provider_instance_id"] != w.instanceID ||
		data.OrderMetadata["tokenrouter_product_id"] != w.productID ||
		!strings.EqualFold(data.OrderMetadata["tokenrouter_currency"], w.currency) ||
		!strings.EqualFold(data.OrderMetadata["tokenrouter_tax_category"], string(w.taxCategory)) {
		return nil, fmt.Errorf("waffo callback instance or product metadata mismatch")
	}
	if data.PaymentStatus == nil || *data.PaymentStatus != string(pancake.PaymentStatusSucceeded) {
		return nil, fmt.Errorf("waffo order.completed callback has no succeeded payment")
	}
	if data.PaymentID == nil || strings.TrimSpace(*data.PaymentID) == "" || data.ListPrice == nil ||
		data.ListPrice.Subtotal == nil || strings.TrimSpace(*data.ListPrice.Subtotal) == "" ||
		strings.TrimSpace(data.ListPrice.Total) == "" {
		return nil, fmt.Errorf("waffo callback is missing payment identity or price snapshot")
	}
	if !strings.EqualFold(data.Currency, w.currency) {
		return nil, fmt.Errorf("waffo callback currency mismatch")
	}
	amount, err := decimal.NewFromString(strings.TrimSpace(*data.ListPrice.Subtotal))
	if err != nil || !amount.IsPositive() {
		return nil, fmt.Errorf("waffo callback has an invalid price snapshot subtotal")
	}
	listTotal, err := decimal.NewFromString(strings.TrimSpace(data.ListPrice.Total))
	if err != nil || listTotal.LessThan(amount) {
		return nil, fmt.Errorf("waffo callback has an invalid tax-inclusive price snapshot total")
	}
	if data.ChargedAmount != nil {
		chargedAmount, parseErr := decimal.NewFromString(strings.TrimSpace(*data.ChargedAmount))
		if parseErr != nil || !chargedAmount.IsPositive() || !chargedAmount.Equal(listTotal) {
			return nil, fmt.Errorf("waffo callback charged amount is invalid")
		}
	}
	query, err := w.QueryOrder(ctx, strings.TrimSpace(*data.OrderMerchantExternalID))
	if err != nil {
		return nil, fmt.Errorf("waffo callback order query failed: %w", err)
	}
	if query.Status != payment.ProviderStatusPaid ||
		query.TradeNo != strings.TrimSpace(*data.PaymentID) ||
		!decimal.NewFromFloat(query.Amount).Equal(amount) ||
		query.Metadata["order_total"] != listTotal.String() ||
		query.Metadata["payment_total"] != listTotal.String() {
		return nil, fmt.Errorf("waffo callback does not match the confirmed order payment")
	}

	metadata := query.Metadata
	metadata["payment_id"] = strings.TrimSpace(*data.PaymentID)
	return &payment.PaymentNotification{
		TradeNo:  strings.TrimSpace(*data.PaymentID),
		OrderID:  strings.TrimSpace(*data.OrderMerchantExternalID),
		Amount:   query.Amount,
		Status:   payment.NotificationStatusSuccess,
		RawData:  rawBody,
		Metadata: metadata,
	}, nil
}

// Refund rejects every refund request because Waffo refunds are not exposed by
// this one-time checkout integration. The configuration API hides and rejects
// both automatic and user-initiated refund flags as well.
func (w *Waffo) Refund(context.Context, payment.RefundRequest) (*payment.RefundResponse, error) {
	return nil, fmt.Errorf("waffo refunds are not supported")
}

// waffoTaxCategorySupported checks the enum values accepted by the installed
// Pancake SDK before the provider instance can be enabled.
func waffoTaxCategorySupported(category pancake.TaxCategory) bool {
	switch category {
	case pancake.TaxCategoryDigitalGoods,
		pancake.TaxCategorySaaS,
		pancake.TaxCategorySoftware,
		pancake.TaxCategoryEbook,
		pancake.TaxCategoryOnlineCourse,
		pancake.TaxCategoryConsulting,
		pancake.TaxCategoryProfessionalService:
		return true
	default:
		return false
	}
}

// waffoCurrencySupported restricts checkout to currencies currently supported
// by the hosted one-time cashier and exposed in the administrator editor.
func waffoCurrencySupported(currency string) bool {
	switch currency {
	case "CNY", "EUR", "GBP", "HKD", "JPY", "USD":
		return true
	default:
		return false
	}
}

// waffoShortIDMatches validates the SDK's base62 short identifier shape for a
// Waffo store or product before publishing an enabled adapter.
func waffoShortIDMatches(value, prefix string) bool {
	identifierPrefix := prefix + "_"
	if !strings.HasPrefix(value, identifierPrefix) {
		return false
	}
	suffix := strings.TrimPrefix(value, identifierPrefix)
	if len(suffix) != 22 {
		return false
	}
	for _, char := range suffix {
		if char >= '0' && char <= '9' || char >= 'A' && char <= 'Z' || char >= 'a' && char <= 'z' {
			continue
		}
		return false
	}
	return true
}

// optionalWaffoText returns a trimmed pointer only when the supplied text is
// nonblank, keeping optional buyer fields absent instead of sending empty data.
func optionalWaffoText(value string) *string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return &value
}

// waffoIdempotencyKey hashes the merchant order number into a provider-safe,
// deterministic key that stays within Waffo's allowed character set and size.
func waffoIdempotencyKey(orderID string) string {
	sum := sha256.Sum256([]byte(orderID))
	return "tokenrouter-waffo-" + hex.EncodeToString(sum[:])
}

// validateWaffoCheckoutURL accepts HTTPS checkout destinations within the
// Waffo-owned domain on the standard port, rejecting query and fragment data.
func validateWaffoCheckoutURL(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", err
	}
	host := strings.ToLower(parsed.Hostname())
	port := parsed.Port()
	if !strings.EqualFold(parsed.Scheme, "https") ||
		parsed.User != nil ||
		parsed.RawQuery != "" ||
		parsed.Fragment != "" ||
		port != "" && port != "443" ||
		host != "waffo.ai" && !strings.HasSuffix(host, ".waffo.ai") {
		return "", fmt.Errorf("waffo checkout URL is not an HTTPS Waffo destination")
	}
	return parsed.String(), nil
}
