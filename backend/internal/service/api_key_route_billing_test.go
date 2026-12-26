//go:build unit

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func newRouteEligibilityKey(userID, groupID int64, subType string) (*APIKey, *Group) {
	group := &Group{ID: groupID, Status: StatusActive, Platform: PlatformAnthropic, SubscriptionType: subType}
	if subType == "" {
		group.SubscriptionType = SubscriptionTypeStandard
	}
	key := &APIKey{
		ID:      7,
		UserID:  userID,
		Status:  StatusActive,
		User:    &User{ID: userID, Status: StatusActive},
		GroupID: &group.ID,
		Group:   group,
	}
	return key, group
}

// ── 切组复检：身份一致性 ──────────────────────────────────────────────────────

func TestCheckAPIKeyRouteEligibilityRejectsKeyUserMismatch(t *testing.T) {
	key, group := newRouteEligibilityKey(9, 2, SubscriptionTypeStandard)
	key.UserID = 10 // stale snapshot: User.ID disagrees
	svc := NewBillingCacheService(nil, nil, nil, nil, nil, nil, &config.Config{}, nil)
	t.Cleanup(svc.Stop)

	err := svc.CheckAPIKeyRouteEligibility(context.Background(), key.User, key, group, nil, PlatformAnthropic)
	require.ErrorIs(t, err, ErrAPIKeyRouteIdentityInvalid)

	// User argument disagreeing with the key user is also rejected.
	key, group = newRouteEligibilityKey(9, 2, SubscriptionTypeStandard)
	err = svc.CheckAPIKeyRouteEligibility(context.Background(), &User{ID: 11, Status: StatusActive}, key, group, nil, PlatformAnthropic)
	require.ErrorIs(t, err, ErrAPIKeyRouteIdentityInvalid)
}

func TestCheckAPIKeyRouteEligibilityRejectsStaleGroupBinding(t *testing.T) {
	key, group := newRouteEligibilityKey(9, 2, SubscriptionTypeStandard)
	staleID := int64(3)
	key.GroupID = &staleID
	svc := NewBillingCacheService(nil, nil, nil, nil, nil, nil, &config.Config{}, nil)
	t.Cleanup(svc.Stop)
	err := svc.CheckAPIKeyRouteEligibility(context.Background(), key.User, key, group, nil, PlatformAnthropic)
	require.ErrorIs(t, err, ErrAPIKeyRouteIdentityInvalid)

	// GroupID matches but Group object points at another group.
	key, group = newRouteEligibilityKey(9, 2, SubscriptionTypeStandard)
	key.Group = &Group{ID: 5, Status: StatusActive}
	err = svc.CheckAPIKeyRouteEligibility(context.Background(), key.User, key, group, nil, PlatformAnthropic)
	require.ErrorIs(t, err, ErrAPIKeyRouteIdentityInvalid)
}

func TestCheckAPIKeyRouteEligibilityKeyAndUserState(t *testing.T) {
	svc := NewBillingCacheService(nil, nil, nil, nil, nil, nil, &config.Config{}, nil)
	t.Cleanup(svc.Stop)
	ctx := context.Background()

	key, group := newRouteEligibilityKey(9, 2, SubscriptionTypeStandard)
	group.Status = StatusDisabled
	require.ErrorIs(t, svc.CheckAPIKeyRouteEligibility(ctx, key.User, key, group, nil, PlatformAnthropic), ErrAPIKeyRouteGroupUnavailable)

	key, group = newRouteEligibilityKey(9, 2, SubscriptionTypeStandard)
	key.Status = StatusAPIKeyDisabled
	require.ErrorIs(t, svc.CheckAPIKeyRouteEligibility(ctx, key.User, key, group, nil, PlatformAnthropic), ErrAPIKeyRouteDisabled)

	key, group = newRouteEligibilityKey(9, 2, SubscriptionTypeStandard)
	expired := time.Now().Add(-time.Minute)
	key.ExpiresAt = &expired
	require.ErrorIs(t, svc.CheckAPIKeyRouteEligibility(ctx, key.User, key, group, nil, PlatformAnthropic), ErrAPIKeyExpired)

	key, group = newRouteEligibilityKey(9, 2, SubscriptionTypeStandard)
	key.Quota = 1
	key.QuotaUsed = 1
	require.ErrorIs(t, svc.CheckAPIKeyRouteEligibility(ctx, key.User, key, group, nil, PlatformAnthropic), ErrAPIKeyQuotaExhausted)

	key, group = newRouteEligibilityKey(9, 2, SubscriptionTypeStandard)
	key.User.Status = StatusDisabled
	require.ErrorIs(t, svc.CheckAPIKeyRouteEligibility(ctx, key.User, key, group, nil, PlatformAnthropic), ErrAPIKeyRouteUserInactive)
}

