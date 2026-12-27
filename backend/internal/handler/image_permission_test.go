//go:build unit

package handler

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestImageGenerationPermissionDenied(t *testing.T) {
	t.Parallel()

	groupID := int64(1)
	disabled := &service.Group{ID: groupID, Platform: service.PlatformAnthropic, AllowImageGeneration: false}
	enabled := &service.Group{ID: groupID, Platform: service.PlatformOpenAI, AllowImageGeneration: true}

	require.True(t, imageGenerationPermissionDenied(&service.APIKey{Group: disabled}))
	require.False(t, imageGenerationPermissionDenied(&service.APIKey{Group: enabled}))
	require.False(t, imageGenerationPermissionDenied(nil))

	// 智能路由密钥的主分组可能是 Anthropic 等非生图分组，权限由候选选组过滤，
	// 不能在这里直接拒绝。
	smartKey := &service.APIKey{
		GroupID:             &groupID,
		Group:               disabled,
		SmartRoutingEnabled: true,
		RouteGroupIDs:       []int64{1, 2},
	}
	require.False(t, imageGenerationPermissionDenied(smartKey))
}

func TestAsyncImageSubmitPlatform(t *testing.T) {
	t.Parallel()

	platform, ok := asyncImageSubmitPlatform("application/json", []byte(`{"model":"gpt-image-2.5-flare","prompt":"cat"}`))
	require.True(t, ok)
	require.Equal(t, service.PlatformOpenAI, platform)

	platform, ok = asyncImageSubmitPlatform("application/json", []byte(`{"model":"grok-imagine-image","prompt":"cat"}`))
	require.True(t, ok)
	require.Equal(t, service.PlatformGrok, platform)

	platform, ok = asyncImageSubmitPlatform("application/json", []byte(`{"model":"custom-image-alias","prompt":"cat"}`))
	require.True(t, ok)
	require.Equal(t, service.PlatformOpenAI, platform)

	_, ok = asyncImageSubmitPlatform("application/json", []byte(`{"model":"gemini-2.5-flash-image","prompt":"cat"}`))
	require.False(t, ok)
	_, ok = asyncImageSubmitPlatform("application/json", []byte(`{"model":"claude-sonnet-4-5","prompt":"cat"}`))
	require.False(t, ok)
}
