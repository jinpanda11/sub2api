package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

type smartRouteTestGroupRepo struct {
	GroupRepository
	groups map[int64]*Group
}

func (r *smartRouteTestGroupRepo) GetByIDLite(_ context.Context, id int64) (*Group, error) {
	group := r.groups[id]
	if group == nil {
		return nil, ErrGroupNotFound
	}
	return group, nil
}

type smartRouteTestBindings struct {
	bound      map[string]int64
	setCalls   []string
	deleteCall []string
}

func bindingTestKey(apiKeyID int64, model, session string) string {
	return model + "|" + session
}

func (b *smartRouteTestBindings) GetRouteGroup(_ context.Context, apiKeyID int64, model, sessionHash string) (int64, error) {
	if b.bound != nil {
		if groupID, ok := b.bound[bindingTestKey(apiKeyID, normalizeRouteModel(model), sessionHash)]; ok {
			return groupID, nil
		}
	}
	return 0, ErrStickySessionNotFound
}

func (b *smartRouteTestBindings) SetRouteGroup(_ context.Context, apiKeyID int64, model, sessionHash string, groupID int64, _ time.Duration) error {
	if b.bound == nil {
		b.bound = make(map[string]int64)
	}
	b.bound[bindingTestKey(apiKeyID, normalizeRouteModel(model), sessionHash)] = groupID
	b.setCalls = append(b.setCalls, bindingTestKey(apiKeyID, normalizeRouteModel(model), sessionHash))
	return nil
}

func (b *smartRouteTestBindings) DeleteRouteGroup(_ context.Context, apiKeyID int64, model, sessionHash string, expectedGroupID int64) error {
	key := bindingTestKey(apiKeyID, normalizeRouteModel(model), sessionHash)
	if b.bound != nil && b.bound[key] == expectedGroupID {
		delete(b.bound, key)
		b.deleteCall = append(b.deleteCall, key)
	}
	return nil
}

func smartRouteTestGroup(id int64, platform string, rate float64) *Group {
	return &Group{
		ID:             id,
		Platform:       platform,
		Status:         StatusActive,
		Hydrated:       true,
		RateMultiplier: rate,
	}
}

func TestAPIKeyRouteHelpers(t *testing.T) {
	id1, id2 := int64(1), int64(2)
	key := &APIKey{
		GroupID:             &id1,
		RouteGroupIDs:       []int64{id1, 0, id2, id1, -1},
		SmartRoutingEnabled: true,
	}
	require.Equal(t, []int64{id1, id2}, key.CandidateGroupIDs())
	require.Equal(t, 2, key.RouteGroupCount())
	require.True(t, key.IsSmartRouting())
	require.Equal(t, APIKeyRouteModeSmart, key.RouteMode())
	require.True(t, key.UsesRequestTargetPlatform())

	// The switch off collapses every predicate: the candidate list is the bound
	// group only, so a stale multi-group list cannot fan selection out while
	// billing/session state follows one group.
	key.SmartRoutingEnabled = false
	require.Equal(t, []int64{id1}, key.CandidateGroupIDs())
	require.Equal(t, 1, key.RouteGroupCount())
	require.Equal(t, APIKeyRouteModeSingle, key.RouteMode())
	require.False(t, key.UsesRequestTargetPlatform())
	require.False(t, key.IsSmartRouting())

	key.SmartRoutingEnabled = true
	key.RouteGroupIDs = nil
	require.Equal(t, []int64{id1}, key.CandidateGroupIDs())
	require.Equal(t, APIKeyRouteModeSingle, key.RouteMode())
	require.False(t, key.UsesRequestTargetPlatform())

	key.GroupID = nil
	require.Empty(t, key.CandidateGroupIDs())
	require.Equal(t, APIKeyRouteModeNone, key.RouteMode())
	require.False(t, key.IsSmartRouting())

	var nilKey *APIKey
	require.Nil(t, nilKey.CandidateGroupIDs())
	require.Equal(t, APIKeyRouteModeNone, nilKey.RouteMode())
}