// ── 切组复检：简易模式 / 订阅身份 ─────────────────────────────────────────────

func TestCheckAPIKeyRouteEligibilitySimpleModeSkipsBillingChecks(t *testing.T) {
	cfg := &config.Config{RunMode: config.RunModeSimple}
	svc := NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(svc.Stop)

	// Balance 0 + missing subscription would fail in standard mode; simple mode
	// keeps legacy behavior (no billing prechecks).
	key, group := newRouteEligibilityKey(9, 2, SubscriptionTypeStandard)
	key.User.Balance = 0
	require.NoError(t, svc.CheckAPIKeyRouteEligibility(context.Background(), key.User, key, group, nil, PlatformAnthropic))
}

func TestCheckAPIKeyRouteEligibilitySubscriptionIdentity(t *testing.T) {
	svc := NewBillingCacheService(nil, nil, nil, nil, nil, nil, &config.Config{}, nil)
	t.Cleanup(svc.Stop)
	ctx := context.Background()
	key, group := newRouteEligibilityKey(9, 2, SubscriptionTypeSubscription)
	now := time.Now()

	require.ErrorIs(t, svc.CheckAPIKeyRouteEligibility(ctx, key.User, key, group, nil, PlatformAnthropic), ErrSubscriptionInvalid,
		"subscription route group without a subscription must be rejected")

	wrongUser := &UserSubscription{ID: 5, UserID: 10, GroupID: 2, Status: SubscriptionStatusActive, StartsAt: now.Add(-time.Hour), ExpiresAt: now.Add(time.Hour)}
	require.ErrorIs(t, svc.CheckAPIKeyRouteEligibility(ctx, key.User, key, group, wrongUser, PlatformAnthropic), ErrSubscriptionInvalid)

	wrongGroup := &UserSubscription{ID: 5, UserID: 9, GroupID: 3, Status: SubscriptionStatusActive, StartsAt: now.Add(-time.Hour), ExpiresAt: now.Add(time.Hour)}
	require.ErrorIs(t, svc.CheckAPIKeyRouteEligibility(ctx, key.User, key, group, wrongGroup, PlatformAnthropic), ErrSubscriptionInvalid)

	expired := &UserSubscription{ID: 5, UserID: 9, GroupID: 2, Status: SubscriptionStatusActive, StartsAt: now.Add(-time.Hour), ExpiresAt: now.Add(-time.Minute)}
	require.ErrorIs(t, svc.CheckAPIKeyRouteEligibility(ctx, key.User, key, group, expired, PlatformAnthropic), ErrSubscriptionInvalid)
}

// ── 订阅解析：身份守卫 ───────────────────────────────────────────────────────

func TestResolveAPIKeyRouteSubscriptionRejectsIdentityMismatch(t *testing.T) {
	now := time.Now()
	repo := &smartRouteTestSubRepo{sub: &UserSubscription{
		ID: 11, UserID: 9, GroupID: 2, Status: SubscriptionStatusActive,
		StartsAt: now.Add(-time.Hour), ExpiresAt: now.Add(time.Hour),
	}}
	svc := &GatewayService{userSubRepo: repo}
	groupID := int64(2)
	key := &APIKey{
		UserID:  9,
		User:    &User{ID: 10}, // inconsistent snapshot
		GroupID: &groupID,
		Group:   &Group{ID: groupID, Status: StatusActive, SubscriptionType: SubscriptionTypeSubscription},
	}
	_, err := svc.ResolveAPIKeyRouteSubscription(context.Background(), key, nil)
	require.ErrorIs(t, err, ErrAPIKeyRouteIdentityInvalid)
	require.Zero(t, repo.calls, "inconsistent identity must not hit the repository")

	// Disabled selected group is not a valid billing target.
	key.User = &User{ID: 9}
	key.Group.Status = StatusDisabled
	_, err = svc.ResolveAPIKeyRouteSubscription(context.Background(), key, nil)
	require.ErrorIs(t, err, ErrAPIKeyRouteGroupUnavailable)
	require.Zero(t, repo.calls)

	// A cached subscription for another group is ignored and re-resolved.
	key.Group.Status = StatusActive
	other := &UserSubscription{ID: 12, UserID: 9, GroupID: 3, Status: SubscriptionStatusActive, StartsAt: now.Add(-time.Hour), ExpiresAt: now.Add(time.Hour)}
	sub, err := svc.ResolveAPIKeyRouteSubscription(context.Background(), key, other)
	require.NoError(t, err)
	require.Equal(t, int64(2), sub.GroupID)
	require.Equal(t, 1, repo.calls)
}

