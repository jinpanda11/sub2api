package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func newRouteGroupTestCache(t *testing.T) (*miniredis.Miniredis, service.GatewayCache) {
	t.Helper()
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return mr, NewGatewayCache(client)
}

func TestGatewayCacheRouteGroupRoundTrip(t *testing.T) {
	_, cache := newRouteGroupTestCache(t)
	bindings, ok := cache.(service.RouteGroupBindingCache)
	require.True(t, ok, "the Redis cache must expose route group bindings")
	deleter, ok := cache.(service.RouteGroupBindingDeleter)
	require.True(t, ok, "the Redis cache must expose route group deletion")
	ctx := context.Background()
	const (
		apiKeyID  = int64(42)
		model     = "claude-sonnet-4-5"
		session   = "route-session"
		groupID   = int64(7)
		bindTTL   = 10 * time.Minute
		otherGID  = int64(8)
		missingID = int64(999)
	)

	_, err := bindings.GetRouteGroup(ctx, apiKeyID, model, session)
	require.ErrorIs(t, err, service.ErrStickySessionNotFound)

	require.NoError(t, bindings.SetRouteGroup(ctx, apiKeyID, model, session, groupID, bindTTL))
	got, err := bindings.GetRouteGroup(ctx, apiKeyID, model, session)
	require.NoError(t, err)
	require.Equal(t, groupID, got)

	// 不匹配的 CAS 不得删除现有绑定。
	require.NoError(t, deleter.DeleteRouteGroup(ctx, apiKeyID, model, session, otherGID))
	got, err = bindings.GetRouteGroup(ctx, apiKeyID, model, session)
	require.NoError(t, err)
	require.Equal(t, groupID, got)

	// 未命中删除为无操作。
	require.NoError(t, deleter.DeleteRouteGroup(ctx, missingID, model, session, groupID))

	require.NoError(t, deleter.DeleteRouteGroup(ctx, apiKeyID, model, session, groupID))
	_, err = bindings.GetRouteGroup(ctx, apiKeyID, model, session)
	require.ErrorIs(t, err, service.ErrStickySessionNotFound)
}

func TestGatewayCacheRouteGroupTTLExpiry(t *testing.T) {
	mr, cache := newRouteGroupTestCache(t)
	bindings, ok := cache.(service.RouteGroupBindingCache)
	require.True(t, ok)
	ctx := context.Background()
	const (
		apiKeyID = int64(42)
		model    = "claude-sonnet-4-5"
		session  = "ttl-session"
		groupID  = int64(7)
		bindTTL  = 5 * time.Minute
	)

	require.NoError(t, bindings.SetRouteGroup(ctx, apiKeyID, model, session, groupID, bindTTL))
	ttl := mr.TTL(buildRouteGroupKey(apiKeyID, model, session))
	require.Greater(t, ttl, bindTTL-time.Minute)
	require.LessOrEqual(t, ttl, bindTTL)

	mr.FastForward(bindTTL + time.Second)
	_, err := bindings.GetRouteGroup(ctx, apiKeyID, model, session)
	require.ErrorIs(t, err, service.ErrStickySessionNotFound)
}

func TestGatewayCacheRouteGroupKeyIsolation(t *testing.T) {
	_, cache := newRouteGroupTestCache(t)
	bindings, ok := cache.(service.RouteGroupBindingCache)
	require.True(t, ok)
	ctx := context.Background()
	const (
		apiKeyID = int64(42)
		otherKey = int64(43)
		model    = "claude-sonnet-4-5"
		otherMod = "claude-haiku-4-5"
		session  = "isolation-session"
		otherSes = "other-session"
		groupID  = int64(7)
		bindTTL  = 10 * time.Minute
	)

	require.NoError(t, bindings.SetRouteGroup(ctx, apiKeyID, model, session, groupID, bindTTL))
	for _, tt := range []struct {
		name      string
		apiKeyID  int64
		model     string
		session   string
		wantFound bool
	}{
		{name: "same key", apiKeyID: apiKeyID, model: model, session: session, wantFound: true},
		{name: "different api key", apiKeyID: otherKey, model: model, session: session},
		{name: "different model", apiKeyID: apiKeyID, model: otherMod, session: session},
		{name: "different session", apiKeyID: apiKeyID, model: model, session: otherSes},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := bindings.GetRouteGroup(ctx, tt.apiKeyID, tt.model, tt.session)
			if !tt.wantFound {
				require.ErrorIs(t, err, service.ErrStickySessionNotFound)
				return
			}
			require.NoError(t, err)
			require.Equal(t, groupID, got)
		})
	}
}

