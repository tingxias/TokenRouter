package ops

import (
	"strings"

	"github.com/TokenFlux/TokenRouter/internal/settings"
)

// notification_compatibility.go keeps notification-center settings and
// severity helpers available across the upstream settings-reader refactor.

const SettingKeyOpsFeishuNotificationConfig = "ops_feishu_notification_config"

var ErrSettingNotFound = settings.ErrSettingNotFound

// shouldSendOpsAlertByMinSeverity compares a configured channel floor with
// the current alert rule priority. Unknown floors remain permissive to match
// existing email-channel behavior.
func shouldSendOpsAlertByMinSeverity(minSeverity string, ruleSeverity string) bool {
	minSeverity = strings.ToLower(strings.TrimSpace(minSeverity))
	if minSeverity == "" {
		return true
	}

	severity := "info"
	switch strings.ToUpper(strings.TrimSpace(ruleSeverity)) {
	case "P0":
		severity = "critical"
	case "P1":
		severity = "warning"
	}

	rank := func(level string) int {
		switch level {
		case "critical":
			return 3
		case "warning":
			return 2
		case "info":
			return 1
		default:
			return 0
		}
	}
	return rank(severity) >= rank(minSeverity)
}
