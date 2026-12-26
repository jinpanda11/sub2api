package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// routeCandidateTestGroupRepo counts lite reads so tests can prove candidates are
// resolved once and that the repository is not hit when the request key or a
// snapshot already knows the group.
type routeCandidateTestGroupRepo struct {
	GroupRepository
	groups map[int64]*Group
	calls  int
	err    error
}

func (r *routeCandidateTestGroupRepo) GetByIDLite(_ context.Context, id int64) (*Group, error) {
	r.calls++
	if r.err != nil {
		return nil, r.err
	}
	group := r.groups[id]
	if group == nil {
		return nil, ErrGroupNotFound
	}
	return group, nil
}

// routeCandidateTestSubRepo counts active-subscription reads so tests can prove
// the per-candidate precheck is memoized.
type routeCandidateTestSubRepo struct {
	UserSubscriptionRepository
	subs  map[int64]*UserSubscription
	calls int
}

func (r *routeCandidateTestSubRepo) GetActiveByUserIDAndGroupID(_ context.Context, userID, groupID int64) (*UserSubscription, error) {
	r.calls++
	if sub := r.subs[groupID]; sub != nil && sub.UserID == userID {
		return sub, nil
	}
	return nil, ErrSubscriptionNotFound
}

func routeCandidateTestSubscription(groupID int64) *UserSubscription {
	now := time.Now()
	return &UserSubscription{
		ID:        groupID*100 + 1,
		UserID:    9,
		GroupID:   groupID,
		Status:    SubscriptionStatusActive,
		StartsAt:  now.Add(-time.Hour),
		ExpiresAt: now.Add(time.Hour),
	}
}

func routeCandidateTestKey(groupID int64, platform string, routeIDs ...int64) *APIKey {
	user := &User{ID: 9, Status: StatusActive}
	return &APIKey{
		ID:                  7,
		UserID:              user.ID,
		User:                user,
		GroupID:             &groupID,
		Group:               smartRouteTestGroup(groupID, platform, 1),
		RouteGroupIDs:       routeIDs,
		SmartRoutingEnabled: true,
	}
}

func routeCandidateTestResolver(repo GroupRepository) *routeCandidateResolver {
	r := newRouteCandidateResolver(nil)
	r.repo = repo
	return r
}

func TestRouteCandidateResolverMemoizesGroupLookups(t *testing.T) {
	g1 := smartRouteTestGroup(1, PlatformOpenAI, 1)
	g2 := smartRouteTestGroup(2, PlatformOpenAI, 1)
	repo := &routeCandidateTestGroupRepo{groups: map[int64]*Group{1: g1, 2: g2}}

	r := routeCandidateTestResolver(repo)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		group, err := r.group(ctx, 2)
		require.NoError(t, err)
		require.Same(t, g2, group)
	}
	require.Equal(t, 1, repo.calls, "repeat lookups must hit the memo, not the repository")
}

func TestRouteCandidateResolverPrefersEntryGroupAndUnknownID(t *testing.T) {
	groupID := int64(1)
	key := routeCandidateTestKey(groupID, PlatformOpenAI, 1, 2)
	repo := &routeCandidateTestGroupRepo{groups: map[int64]*Group{groupID: key.Group}}

	r := newRouteCandidateResolver(key)
	r.repo = repo
	group, err := r.group(context.Background(), groupID)
	require.NoError(t, err)
	require.Same(t, key.Group, group)
	require.Zero(t, repo.calls, "the request key's own group needs no repository read")

	_, err = r.group(context.Background(), 0)
	require.ErrorIs(t, err, ErrGroupNotFound)
}