func TestValidAPIKeyRouteSubscriptionIdentity(t *testing.T) {
	now := time.Now()
	base := &UserSubscription{
		ID: 1, UserID: 9, GroupID: 2, Status: SubscriptionStatusActive,
		StartsAt: now.Add(-time.Hour), ExpiresAt: now.Add(time.Hour),
	}
	require.True(t, validAPIKeyRouteSubscription(base, 9, 2))
	require.False(t, validAPIKeyRouteSubscription(base, 10, 2))
	require.False(t, validAPIKeyRouteSubscription(base, 9, 3))

	withLinked := *base
	withLinked.User = &User{ID: 10}
	require.False(t, validAPIKeyRouteSubscription(&withLinked, 9, 2), "linked user must agree")

	withGroup := *base
	withGroup.Group = &Group{ID: 3}
	require.False(t, validAPIKeyRouteSubscription(&withGroup, 9, 2), "linked group must agree")

	deleted := now
	withDeleted := *base
	withDeleted.DeletedAt = &deleted
	require.False(t, validAPIKeyRouteSubscription(&withDeleted, 9, 2))

	notStarted := *base
	notStarted.StartsAt = now.Add(time.Hour)
	require.False(t, validAPIKeyRouteSubscription(&notStarted, 9, 2))
}

// ── 只读 RPM：不递增计数 ─────────────────────────────────────────────────────

func TestCheckAPIKeyRouteRPMIsReadOnly(t *testing.T) {
	cache := &userRPMCacheStub{}
	svc := newBillingServiceForRPM(t, cache, nil)
	user := &User{ID: 1, RPMLimit: 100}
	group := &Group{ID: 2, RPMLimit: 10}
	require.NoError(t, svc.CheckAPIKeyRouteRPM(context.Background(), user, group))
	require.Zero(t, cache.userGroupCalls)
	require.Zero(t, cache.userCalls)
}

type readonlyRPMStub struct {
	userGroupCount, userCount int
	groupCalls, userCalls     int
}

func (s *readonlyRPMStub) IncrementUserGroupRPM(context.Context, int64, int64) (int, error) {
	return 0, errors.New("must not increment")
}
func (s *readonlyRPMStub) IncrementUserRPM(context.Context, int64) (int, error) {
	return 0, errors.New("must not increment")
}
func (s *readonlyRPMStub) GetUserGroupRPM(context.Context, int64, int64) (int, error) {
	s.groupCalls++
	return s.userGroupCount, nil
}
func (s *readonlyRPMStub) GetUserRPM(context.Context, int64) (int, error) {
	s.userCalls++
	return s.userCount, nil
}

func TestCheckAPIKeyRouteRPMRejectsAtLimitWithoutIncrementing(t *testing.T) {
	ctx := context.Background()

	atLimit := &readonlyRPMStub{userGroupCount: 10}
	svc := newBillingServiceForRPM(t, atLimit, nil)
	require.ErrorIs(t,
		svc.CheckAPIKeyRouteRPM(ctx, &User{ID: 1}, &Group{ID: 2, RPMLimit: 10}),
		ErrGroupRPMExceeded)
	require.Equal(t, 1, atLimit.groupCalls)

	headroom := &readonlyRPMStub{userGroupCount: 9}
	svc = newBillingServiceForRPM(t, headroom, nil)
	require.NoError(t, svc.CheckAPIKeyRouteRPM(ctx, &User{ID: 1}, &Group{ID: 2, RPMLimit: 10}))

	override := 2
	repo := &rpmOverrideRepoStub{override: &override}
	over := &readonlyRPMStub{userGroupCount: 2}
	svc = newBillingServiceForRPM(t, over, repo)
	require.ErrorIs(t,
		svc.CheckAPIKeyRouteRPM(ctx, &User{ID: 1}, &Group{ID: 2, RPMLimit: 100}),
		ErrGroupRPMExceeded,
		"user-group override replaces the group limit")

	userLimited := &readonlyRPMStub{userCount: 5}
	svc = newBillingServiceForRPM(t, userLimited, nil)
	require.ErrorIs(t,
		svc.CheckAPIKeyRouteRPM(ctx, &User{ID: 1, RPMLimit: 5}, nil),
		ErrUserRPMExceeded)
}

// freeEligibilitySubscriptionRepo returns one active subscription.
type freeEligibilitySubscriptionRepo struct {
	UserSubscriptionRepository
	sub *UserSubscription
}

func (r *freeEligibilitySubscriptionRepo) GetActiveByUserIDAndGroupID(context.Context, int64, int64) (*UserSubscription, error) {
	return r.sub, nil
}