func TestWithRequestAPIKeyDynamicGroupContext(t *testing.T) {
	g1 := smartRouteTestGroup(1, PlatformAnthropic, 1)
	g2 := smartRouteTestGroup(2, PlatformOpenAI, 1)
	id1, id2 := int64(1), int64(2)
	key := &APIKey{
		ID:                  7,
		UserID:              9,
		GroupID:             &id1,
		Group:               g1,
		RouteGroupIDs:       []int64{id1, id2},
		SmartRoutingEnabled: true,
	}
	ctx := WithRequestAPIKey(context.Background(), key)
	require.Same(t, key, RequestAPIKeyFromContext(ctx))
	require.Same(t, g1, ctx.Value(ctxkey.Group))

	pricingCtx, pricingAt := WithGatewayTokenRequestPricing(ctx)
	require.False(t, pricingAt.IsZero())
	require.Same(t, g1, pricingCtx.Value(ctxkey.Group))
	require.Same(t, g1, gatewayTokenRequestBillingGroupFromContext(pricingCtx))

	// Smart routing mutates the request-scoped key in place; both the group
	// context and the billing group must follow the selected route group.
	nextID := int64(2)
	key.GroupID = &nextID
	key.Group = g2
	require.Same(t, g2, ctx.Value(ctxkey.Group))
	require.Same(t, g2, pricingCtx.Value(ctxkey.Group))
	require.Same(t, g2, gatewayTokenRequestBillingGroupFromContext(pricingCtx))
	require.Same(t, key, RequestAPIKeyFromContext(pricingCtx))

	// Explicit route contexts (used while selecting a candidate) override the
	// request key's current group.
	g3 := smartRouteTestGroup(3, PlatformGemini, 1)
	id3 := int64(3)
	routed := cloneAPIKeyWithGroupID(key, g3)
	routeCtx := ContextWithAPIKeyRoute(pricingCtx, routed)
	require.Same(t, g3, routeCtx.Value(ctxkey.Group))
	require.Same(t, g3, gatewayTokenRequestBillingGroupFromContext(routeCtx))

	require.Same(t, ctx, ContextWithAPIKeyRoute(ctx, nil))
	mismatched := &APIKey{GroupID: &id3, Group: g1}
	require.Same(t, ctx, ContextWithAPIKeyRoute(ctx, mismatched))
}

func TestGroupPlatformFitsRequest(t *testing.T) {
	require.True(t, groupPlatformFitsRequest(PlatformAnthropic, PlatformAnthropic))
	require.True(t, groupPlatformFitsRequest(PlatformAntigravity, PlatformAnthropic))
	require.True(t, groupPlatformFitsRequest(PlatformAntigravity, PlatformGemini))
	require.True(t, groupPlatformFitsRequest(PlatformComposite, PlatformOpenAI))
	require.True(t, groupPlatformFitsRequest("", PlatformOpenAI))
	require.False(t, groupPlatformFitsRequest(PlatformAnthropic, PlatformOpenAI))
	require.False(t, groupPlatformFitsRequest(PlatformOpenAI, PlatformGemini))
}

func TestGroupUsableForRequestCrossPlatform(t *testing.T) {
	group := smartRouteTestGroup(1, PlatformOpenAI, 1)
	require.True(t, groupUsableForRequest(group, PlatformOpenAI, "gpt-4o"))
	require.False(t, groupUsableForRequest(group, PlatformAnthropic, "claude-sonnet-4"))

	group.Status = StatusDisabled
	require.False(t, groupUsableForRequest(group, PlatformOpenAI, "gpt-4o"))

	restricted := smartRouteTestGroup(2, PlatformOpenAI, 1)
	restricted.ModelAllowlist = GroupModelAllowlist{Enabled: true, Models: []string{"gpt-4o"}}
	require.True(t, groupUsableForRequest(restricted, PlatformOpenAI, "gpt-4o"))
	require.False(t, groupUsableForRequest(restricted, PlatformOpenAI, "gpt-4o-mini"))
}