func TestRouteCandidateResolverUsableFilters(t *testing.T) {
	ctx := context.Background()
	imageIntentOff := smartRouteTestGroup(1, PlatformOpenAI, 1)
	imageIntentOff.AllowImageGeneration = false
	allowlist := smartRouteTestGroup(2, PlatformOpenAI, 1)
	allowlist.ModelAllowlist = GroupModelAllowlist{Enabled: true, Models: []string{"gpt-4o"}}
	imageIntentOn := smartRouteTestGroup(12, PlatformOpenAI, 1)
	imageIntentOn.AllowImageGeneration = true
	openAIWithoutDispatch := smartRouteTestGroup(3, PlatformOpenAI, 1)
	openAIWithDispatch := smartRouteTestGroup(4, PlatformOpenAI, 1)
	openAIWithDispatch.AllowMessagesDispatch = true
	grokWithoutDispatch := smartRouteTestGroup(5, PlatformGrok, 1)
	geminiGroup := smartRouteTestGroup(6, PlatformGemini, 1)
	inactive := smartRouteTestGroup(7, PlatformOpenAI, 1)
	inactive.Status = StatusDisabled

	for _, tt := range []struct {
		name      string
		group     *Group
		platforms map[string]struct{}
		opts      routeCandidateOptions
		usable    bool
		reason    string
	}{
		{
			name:   "openai group fits openai request",
			group:  smartRouteTestGroup(10, PlatformOpenAI, 1),
			opts:   routeCandidateOptions{requestPlatform: PlatformOpenAI, requestedModel: "gpt-4o"},
			usable: true,
		},
		{
			name:   "anonymous openai for anthropic request is filtered",
			group:  smartRouteTestGroup(11, PlatformOpenAI, 1),
			opts:   routeCandidateOptions{requestPlatform: PlatformAnthropic, requestedModel: "gpt-4o"},
			reason: "group_filtered",
		},
		{
			name:   "image intent needs the group switch",
			group:  imageIntentOff,
			opts:   routeCandidateOptions{requestPlatform: PlatformOpenAI, requestedModel: "gpt-4o", imageIntent: true},
			reason: "image_not_allowed",
		},
		{
			name:   "image intent passes when allowed",
			group:  imageIntentOn,
			opts:   routeCandidateOptions{requestPlatform: PlatformOpenAI, requestedModel: "gpt-4o", imageIntent: true},
			usable: true,
		},
		{
			name:   "allowlist filters the requested model",
			group:  allowlist,
			opts:   routeCandidateOptions{requestPlatform: PlatformOpenAI, requestedModel: "gpt-4o-mini"},
			reason: "model_not_allowed",
		},
		{
			name:   "messages intent enforces allow_messages_dispatch on openai groups",
			group:  openAIWithoutDispatch,
			opts:   routeCandidateOptions{requestPlatform: PlatformOpenAI, requestedModel: "claude-sonnet-4", messagesIntent: true},
			reason: "messages_dispatch_forbidden",
		},
		{
			name:   "messages intent passes when allowed",
			group:  openAIWithDispatch,
			opts:   routeCandidateOptions{requestPlatform: PlatformOpenAI, requestedModel: "claude-sonnet-4", messagesIntent: true},
			usable: true,
		},
		{
			name:   "grok ignores the messages switch",
			group:  grokWithoutDispatch,
			opts:   routeCandidateOptions{requestPlatform: PlatformGrok, requestedModel: "claude-sonnet-4", messagesIntent: true},
			usable: true,
		},
		{
			name:   "anthropic group ignores the messages switch",
			group:  smartRouteTestGroup(13, PlatformAnthropic, 1),
			opts:   routeCandidateOptions{requestPlatform: PlatformAnthropic, requestedModel: "claude-sonnet-4", messagesIntent: true},
			usable: true,
		},
		{
			name:   "inactive group is rejected",
			group:  inactive,
			opts:   routeCandidateOptions{requestPlatform: PlatformOpenAI, requestedModel: "gpt-4o"},
			reason: "group_inactive",
		},
		{
			name:   "gemini group without anthropic-capable accounts is filtered",
			group:  geminiGroup,
			opts:   routeCandidateOptions{requestPlatform: PlatformAnthropic, requestedModel: "claude-sonnet-4"},
			reason: "group_filtered",
		},
		{
			name:      "gemini group with schedulable anthropic accounts serves an anthropic request",
			group:     geminiGroup,
			platforms: map[string]struct{}{PlatformAnthropic: {}},
			opts:      routeCandidateOptions{requestPlatform: PlatformAnthropic, requestedModel: "claude-sonnet-4"},
			usable:    true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := routeCandidateTestResolver(nil)
			if tt.platforms != nil {
				r.schedulablePlatforms = func(context.Context, int64, []string) map[string]struct{} {
					return tt.platforms
				}
			}
			usable, reason := r.usable(ctx, tt.group, tt.opts)
			require.Equal(t, tt.usable, usable)
			require.Equal(t, tt.reason, reason)
		})
	}
}

