//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestSettingService_PublicCanvasURLAndFrameSrcOrigin(t *testing.T) {
	svc := NewSettingService(
		&settingPublicRepoStub{values: map[string]string{}},
		&config.Config{Server: config.ServerConfig{CanvasURL: "https://canvas.xiaoqie.xyz/"}},
	)
	public, err := svc.GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, "https://canvas.xiaoqie.xyz", public.CanvasURL)

	origins, err := svc.GetFrameSrcOrigins(context.Background())
	require.NoError(t, err)
	require.Contains(t, origins, "https://canvas.xiaoqie.xyz")
}

func TestSettingService_PublicCanvasURLDefaultSameOrigin(t *testing.T) {
	svc := NewSettingService(
		&settingPublicRepoStub{values: map[string]string{}},
		&config.Config{Server: config.ServerConfig{CanvasURL: "/canvas"}},
	)
	public, err := svc.GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, "/canvas", public.CanvasURL)

	origins, err := svc.GetFrameSrcOrigins(context.Background())
	require.NoError(t, err)
	require.NotContains(t, origins, "/canvas")
}