func TestAPIKeyRouteGroupAllowed(t *testing.T) {
	id := int64(2)
	user := &User{ID: 1, Status: StatusActive, AllowedGroups: []int64{id}}
	group := &Group{ID: id, Status: StatusActive, Platform: PlatformOpenAI, IsExclusive: true}
	key := &APIKey{UserID: user.ID, User: user, GroupID: &id, Group: group}
	require.True(t, apiKeyRouteGroupAllowed(key))

	other := &Group{ID: 3, Status: StatusActive, Platform: PlatformOpenAI, IsExclusive: true}
	key.Group = other
	require.False(t, apiKeyRouteGroupAllowed(key))

	key.Group = &Group{ID: id, Status: StatusActive, Platform: PlatformOpenAI}
	require.True(t, apiKeyRouteGroupAllowed(key))
	key.Group.Status = StatusDisabled
	require.False(t, apiKeyRouteGroupAllowed(key))
}

func TestUpstreamPlatformForModelCrossPlatform(t *testing.T) {
	g1 := smartRouteTestGroup(1, PlatformAnthropic, 1)
	g2 := smartRouteTestGroup(2, PlatformOpenAI, 1)
	id1, id2 := int64(1), int64(2)
	key := &APIKey{
		GroupID:             &id1,
		Group:               g1,
		RouteGroupIDs:       []int64{id1, id2},
		SmartRoutingEnabled: true,
	}
	svc := &GatewayService{groupRepo: &smartRouteTestGroupRepo{groups: map[int64]*Group{id1: g1, id2: g2}}}

	platform, ok := svc.UpstreamPlatformForModel(context.Background(), key, "gpt-4o")
	require.True(t, ok)
	require.Equal(t, PlatformOpenAI, platform)

	platform, ok = svc.UpstreamPlatformForModel(context.Background(), key, "claude-sonnet-4")
	require.True(t, ok)
	require.Equal(t, PlatformAnthropic, platform)

	_, ok = svc.UpstreamPlatformForModel(context.Background(), key, "unknown-model")
	require.False(t, ok)
}

func TestPlanRouteGroupsPrefersCheaperHealthyGroup(t *testing.T) {
	g1 := smartRouteTestGroup(1, PlatformOpenAI, 1)
	g2 := smartRouteTestGroup(2, PlatformOpenAI, 2)
	key := &APIKey{ID: 7, UserID: 9, RouteGroupIDs: []int64{1, 2}}
	deps := routeGroupDeps{
		group: func(id int64) *Group {
			if id == 1 {
				return g1
			}
			return g2
		},
		rate: func(_ int64, _ int64, groupDefault float64) float64 { return groupDefault },
	}
	plan := planRouteGroups(context.Background(), deps, key, key.RouteGroupIDs, "gpt-4o", "")
	require.Equal(t, []int64{1, 2}, plan.Order)

	health := NewRouteGroupHealthTracker()
	for i := 0; i < routeHealthConsecutiveTrip; i++ {
		health.RecordFailure(1, "gpt-4o")
	}
	deps.health = health
	plan = planRouteGroups(context.Background(), deps, key, key.RouteGroupIDs, "gpt-4o", "")
	require.Equal(t, []int64{2, 1}, plan.Order)
}

func TestPlanRouteGroupsDemotesGroupsFailedInRequest(t *testing.T) {
	g1 := smartRouteTestGroup(1, PlatformOpenAI, 1)
	g2 := smartRouteTestGroup(2, PlatformOpenAI, 2)
	key := &APIKey{ID: 7, UserID: 9, RouteGroupIDs: []int64{1, 2}}
	ctx := WithRequestAPIKey(context.Background(), key)
	markRouteGroupFailed(ctx, 1)
	deps := routeGroupDeps{
		group: func(id int64) *Group {
			if id == 1 {
				return g1
			}
			return g2
		},
		rate: func(_ int64, _ int64, groupDefault float64) float64 { return groupDefault },
	}
	plan := planRouteGroups(ctx, deps, key, key.RouteGroupIDs, "gpt-4o", "")
	require.Equal(t, []int64{2, 1}, plan.Order)
}

