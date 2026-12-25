package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type keyRouteBillingTestContextKey struct{}

type keyRouteBillingTestGateway struct {
	resolveCalls int
	rebindCalls  int
	sub          *service.UserSubscription
}

func (g *keyRouteBillingTestGateway) RebindKeyRouteProfitControl(ctx context.Context, _ *int64) context.Context {
	g.rebindCalls++
	return context.WithValue(ctx, keyRouteBillingTestContextKey{}, "rebound")
}

func (g *keyRouteBillingTestGateway) ResolveAPIKeyRouteSubscription(_ context.Context, _ *service.APIKey, _ *service.UserSubscription) (*service.UserSubscription, error) {
	g.resolveCalls++
	return g.sub, nil
}

func TestSyncSelectedKeyRouteBillingRebindsOncePerSelectedGroup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

	primaryID, selectedID := int64(1), int64(2)
	key := &service.APIKey{
		ID:                  7,
		UserID:              9,
		GroupID:             &selectedID,
		Group:               &service.Group{ID: selectedID, Status: service.StatusActive, Platform: service.PlatformOpenAI},
		RouteGroupIDs:       []int64{primaryID, selectedID},
		SmartRoutingEnabled: true,
	}
	sub := &service.UserSubscription{ID: 11, UserID: 9, GroupID: selectedID, Status: service.SubscriptionStatusActive, StartsAt: time.Now().Add(-time.Hour), ExpiresAt: time.Now().Add(time.Hour)}
	gateway := &keyRouteBillingTestGateway{sub: sub}
	checked := map[int64]struct{}{primaryID: {}}

	got, err := syncSelectedKeyRouteBilling(c, gateway, nil, key, nil, checked)
	require.NoError(t, err)
	require.Same(t, sub, got)
	require.Equal(t, 1, gateway.rebindCalls)
	require.Equal(t, 1, gateway.resolveCalls)
	require.Equal(t, "rebound", c.Request.Context().Value(keyRouteBillingTestContextKey{}))
	require.Contains(t, checked, selectedID)

	// Subsequent attempts always restore the selected group's profit gate and
	// subscription; only the eligibility check is memoized. Failover may switch
	// A -> B -> A, so rebind cannot be skipped by a checked-group cache.
	got, err = syncSelectedKeyRouteBilling(c, gateway, nil, key, got, checked)
	require.NoError(t, err)
	require.Same(t, sub, got)
	require.Equal(t, 2, gateway.rebindCalls)
	require.Equal(t, 2, gateway.resolveCalls)
}

func TestSyncSelectedKeyRouteBillingSkipsNonSmartKey(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

	groupID := int64(1)
	key := &service.APIKey{
		ID:            7,
		UserID:        9,
		GroupID:       &groupID,
		Group:         &service.Group{ID: groupID, Status: service.StatusActive, Platform: service.PlatformOpenAI},
		RouteGroupIDs: []int64{groupID},
	}
	gateway := &keyRouteBillingTestGateway{}
	got, err := syncSelectedKeyRouteBilling(c, gateway, nil, key, nil, nil)
	require.NoError(t, err)
	require.Nil(t, got)
	require.Zero(t, gateway.rebindCalls)
	require.Zero(t, gateway.resolveCalls)
}