func TestRouteCandidateResolverSkipsLazyPlatformLookupForFittingGroups(t *testing.T) {
	calls := 0
	r := routeCandidateTestResolver(nil)
	r.schedulablePlatforms = func(context.Context, int64, []string) map[string]struct{} {
		calls++
		return map[string]struct{}{PlatformAntigravity: {}}
	}
	group := smartRouteTestGroup(1, PlatformAnthropic, 1)
	usable, _ := r.usable(context.Background(), group, routeCandidateOptions{requestPlatform: PlatformAnthropic, requestedModel: "claude-sonnet-4"})
	require.True(t, usable)
	require.Zero(t, calls, "a fitting group label must not trigger an account query")
}

func TestRouteCandidateResolverMemoizesSubscriptionPrecheck(t *testing.T) {
	groupID := int64(2)
	key := routeCandidateTestKey(1, PlatformOpenAI, 1, groupID)
	repo := &routeCandidateTestSubRepo{subs: map[int64]*UserSubscription{groupID: routeCandidateTestSubscription(groupID)}}
	r := newRouteCandidateResolver(key)
	r.userSubRepo = repo
	group := &Group{ID: groupID, Status: StatusActive, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeSubscription}

	ctx := context.Background()
	require.True(t, r.subscriptionUsable(ctx, group))
	require.True(t, r.subscriptionUsable(ctx, group))
	require.True(t, r.subscriptionUsable(ctx, group))
	require.Equal(t, 1, repo.calls, "repeat prechecks of a candidate must reuse the memo")

	// A standard group never reads the repository.
	require.True(t, r.subscriptionUsable(ctx, smartRouteTestGroup(3, PlatformOpenAI, 1)))
	require.Equal(t, 1, repo.calls)
}

func TestRouteCandidateIteratorSkipsFilteredAndUnavailableCandidates(t *testing.T) {
	g1 := smartRouteTestGroup(1, PlatformAnthropic, 1)
	g2 := smartRouteTestGroup(2, PlatformOpenAI, 1)
	key := routeCandidateTestKey(1, PlatformAnthropic, 1, 2)
	ctx := WithRequestAPIKey(context.Background(), key)

	repo := &routeCandidateTestGroupRepo{groups: map[int64]*Group{1: g1, 2: g2}}
	resolver := routeCandidateTestResolver(repo)
	resolver.apiKey = key
	resolver.entryGroupID = 1
	plan := routeGroupPlan{Order: []int64{2, 1}}
	opts := routeCandidateOptions{requestPlatform: PlatformAnthropic, requestedModel: "claude-sonnet-4"}

	iter := newRouteCandidateIterator(ctx, key, "claude-sonnet-4", "", opts, resolver, plan)
	candidate := iter.Next()
	require.NotNil(t, candidate)
	require.Equal(t, int64(1), candidate.SourceGroupID, "the openai candidate does not fit an anthropic request")
	require.Nil(t, iter.Next())
	require.Contains(t, iter.Finish().Error(), "routes_skipped=")
}

// A selection failure for one candidate must not cool that group's health: only
// the half-open probe this request claimed is released and the failure stays
// request-scoped. A group with no account for the model must remain selectable
// for other keys (kiss semantics).
func TestRouteSelectionFailureDoesNotCoolGroup(t *testing.T) {
	groupID := int64(1)
	tracker := NewRouteGroupHealthTracker()

	// Drive the group into cooldown, then let the cooldown expire so planning
	// claims a half-open probe for this request.
	for i := 0; i < routeHealthConsecutiveTrip; i++ {
		tracker.RecordFailure(groupID, "claude-sonnet-4")
	}
	now := time.Now()
	tracker.now = func() time.Time { return now.Add(routeHealthCooldownBase + time.Second) }

	key := routeCandidateTestKey(groupID, PlatformAnthropic, groupID, 2)
	ctx := WithRequestAPIKey(context.Background(), key)
	plan := routeGroupPlan{health: tracker, probedGroups: map[int64]uint64{groupID: 42}}

	recordRouteSelectionHealth(plan, groupID, "claude-sonnet-4", ErrNoAvailableAccounts)
	require.False(t, tracker.IsCooling(groupID, "claude-sonnet-4"), "selection failures must not cool a group")

	// The failed attempt only marks the group failed for this request, so a
	// retry in the same request prefers the other candidate.
	markRouteGroupFailed(ctx, groupID)
	failed := routeFailedGroups(ctx)
	require.Equal(t, 1, failed[groupID])
	require.True(t, requestHasUpstreamFailure(ctx))
}