func TestPlanRouteGroupsHonorsSessionBinding(t *testing.T) {
	g1 := smartRouteTestGroup(1, PlatformOpenAI, 1)
	g2 := smartRouteTestGroup(2, PlatformOpenAI, 2)
	key := &APIKey{ID: 7, UserID: 9, RouteGroupIDs: []int64{1, 2}}
	bindings := &smartRouteTestBindings{bound: map[string]int64{
		bindingTestKey(7, "gpt-4o", "sess"): 2,
	}}
	deps := routeGroupDeps{
		group: func(id int64) *Group {
			if id == 1 {
				return g1
			}
			return g2
		},
		rate:     func(_ int64, _ int64, groupDefault float64) float64 { return groupDefault },
		bindings: bindings,
		ttl:      time.Minute,
	}
	plan := planRouteGroups(context.Background(), deps, key, key.RouteGroupIDs, "gpt-4o", "sess")
	require.Equal(t, int64(2), plan.Bound)
	require.Equal(t, []int64{2, 1}, plan.Order)

	// A new session remembers the group that actually served it.
	newPlan := planRouteGroups(context.Background(), deps, key, key.RouteGroupIDs, "gpt-4o", "new-sess")
	require.Zero(t, newPlan.Bound)
	newPlan.remember(context.Background(), 2)
	require.Contains(t, bindings.setCalls, bindingTestKey(7, "gpt-4o", "new-sess"))
	require.Equal(t, int64(2), bindings.bound[bindingTestKey(7, "gpt-4o", "new-sess")])
}

type smartRouteTestSubRepo struct {
	UserSubscriptionRepository
	sub   *UserSubscription
	err   error
	calls int
}

func (r *smartRouteTestSubRepo) GetActiveByUserIDAndGroupID(_ context.Context, userID, groupID int64) (*UserSubscription, error) {
	r.calls++
	if r.err != nil {
		return nil, r.err
	}
	if r.sub != nil && r.sub.UserID == userID && r.sub.GroupID == groupID {
		return r.sub, nil
	}
	return nil, ErrSubscriptionNotFound
}

func TestResolveAPIKeyRouteSubscriptionUsesSelectedGroup(t *testing.T) {
	now := time.Now()
	sub := &UserSubscription{
		ID:        11,
		UserID:    9,
		GroupID:   2,
		Status:    SubscriptionStatusActive,
		StartsAt:  now.Add(-time.Hour),
		ExpiresAt: now.Add(time.Hour),
	}
	repo := &smartRouteTestSubRepo{sub: sub}
	svc := &GatewayService{userSubRepo: repo}
	groupID := int64(2)
	user := &User{ID: 9}
	key := &APIKey{
		UserID:  9,
		User:    user,
		GroupID: &groupID,
		Group: &Group{
			ID:               2,
			Status:           StatusActive,
			Platform:         PlatformOpenAI,
			SubscriptionType: SubscriptionTypeSubscription,
		},
	}

	got, err := svc.ResolveAPIKeyRouteSubscription(context.Background(), key, nil)
	require.NoError(t, err)
	require.Same(t, sub, got)
	require.Equal(t, 1, repo.calls)

	// Reusing an already-resolved matching subscription avoids a repo read.
	got, err = svc.ResolveAPIKeyRouteSubscription(context.Background(), key, sub)
	require.NoError(t, err)
	require.Same(t, sub, got)
	require.Equal(t, 1, repo.calls)

	// A non-subscription selected group has no subscription binding.
	key.Group.SubscriptionType = SubscriptionTypeStandard
	got, err = svc.ResolveAPIKeyRouteSubscription(context.Background(), key, sub)
	require.NoError(t, err)
	require.Nil(t, got)

	// A missing active subscription for the selected subscription group is invalid.
	key.Group.SubscriptionType = SubscriptionTypeSubscription
	repo.sub = nil
	got, err = svc.ResolveAPIKeyRouteSubscription(context.Background(), key, nil)
	require.ErrorIs(t, err, ErrSubscriptionInvalid)
	require.Nil(t, got)
}

