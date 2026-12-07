package media

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/gateway/session/testkit"
)

// TestSeedanceBindingUsesSelectionAffinity verifies that saved task ownership
// and later OpenAI provider selection read the same group-scoped affinity key.
func TestSeedanceBindingUsesSelectionAffinity(t *testing.T) {
	ctx := context.Background()
	cache := &testkit.StickyCache{}
	tasks := NewVideoTasks(cache, nil, VideoOptions{})
	groupID := int64(9)

	require.NoError(t, tasks.BindSeedanceVideoRequestProvider(ctx, &groupID, "task-42", 2, 3, 15))

	sessionHash := SeedanceMediaVideoRequestSessionHash("task-42", 2, 3)
	require.Equal(t, GrokMediaVideoRequestSessionHash(SeedanceTaskCacheID("task-42"), 2, 3), sessionHash)
	require.Equal(t, int64(15), cache.SessionBindings[videoSessionCacheKey(sessionHash)])
	require.NotEqual(t, SeedanceTaskCacheID("task-42"), SeedanceTaskCacheID("seedance:task-42"))
	require.NotEqual(t, StableSeedanceVideoBillingRequestID("task-42"), StableSeedanceVideoBillingRequestID("seedance-video:task-42"))
}
