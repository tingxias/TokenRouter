package httpapi

import (
	"net/http"
	"strings"
)

// IsVideoTaskOwnerOperation reports requests that operate on a saved Grok or
// Seedance video task. These requests use task ownership to restore their
// provider and do not require a new-model selection.
func IsVideoTaskOwnerOperation(method, path string) bool {
	if IsGrokVideoTaskRead(method, path) {
		return true
	}
	if method != http.MethodGet && method != http.MethodDelete {
		return false
	}
	cleanPath := strings.TrimRight(path, "/")
	const taskPath = "/contents/generations/tasks/"
	for _, prefix := range []string{"/api/v3" + taskPath, "/v3" + taskPath, "/v1" + taskPath} {
		if !strings.HasPrefix(cleanPath, prefix) {
			continue
		}
		taskID := strings.TrimPrefix(cleanPath, prefix)
		return strings.TrimSpace(taskID) != "" && !strings.Contains(taskID, "/")
	}
	return false
}