func TestIsSmartRoutingRespectsEnabledFlag(t *testing.T) {
	id1, id2 := int64(1), int64(2)
	key := &APIKey{GroupID: &id1, RouteGroupIDs: []int64{id1, id2}}
	require.Equal(t, 1, key.RouteGroupCount(), "disabled smart routing exposes only the bound group")
	require.Equal(t, []int64{id1}, key.CandidateGroupIDs(), "a stale route list must not surface as candidates")
	require.False(t, key.IsSmartRouting(), "multiple routes alone must not enable smart routing")

	key.SmartRoutingEnabled = true
	require.Equal(t, 2, key.RouteGroupCount())
	require.True(t, key.IsSmartRouting())

	key.RouteGroupIDs = []int64{id1, id1}
	require.False(t, key.IsSmartRouting(), "deduplicated single candidate must not enable smart routing")
}

func TestResolveRouteTargetPlatformUnknownModel(t *testing.T) {
	require.Equal(t, PlatformAnthropic, resolveRouteTargetPlatform(context.Background(), nil, "claude-sonnet-4"))
	require.Equal(t, "", resolveRouteTargetPlatform(context.Background(), nil, "unknown-model"))

	ctx := WithResolvedTargetPlatform(context.Background(), PlatformOpenAI)
	require.Equal(t, PlatformOpenAI, resolveRouteTargetPlatform(ctx, nil, "unknown-model"))
}

func TestRouteGroupSubscriptionUsable(t *testing.T) {
	now := time.Now()
	userID, groupID := int64(9), int64(2)
	key := &APIKey{UserID: userID}
	standard := &Group{ID: groupID, Status: StatusActive, Platform: PlatformOpenAI}
	require.True(t, routeGroupSubscriptionUsable(context.Background(), nil, key, standard))

	subscriptionGroup := &Group{
		ID:               groupID,
		Status:           StatusActive,
		Platform:         PlatformOpenAI,
		SubscriptionType: SubscriptionTypeSubscription,
	}
	repo := &smartRouteTestSubRepo{}
	require.False(t, routeGroupSubscriptionUsable(context.Background(), nil, key, subscriptionGroup), "nil repo cannot verify subscription")
	require.False(t, routeGroupSubscriptionUsable(context.Background(), repo, key, subscriptionGroup), "missing subscription is unusable")

	repo.sub = &UserSubscription{
		ID:        11,
		UserID:    userID,
		GroupID:   groupID,
		Status:    SubscriptionStatusActive,
		StartsAt:  now.Add(-time.Hour),
		ExpiresAt: now.Add(time.Hour),
	}
	require.True(t, routeGroupSubscriptionUsable(context.Background(), repo, key, subscriptionGroup))

	repo.sub.ExpiresAt = now.Add(-time.Minute)
	require.False(t, routeGroupSubscriptionUsable(context.Background(), repo, key, subscriptionGroup), "expired subscription is unusable")
}

func TestRecordRouteSelectionHealthDoesNotHealCooldown(t *testing.T) {
	tracker := NewRouteGroupHealthTracker()
	for i := 0; i < routeHealthConsecutiveTrip-1; i++ {
		tracker.RecordFailure(1, "gpt-4o")
	}
	plan := routeGroupPlan{health: tracker}
	// Selection success (nil error) must not record a health success or heal cooldown.
	recordRouteSelectionHealth(plan, 1, "gpt-4o", nil)
	require.False(t, tracker.IsCooling(1, "gpt-4o"))
}

// Selection failures are local capability/no-capacity evidence: they must not
// feed the upstream health tracker, otherwise a group without an account for
// this model would be cooled for every other key (kiss semantics).
func TestRecordRouteSelectionFailureDoesNotCoolGroup(t *testing.T) {
	for _, err := range []error{
		ErrNoAvailableAccounts,
		ErrNoAvailableCompactAccounts,
		ErrClaudeCodeOnly,
		fmt.Errorf("%w supporting model: %s", ErrNoAvailableAccounts, "gpt-4o"),
	} {
		t.Run(err.Error(), func(t *testing.T) {
			tracker := NewRouteGroupHealthTracker()
			plan := routeGroupPlan{health: tracker}
			for i := 0; i < routeHealthConsecutiveTrip*2; i++ {
				recordRouteSelectionHealth(plan, 1, "gpt-4o", err)
			}
			require.False(t, tracker.IsCooling(1, "gpt-4o"), "selection failures must not cool a group")
		})
	}
}