// The resolver must consult the scheduler snapshot before the repository and must
// never fall through to the repository when the snapshot already answered.
func TestRouteCandidateResolverPrefersSchedulerSnapshot(t *testing.T) {
	snapshotGroup := smartRouteTestGroup(2, PlatformOpenAI, 1)
	snapshotRepo := &routeCandidateTestGroupRepo{groups: map[int64]*Group{2: snapshotGroup}}
	fallbackRepo := &routeCandidateTestGroupRepo{groups: map[int64]*Group{2: snapshotGroup}}

	resolver := newRouteCandidateResolver(nil)
	resolver.snapshot = &SchedulerSnapshotService{groupRepo: snapshotRepo}
	resolver.repo = fallbackRepo

	group, err := resolver.group(context.Background(), 2)
	require.NoError(t, err)
	require.Same(t, snapshotGroup, group)
	require.Equal(t, 1, snapshotRepo.calls)
	require.Zero(t, fallbackRepo.calls, "the repository is only a fallback when the snapshot cannot answer")
}

func TestRouteCandidateResolverFallsBackToRepositoryWhenSnapshotMisses(t *testing.T) {
	fallbackGroup := smartRouteTestGroup(3, PlatformOpenAI, 1)
	snapshotRepo := &routeCandidateTestGroupRepo{groups: map[int64]*Group{}}
	fallbackRepo := &routeCandidateTestGroupRepo{groups: map[int64]*Group{3: fallbackGroup}}

	resolver := newRouteCandidateResolver(nil)
	resolver.snapshot = &SchedulerSnapshotService{groupRepo: snapshotRepo}
	resolver.repo = fallbackRepo

	group, err := resolver.group(context.Background(), 3)
	require.NoError(t, err)
	require.Same(t, fallbackGroup, group)
	require.Equal(t, 1, snapshotRepo.calls)
	require.Equal(t, 1, fallbackRepo.calls)

	// The result is memoized: a second lookup for the same id does not re-query
	// either source.
	again, err := resolver.group(context.Background(), 3)
	require.NoError(t, err)
	require.Same(t, fallbackGroup, again)
	require.Equal(t, 1, fallbackRepo.calls)
}

func TestRouteCandidateOptionsFromContext(t *testing.T) {
	ctx := WithOpenAIImageGenerationIntent(context.Background())
	ctx = WithOpenAIMessagesDispatchIntent(ctx)
	opts := routeCandidateOptionsFromContext(ctx, PlatformOpenAI, "gpt-4o")
	require.True(t, opts.imageIntent)
	require.True(t, opts.messagesIntent)
	require.Equal(t, PlatformOpenAI, opts.requestPlatform)
	require.Equal(t, "gpt-4o", opts.requestedModel)

	plain := routeCandidateOptionsFromContext(context.Background(), "", "")
	require.False(t, plain.imageIntent)
	require.False(t, plain.messagesIntent)
}

func TestShouldContinueAlongKeyRoutes(t *testing.T) {
	require.True(t, shouldContinueAlongKeyRoutes(ErrNoAvailableAccounts))
	require.True(t, shouldContinueAlongKeyRoutes(ErrClaudeCodeOnly))
	require.True(t, shouldContinueAlongKeyRoutes(ErrGroupNotFound))
	require.True(t, shouldContinueAlongKeyRoutes(ErrNoAvailableCompactAccounts))
	require.False(t, shouldContinueAlongKeyRoutes(errors.New("boom")))
	require.False(t, shouldContinueAlongKeyRoutes(nil))
}