// quotaSubscriptionCache 返回带订阅用量的缓存数据，用于验证订阅限额复核。
type quotaSubscriptionCache struct {
	BillingCache
	data *SubscriptionCacheData
}

func (q *quotaSubscriptionCache) GetSubscriptionCache(context.Context, int64, int64) (*SubscriptionCacheData, error) {
	return q.data, nil
}

func TestCheckAPIKeyRouteEligibilitySubscriptionModeChecksUsage(t *testing.T) {
	now := time.Now()
	limit := 1.0
	groupID := int64(2)
	group := &Group{ID: groupID, Status: StatusActive, Platform: PlatformAnthropic,
		SubscriptionType: SubscriptionTypeSubscription, DailyLimitUSD: &limit}
	key := &APIKey{ID: 7, UserID: 9, Status: StatusActive, User: &User{ID: 9, Status: StatusActive},
		GroupID: &groupID, Group: group}
	sub := &UserSubscription{ID: 5, UserID: 9, GroupID: groupID, Status: SubscriptionStatusActive,
		StartsAt: now.Add(-time.Hour), ExpiresAt: now.Add(time.Hour)}

	under := &quotaSubscriptionCache{data: &SubscriptionCacheData{
		Status: SubscriptionStatusActive, ExpiresAt: now.Add(time.Hour), DailyUsage: 0.2,
	}}
	svc := NewBillingCacheService(under, nil, nil, nil, nil, nil, &config.Config{}, nil)
	t.Cleanup(svc.Stop)
	require.NoError(t, svc.CheckAPIKeyRouteEligibility(context.Background(), key.User, key, group, sub, PlatformAnthropic))

	over := &quotaSubscriptionCache{data: &SubscriptionCacheData{
		Status: SubscriptionStatusActive, ExpiresAt: now.Add(time.Hour), DailyUsage: 1.5,
	}}
	svcOver := NewBillingCacheService(over, nil, nil, nil, nil, nil, &config.Config{}, nil)
	t.Cleanup(svcOver.Stop)
	require.ErrorIs(t, svcOver.CheckAPIKeyRouteEligibility(context.Background(), key.User, key, group, sub, PlatformAnthropic), ErrDailyLimitExceeded)
}

// ── 候选分组授权（/v1/models 并集口径） ──────────────────────────────────────

func TestAPIKeyRouteGroupAuthorized(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	user := &User{ID: 9, Status: StatusActive}
	key := &APIKey{ID: 7, UserID: 9, User: user, Status: StatusActive}
	svc := &GatewayService{}

	public := &Group{ID: 2, Status: StatusActive, Platform: PlatformOpenAI}
	require.True(t, svc.APIKeyRouteGroupAuthorized(ctx, key, public))

	exclusive := &Group{ID: 3, Status: StatusActive, Platform: PlatformOpenAI, IsExclusive: true}
	require.False(t, svc.APIKeyRouteGroupAuthorized(ctx, key, exclusive))
	user.AllowedGroups = []int64{3}
	require.True(t, svc.APIKeyRouteGroupAuthorized(ctx, key, exclusive))

	require.False(t, svc.APIKeyRouteGroupAuthorized(ctx, key, &Group{ID: 4, Status: StatusDisabled}))

	subGroup := &Group{ID: 5, Status: StatusActive, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeSubscription}
	require.False(t, svc.APIKeyRouteGroupAuthorized(ctx, key, subGroup), "no repository cannot verify a subscription")
	svc.userSubRepo = &freeEligibilitySubscriptionRepo{sub: &UserSubscription{
		ID: 1, UserID: 9, GroupID: 5, Status: SubscriptionStatusActive,
		StartsAt: now.Add(-time.Hour), ExpiresAt: now.Add(time.Hour),
	}}
	require.True(t, svc.APIKeyRouteGroupAuthorized(ctx, key, subGroup))

	inconsistent := &APIKey{ID: 8, UserID: 9, User: &User{ID: 10, Status: StatusActive}, Status: StatusActive}
	require.False(t, svc.APIKeyRouteGroupAuthorized(ctx, inconsistent, public))
}

func TestResolveAPIKeyRouteGroupPrefersAttachedGroup(t *testing.T) {
	ctx := context.Background()
	attached := &Group{ID: 2, Status: StatusActive}
	key := &APIKey{ID: 7, UserID: 9, GroupID: &attached.ID, Group: attached}

	// No repository: the attached group still resolves, other ids do not.
	svc := &GatewayService{}
	group, err := svc.ResolveAPIKeyRouteGroup(ctx, key, 2)
	require.NoError(t, err)
	require.Same(t, attached, group)
	_, err = svc.ResolveAPIKeyRouteGroup(ctx, key, 3)
	require.ErrorIs(t, err, ErrGroupNotFound)
}