// A selection failure for a group whose half-open probe this request claimed
// releases the probe so the next request can retry it, without recording a
// health failure.
func TestRecordRouteSelectionFailureReleasesProbe(t *testing.T) {
	tracker := NewRouteGroupHealthTracker()
	for i := 0; i < routeHealthConsecutiveTrip; i++ {
		tracker.RecordFailure(1, "gpt-4o")
	}
	now := time.Now()
	tracker.now = func() time.Time { return now.Add(routeHealthCooldownBase + time.Second) }
	state, _, gen := tracker.Evaluate(1, "gpt-4o")
	require.Equal(t, routeGroupHealthy, state)
	require.NotZero(t, gen)
	plan := routeGroupPlan{
		health:       tracker,
		probedGroups: map[int64]uint64{1: gen},
	}
	recordRouteSelectionHealth(plan, 1, "gpt-4o", ErrNoAvailableAccounts)

	// The probe slot is free again: the next evaluation claims a new probe
	// instead of reporting routeGroupProbeOccupied.
	state, _, nextGen := tracker.Evaluate(1, "gpt-4o")
	require.Equal(t, routeGroupHealthy, state)
	require.NotEqual(t, gen, nextGen)
}

func TestRecordRouteGroupForwardFailureCoolsGroupAndMarksRequestFailed(t *testing.T) {
	tracker := NewRouteGroupHealthTracker()
	svc := &GatewayService{}
	svc.SetRouteGroupHealthTracker(tracker)

	userID, groupID := int64(9), int64(1)
	key := &APIKey{
		ID:                  7,
		UserID:              userID,
		GroupID:             &groupID,
		Group:               smartRouteTestGroup(groupID, PlatformOpenAI, 1),
		RouteGroupIDs:       []int64{1, 2},
		SmartRoutingEnabled: true,
	}
	ctx := WithRequestAPIKey(context.Background(), key)
	tracker.RecordFailure(1, "gpt-4o")
	tracker.RecordFailure(1, "gpt-4o")
	setActiveRoute(ctx, key.ID, "gpt-4o", "sess", 1, 1, tracker, 0)

	svc.RecordRouteGroupForwardFailure(ctx, "gpt-4o")

	require.True(t, tracker.IsCooling(1, "gpt-4o"))
	failed := routeFailedGroups(ctx)
	require.Equal(t, 1, failed[1])
	require.True(t, requestHasUpstreamFailure(ctx))
}

func TestRouteGroupAllowedForSmartFailoverRejectsCompositeSwitch(t *testing.T) {
	entryComposite := int64(1)
	key := &APIKey{
		GroupID: &entryComposite,
		Group:   &Group{ID: entryComposite, Platform: PlatformComposite},
	}
	ctx := WithRequestAPIKey(context.Background(), key)
	require.True(t, routeGroupAllowedForSmartFailover(ctx, &Group{ID: entryComposite, Platform: PlatformComposite}))
	require.False(t, routeGroupAllowedForSmartFailover(ctx, &Group{ID: 2, Platform: PlatformOpenAI}))
	require.False(t, routeGroupAllowedForSmartFailover(ctx, &Group{ID: 3, Platform: PlatformComposite}))

	entryOpenAI := int64(4)
	key2 := &APIKey{
		GroupID: &entryOpenAI,
		Group:   &Group{ID: entryOpenAI, Platform: PlatformOpenAI},
	}
	ctx2 := WithRequestAPIKey(context.Background(), key2)
	require.True(t, routeGroupAllowedForSmartFailover(ctx2, &Group{ID: entryOpenAI, Platform: PlatformOpenAI}))
	require.True(t, routeGroupAllowedForSmartFailover(ctx2, &Group{ID: 5, Platform: PlatformAnthropic}))
	require.False(t, routeGroupAllowedForSmartFailover(ctx2, &Group{ID: 6, Platform: PlatformComposite}))
	require.True(t, routeGroupAllowedForSmartFailover(context.Background(), &Group{ID: 6, Platform: PlatformComposite}))
}
