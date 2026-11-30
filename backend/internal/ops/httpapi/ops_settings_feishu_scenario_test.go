package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// ops_settings_feishu_scenario_test.go verifies Feishu configuration and test
// message routes without sending network traffic.
// The test router exercises the actual strict binding and response projection;
// an injected sender captures saved values and can return credential-bearing
// failures to prove handlers keep those values out of responses.

// opsFeishuHandlerSender records test delivery and returns a selected result.
type opsFeishuHandlerSender struct {
	calls      int    // number of send attempts
	webhookURL string // captured saved endpoint
	signSecret string // captured saved signature secret
	message    string // captured test content
	err        error  // configured sender failure
}

// Send captures the supplied saved configuration before returning its fixture result.
func (s *opsFeishuHandlerSender) Send(_ context.Context, webhookURL, signSecret, message string) error {
	s.calls++
	s.webhookURL = webhookURL
	s.signSecret = signSecret
	s.message = message
	return s.err
}

// TestFeishuNotificationHandlersHideCredentialsAndTestSavedConfig configures a
// sender, reads its safe view, and sends a saved-config test through HTTP.
func TestFeishuNotificationHandlersHideCredentialsAndTestSavedConfig(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service := newRuntimeOpsService(t)
	sender := &opsFeishuHandlerSender{}
	service.SetFeishuWebhookSender(sender)
	handler := NewOpsHandler(service, OpsWSOptions{})
	router := gin.New()
	router.GET("/config", handler.GetFeishuNotificationConfig)
	router.PUT("/config", handler.UpdateFeishuNotificationConfig)
	router.POST("/test", handler.TestFeishuNotification)

	webhookURL := "https://open.feishu.cn/open-apis/bot/v2/hook/webhookToken123"
	signSecret := "signature-secret"
	update := httptest.NewRecorder()
	request := httptest.NewRequest(
		http.MethodPut,
		"/config",
		strings.NewReader(`{"enabled":true,"min_severity":"warning","webhook_url":"`+webhookURL+`","sign_secret":"`+signSecret+`"}`),
	)
	request.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(update, request)
	require.Equal(t, http.StatusOK, update.Code, update.Body.String())
	require.NotContains(t, update.Body.String(), webhookURL)
	require.NotContains(t, update.Body.String(), signSecret)

	read := httptest.NewRecorder()
	router.ServeHTTP(read, httptest.NewRequest(http.MethodGet, "/config", nil))
	require.Equal(t, http.StatusOK, read.Code, read.Body.String())
	require.NotContains(t, read.Body.String(), webhookURL)
	require.NotContains(t, read.Body.String(), signSecret)
	require.Contains(t, read.Body.String(), `"webhook_configured":true`)

	test := httptest.NewRecorder()
	router.ServeHTTP(test, httptest.NewRequest(http.MethodPost, "/test", nil))
	require.Equal(t, http.StatusOK, test.Code, test.Body.String())
	require.Equal(t, 1, sender.calls)
	require.Equal(t, webhookURL, sender.webhookURL)
	require.Equal(t, signSecret, sender.signSecret)
	require.Contains(t, sender.message, "test message")

	sender.err = errors.New(webhookURL)
	failedTest := httptest.NewRecorder()
	router.ServeHTTP(failedTest, httptest.NewRequest(http.MethodPost, "/test", nil))
	require.Equal(t, http.StatusBadGateway, failedTest.Code)
	require.NotContains(t, failedTest.Body.String(), webhookURL)
}

// TestUpdateFeishuNotificationConfigRejectsUnknownFields keeps strict request
// decoding from silently accepting misspelled credential controls.
func TestUpdateFeishuNotificationConfigRejectsUnknownFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler := NewOpsHandler(newRuntimeOpsService(t), OpsWSOptions{})
	router := gin.New()
	router.PUT("/config", handler.UpdateFeishuNotificationConfig)

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(`{"enabled":false,"secret":true}`))
	request.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(recorder, request)
	require.Equal(t, http.StatusBadRequest, recorder.Code)
}