func TestAPIKeyCacheDeleteRouteGroupsByAPIKey(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	cache := NewGatewayCache(client)
	bindings, ok := cache.(service.RouteGroupBindingCache)
	require.True(t, ok)
	invalidator, ok := NewAPIKeyCache(client).(service.RouteGroupBindingInvalidator)
	require.True(t, ok, "the API key cache must expose route group binding invalidation")

	ctx := context.Background()
	const (
		apiKeyID = int64(42)
		otherKey = int64(43)
		model    = "claude-sonnet-4-5"
		session  = "invalidate-session"
		groupID  = int64(7)
		bindTTL  = 10 * time.Minute
	)
	require.NoError(t, bindings.SetRouteGroup(ctx, apiKeyID, model, session, groupID, bindTTL))
	require.NoError(t, bindings.SetRouteGroup(ctx, apiKeyID, model, "second-session", groupID, bindTTL))
	require.NoError(t, bindings.SetRouteGroup(ctx, otherKey, model, session, groupID, bindTTL))

	require.NoError(t, invalidator.DeleteRouteGroupsByAPIKey(ctx, apiKeyID))

	_, err := bindings.GetRouteGroup(ctx, apiKeyID, model, session)
	require.ErrorIs(t, err, service.ErrStickySessionNotFound)
	_, err = bindings.GetRouteGroup(ctx, apiKeyID, model, "second-session")
	require.ErrorIs(t, err, service.ErrStickySessionNotFound)
	got, err := bindings.GetRouteGroup(ctx, otherKey, model, session)
	require.NoError(t, err)
	require.Equal(t, groupID, got)
}

func TestGatewayCacheRouteGroupParameterGuards(t *testing.T) {
	_, cache := newRouteGroupTestCache(t)
	bindings, ok := cache.(service.RouteGroupBindingCache)
	require.True(t, ok)
	deleter, ok := cache.(service.RouteGroupBindingDeleter)
	require.True(t, ok)
	ctx := context.Background()
	const (
		apiKeyID = int64(42)
		model    = "claude-sonnet-4-5"
		session  = "guard-session"
		groupID  = int64(7)
		bindTTL  = 10 * time.Minute
	)

	// 零值 gatewayCache（c == nil 与 c.rdb == nil）必须拒绝，不得 panic。
	var nilCache *gatewayCache
	unavailableCaches := []*gatewayCache{nilCache, {}}
	for _, c := range unavailableCaches {
		_, err := c.GetRouteGroup(ctx, apiKeyID, model, session)
		require.Error(t, err)
		require.NotErrorIs(t, err, service.ErrStickySessionNotFound)
		require.Error(t, c.SetRouteGroup(ctx, apiKeyID, model, session, groupID, bindTTL))
		require.NoError(t, c.DeleteRouteGroup(ctx, apiKeyID, model, session, groupID))
	}

	// 非法参数不得写入或读取。
	require.Error(t, bindings.SetRouteGroup(ctx, 0, model, session, groupID, bindTTL))
	require.Error(t, bindings.SetRouteGroup(ctx, -1, model, session, groupID, bindTTL))
	require.Error(t, bindings.SetRouteGroup(ctx, apiKeyID, model, "", groupID, bindTTL))
	_, err := bindings.GetRouteGroup(ctx, 0, model, session)
	require.ErrorIs(t, err, service.ErrStickySessionNotFound)
	_, err = bindings.GetRouteGroup(ctx, apiKeyID, model, "")
	require.ErrorIs(t, err, service.ErrStickySessionNotFound)
	require.NoError(t, deleter.DeleteRouteGroup(ctx, 0, model, session, groupID))
	require.NoError(t, deleter.DeleteRouteGroup(ctx, apiKeyID, model, "", groupID))

	// 非正 TTL 不得写成永不过期。
	require.Error(t, bindings.SetRouteGroup(ctx, apiKeyID, model, session, groupID, 0))
	require.Error(t, bindings.SetRouteGroup(ctx, apiKeyID, model, session, groupID, -time.Second))
	_, err = bindings.GetRouteGroup(ctx, apiKeyID, model, session)
	require.ErrorIs(t, err, service.ErrStickySessionNotFound)
}
