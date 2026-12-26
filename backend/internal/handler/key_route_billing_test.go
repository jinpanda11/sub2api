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
	resolveErr   error
}

func (g *keyRouteBillingTestGateway) RebindKeyRouteProfitControl(ctx context.Context, _ *int64) context.Context {
	g.rebindCalls++
	return context.WithValue(ctx, keyRouteBillingTestContextKey{}, "rebound")
}

func (g *keyRouteBillingTestGateway) ResolveAPIKeyRouteSubscription(_ context.Context, _ *service.APIKey, _ *service.UserSubscription) (*service.UserSubscription, error) {
	g.resolveCalls++
	if g.resolveErr != nil {
		return nil, g.resolveErr
	}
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

// ── bindSelectedKeyRoute：集中化切组 ──────────────────────────────────────────

type keyRouteBindingTestGateway struct {
	keyRouteBillingTestGateway
	mappingCalls int
	mapping      service.ChannelMappingResult
}

func (g *keyRouteBindingTestGateway) ResolveChannelMappingAndRestrict(_ context.Context, _ *int64, model string) (service.ChannelMappingResult, bool) {
	g.mappingCalls++
	return g.mapping, true
}

func newKeyRouteBindingTestKey(selectedID int64) *service.APIKey {
	group := &service.Group{ID: selectedID, Status: service.StatusActive, Platform: service.PlatformOpenAI}
	return &service.APIKey{
		ID:                  7,
		UserID:              9,
		User:                &service.User{ID: 9, Status: service.StatusActive},
		GroupID:             &group.ID,
		Group:               group,
		RouteGroupIDs:       []int64{1, selectedID},
		SmartRoutingEnabled: true,
		Status:              service.StatusActive,
	}
}

func TestBindSelectedKeyRouteMemoizesAppliedGroup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Request = c.Request.WithContext(withInflightReservationBox(c.Request.Context(), &inflightReservationBox{}))

	selectedID := int64(2)
	key := newKeyRouteBindingTestKey(selectedID)
	sub := &service.UserSubscription{ID: 11, UserID: 9, GroupID: selectedID, Status: service.SubscriptionStatusActive,
		StartsAt: time.Now().Add(-time.Hour), ExpiresAt: time.Now().Add(time.Hour)}
	gateway := &keyRouteBindingTestGateway{
		keyRouteBillingTestGateway: keyRouteBillingTestGateway{sub: sub},
		mapping:                    service.ChannelMappingResult{Mapped: true, MappedModel: "upstream"},
	}
	applied := int64(1) // entry group's mapping is in use
	checked := map[int64]struct{}{1: {}}

	binding, err := bindSelectedKeyRoute(c, gateway, nil, key, nil, checked, &applied, "alias", true, service.InflightEstimateRequest{})
	require.NoError(t, err)
	require.True(t, binding.GroupChanged)
	require.Same(t, sub, binding.Subscription)
	require.True(t, binding.Mapping.Mapped)
	require.Equal(t, int64(selectedID), applied)
	require.Equal(t, 1, gateway.mappingCalls)

	// Same group again (retry with an already-applied switch): the profit gate and
	// subscription are always restored (failover A -> B -> A), but the mapping is
	// not re-resolved and GroupChanged stays false.
	binding, err = bindSelectedKeyRoute(c, gateway, nil, key, binding.Subscription, checked, &applied, "alias", true, service.InflightEstimateRequest{})
	require.NoError(t, err)
	require.False(t, binding.GroupChanged)
	require.Equal(t, 1, gateway.mappingCalls)
	require.Equal(t, 2, gateway.resolveCalls)
	require.Equal(t, 2, gateway.rebindCalls)
}

func TestBindSelectedKeyRouteSkipsMappingWhenTargetNotRequested(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Request = c.Request.WithContext(withInflightReservationBox(c.Request.Context(), &inflightReservationBox{}))

	key := newKeyRouteBindingTestKey(2)
	gateway := &keyRouteBindingTestGateway{keyRouteBillingTestGateway: keyRouteBillingTestGateway{}}
	applied := int64(1)

	// Callers that derive their own forward mapping pass mappingTarget=false.
	binding, err := bindSelectedKeyRoute(c, gateway, nil, key, nil, nil, &applied, "alias", false, service.InflightEstimateRequest{})
	require.NoError(t, err)
	require.True(t, binding.GroupChanged)
	require.Zero(t, gateway.mappingCalls)
	require.Equal(t, int64(2), applied)
}

func TestBindSelectedKeyRoutePropagatesBillingError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

	key := newKeyRouteBindingTestKey(2)
	gateway := &keyRouteBindingTestGateway{
		keyRouteBillingTestGateway: keyRouteBillingTestGateway{resolveErr: service.ErrSubscriptionInvalid},
	}
	applied := int64(1)
	_, err := bindSelectedKeyRoute(c, gateway, nil, key, nil, nil, &applied, "alias", true, service.InflightEstimateRequest{})
	require.ErrorIs(t, err, service.ErrSubscriptionInvalid)
	require.Equal(t, int64(1), applied, "failed binding must not advance the applied group")
}
