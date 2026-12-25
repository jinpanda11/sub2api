package service

import (
	"context"
	"errors"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

var (
	// ErrAPIKeyRouteDisabled 切组复检时 API Key 已被停用。
	ErrAPIKeyRouteDisabled = infraerrors.Forbidden("API_KEY_DISABLED", "API key is disabled")
	// ErrAPIKeyRouteIdentityInvalid 表示 API Key 自带的用户/分组标识与请求身份不一致。
	// 正常加载路径不会出现；出现时拒绝而不是按任一来源继续计费。
	ErrAPIKeyRouteIdentityInvalid = infraerrors.Forbidden("API_KEY_IDENTITY_INVALID", "api key identity is inconsistent")
	// ErrAPIKeyRouteUserInactive 切组复检时用户已被停用。
	ErrAPIKeyRouteUserInactive = infraerrors.Forbidden("USER_INACTIVE", "user account is not active")
	// ErrAPIKeyRouteGroupUnavailable 目标分组已停用/删除。
	ErrAPIKeyRouteGroupUnavailable = infraerrors.Forbidden("GROUP_DISABLED", "api key group is disabled")
)

// RebindKeyRouteProfitControl re-resolves the profit gate for the selected
// billing group. Smart-route switches must not keep the entry group's threshold.
func (s *GatewayService) RebindKeyRouteProfitControl(ctx context.Context, groupID *int64) context.Context {
	if s == nil {
		return ctx
	}
	return s.withGatewayProfitControlGate(ctx, groupID)
}

// RebindKeyRouteProfitControl re-resolves the profit gate for the selected
// billing group. Smart-route switches must not keep the entry group's threshold.
func (s *OpenAIGatewayService) RebindKeyRouteProfitControl(ctx context.Context, groupID *int64) context.Context {
	if s == nil {
		return ctx
	}
	return s.withOpenAIProfitControlGate(ctx, groupID)
}

func apiKeyRouteUserID(key *APIKey) int64 {
	if key == nil {
		return 0
	}
	if key.User != nil && key.User.ID > 0 {
		return key.User.ID
	}
	return key.UserID
}

// apiKeyRouteIdentityMatchesKey reports whether the API key's own user
// references agree. Both sources are populated by the auth cache; a mismatch
// means a stale/corrupt snapshot and must not be used to bill either user.
func apiKeyRouteIdentityMatchesKey(key *APIKey) bool {
	if key == nil {
		return false
	}
	return key.UserID <= 0 || key.User == nil || key.User.ID <= 0 || key.UserID == key.User.ID
}

func validAPIKeyRouteSubscription(sub *UserSubscription, userID, groupID int64) bool {
	if sub == nil || sub.ID <= 0 || userID <= 0 || groupID <= 0 {
		return false
	}
	now := time.Now()
	return sub.UserID == userID && sub.GroupID == groupID &&
		sub.Status == SubscriptionStatusActive && sub.DeletedAt == nil &&
		!sub.StartsAt.After(now) && sub.ExpiresAt.After(now) &&
		(sub.User == nil || sub.User.ID == userID) && (sub.Group == nil || sub.Group.ID == groupID)
}

func resolveAPIKeyRouteSubscription(ctx context.Context, repo UserSubscriptionRepository, key *APIKey, current *UserSubscription) (*UserSubscription, error) {
	if key == nil || key.Group == nil || !key.Group.IsSubscriptionType() {
		return nil, nil
	}
	if !apiKeyRouteIdentityMatchesKey(key) {
		return nil, ErrAPIKeyRouteIdentityInvalid
	}
	userID := apiKeyRouteUserID(key)
	if userID <= 0 || key.GroupID == nil || *key.GroupID <= 0 || key.Group.ID != *key.GroupID {
		return nil, ErrSubscriptionInvalid
	}
	if !key.Group.IsActive() {
		return nil, ErrAPIKeyRouteGroupUnavailable
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, ErrBillingServiceUnavailable.WithCause(err)
	}
	if current != nil && current.UserID == userID && current.GroupID == *key.GroupID {
		if !validAPIKeyRouteSubscription(current, userID, *key.GroupID) {
			return nil, ErrSubscriptionInvalid
		}
		return current, nil
	}
	if repo == nil {
		return nil, ErrBillingServiceUnavailable
	}
	sub, err := repo.GetActiveByUserIDAndGroupID(ctx, userID, *key.GroupID)
	if errors.Is(err, ErrSubscriptionNotFound) {
		return nil, ErrSubscriptionInvalid
	}
	if err != nil {
		return nil, ErrBillingServiceUnavailable.WithCause(err)
	}
	if !validAPIKeyRouteSubscription(sub, userID, *key.GroupID) {
		return nil, ErrSubscriptionInvalid
	}
	return sub, nil
}

// ResolveAPIKeyRouteSubscription binds billing to the selected API key group.
func (s *GatewayService) ResolveAPIKeyRouteSubscription(ctx context.Context, key *APIKey, current *UserSubscription) (*UserSubscription, error) {
	var repo UserSubscriptionRepository
	if s != nil {
		repo = s.userSubRepo
	}
	return resolveAPIKeyRouteSubscription(ctx, repo, key, current)
}

// ResolveAPIKeyRouteSubscription binds billing to the selected API key group.
func (s *OpenAIGatewayService) ResolveAPIKeyRouteSubscription(ctx context.Context, key *APIKey, current *UserSubscription) (*UserSubscription, error) {
	var repo UserSubscriptionRepository
	if s != nil {
		repo = s.userSubRepo
	}
	return resolveAPIKeyRouteSubscription(ctx, repo, key, current)
}

// ResolveAPIKeyRouteGroup resolves one candidate group for a route key. The
// group already attached to the key wins (auth cache snapshot); other candidate
// ids are resolved through the same lookup used by route selection so model
// listing stays consistent with what the request path can serve. A gateway
// without the required dependencies reports ErrGroupNotFound.
func (s *GatewayService) ResolveAPIKeyRouteGroup(ctx context.Context, key *APIKey, groupID int64) (*Group, error) {
	if groupID <= 0 {
		return nil, ErrGroupNotFound
	}
	if s == nil || (s.groupRepo == nil && (key == nil || key.Group == nil || key.Group.ID != groupID)) {
		return nil, ErrGroupNotFound
	}
	return s.lookupRouteGroupForSelection(ctx, key, groupID)
}

// ResolveAPIKeyRouteGroup resolves one candidate group for a route key (OpenAI
// gateway: scheduler snapshot first, then the channel repository).
func (s *OpenAIGatewayService) ResolveAPIKeyRouteGroup(ctx context.Context, key *APIKey, groupID int64) (*Group, error) {
	if groupID <= 0 {
		return nil, ErrGroupNotFound
	}
	if s == nil || (s.schedulerSnapshot == nil && s.channelService == nil &&
		(key == nil || key.Group == nil || key.Group.ID != groupID)) {
		return nil, ErrGroupNotFound
	}
	return s.lookupRouteGroupForSelection(ctx, key, groupID)
}

// GroupServesRequestPlatform reports whether a group's platform can serve a
// request aimed at requestPlatform (same platform, composite, or the
// Antigravity Anthropic/Gemini bridge). Model listing uses it to keep forced
// platform listings scoped to compatible candidate groups.
func GroupServesRequestPlatform(groupPlatform, requestPlatform string) bool {
	return groupPlatformFitsRequest(groupPlatform, requestPlatform)
}

// APIKeyRouteGroupAuthorized reports whether a candidate route group may serve
// the API key: the group must be active, the key's identity must be consistent,
// the user must be allowed to bind it (standard groups) or hold an active
// subscription (subscription groups). Used when advertising models for all
// smart-routing candidates instead of only the entry group.
func (s *GatewayService) APIKeyRouteGroupAuthorized(ctx context.Context, key *APIKey, group *Group) bool {
	if key == nil || group == nil || group.ID <= 0 || !group.IsActive() || !apiKeyRouteIdentityMatchesKey(key) {
		return false
	}
	if group.IsSubscriptionType() {
		if s == nil {
			return false
		}
		routed := key
		if key.Group == nil || key.Group.ID != group.ID {
			routed = cloneAPIKeyWithGroupID(key, group)
		}
		return routeGroupSubscriptionUsable(ctx, s.userSubRepo, routed, group)
	}
	if key.User == nil {
		return false
	}
	return key.User.CanBindGroup(group.ID, group.IsExclusive)
}

// CheckAPIKeyRouteEligibility re-checks a route group selected after the entry
// admission: API key identity/status/expiry/quota, user state, group
// availability, balance or subscription limits and platform quota. The entry
// group was already checked at authentication, whose RPM and API-key window
// counters were charged for this request; those counters are only read here
// (never incremented) so a group switch cannot double count.
func (s *BillingCacheService) CheckAPIKeyRouteEligibility(ctx context.Context, user *User, apiKey *APIKey, group *Group, subscription *UserSubscription, platform string) error {
	if s == nil || user == nil || group == nil {
		return nil
	}
	// Identity invariants always apply: billing must never follow a group/user
	// the authenticated key does not belong to.
	if group.ID <= 0 || !group.IsActive() {
		return ErrAPIKeyRouteGroupUnavailable
	}
	if apiKey != nil {
		if !apiKeyRouteIdentityMatchesKey(apiKey) {
			return ErrAPIKeyRouteIdentityInvalid
		}
		if keyUserID := apiKeyRouteUserID(apiKey); keyUserID > 0 && keyUserID != user.ID {
			return ErrAPIKeyRouteIdentityInvalid
		}
		if apiKey.GroupID != nil && *apiKey.GroupID > 0 && *apiKey.GroupID != group.ID {
			return ErrAPIKeyRouteIdentityInvalid
		}
		if apiKey.Group != nil && apiKey.Group.ID > 0 && apiKey.Group.ID != group.ID {
			return ErrAPIKeyRouteIdentityInvalid
		}
	}
	if !user.IsActive() {
		return ErrAPIKeyRouteUserInactive
	}
	if apiKey != nil {
		if !apiKey.IsActive() && apiKey.Status != StatusAPIKeyExpired && apiKey.Status != StatusAPIKeyQuotaExhausted {
			return ErrAPIKeyRouteDisabled
		}
		// Runtime expiry/quota come from the auth snapshot; the middleware rejects
		// them at entry and a group switch must not bypass that.
		if apiKey.IsExpired() {
			return ErrAPIKeyExpired
		}
		if apiKey.IsQuotaExhausted() {
			return ErrAPIKeyQuotaExhausted
		}
	}
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		// 与 CheckBillingEligibility 一致：简易模式仅在显式开启 Key 窗口限额时执行
		// 数据库权威窗口检查，其余计费预检全部跳过。
		if s.cfg.SimpleModeKeyRateLimitEnabled {
			return s.checkSimpleModeAPIKeyRateLimits(ctx, apiKey)
		}
		return nil
	}
	if s.circuitBreaker != nil && !s.circuitBreaker.Allow() {
		return ErrBillingServiceUnavailable
	}

	if group.IsSubscriptionType() {
		if !validAPIKeyRouteSubscription(subscription, user.ID, group.ID) {
			return ErrSubscriptionInvalid
		}
		if err := s.checkSubscriptionEligibility(ctx, user.ID, group, subscription); err != nil {
			return err
		}
	} else {
		if !user.CanBindGroup(group.ID, group.IsExclusive) {
			return ErrGroupNotAllowed
		}
		if err := s.checkBalanceEligibility(ctx, user.ID); err != nil {
			return err
		}
		if err := s.checkUserPlatformQuotaEligibility(ctx, user.ID, platform); err != nil {
			return err
		}
	}
	// 只读复核 Key 窗口（与准入同一 helper，不递增计数）；窗口内用量可能已被并发
	// 请求的计费推进，这里拒绝与准入语义一致。
	if apiKey != nil && apiKey.HasRateLimits() {
		if err := s.checkAPIKeyRateLimits(ctx, apiKey); err != nil {
			return err
		}
	}
	return s.CheckAPIKeyRouteRPM(ctx, user, group)
}

// CheckAPIKeyRouteRPM re-checks the target group's RPM headroom without
// incrementing any counter. checkRPM increments first and rejects when the new
// count exceeds the limit; the read-only equivalent therefore rejects when the
// current count has already reached it.
func (s *BillingCacheService) CheckAPIKeyRouteRPM(ctx context.Context, user *User, group *Group) error {
	if s == nil || s.userRPMCache == nil || user == nil {
		return nil
	}
	if group != nil {
		var override *int
		switch {
		case user.UserGroupRPMOverrideGroupID == group.ID:
			override = user.UserGroupRPMOverride
		case s.userGroupRateRepo != nil:
			if dbOverride, err := s.userGroupRateRepo.GetRPMOverrideByUserAndGroup(ctx, user.ID, group.ID); err == nil {
				override = dbOverride
			}
		}
		switch {
		case override != nil && *override > 0:
			if count, err := s.userRPMCache.GetUserGroupRPM(ctx, user.ID, group.ID); err == nil && count >= *override {
				return ErrGroupRPMExceeded
			}
		case override == nil && group.RPMLimit > 0:
			if count, err := s.userRPMCache.GetUserGroupRPM(ctx, user.ID, group.ID); err == nil && count >= group.RPMLimit {
				return ErrGroupRPMExceeded
			}
		}
	}
	if user.RPMLimit > 0 {
		if count, err := s.userRPMCache.GetUserRPM(ctx, user.ID); err == nil && count >= user.RPMLimit {
			return ErrUserRPMExceeded
		}
	}
	return nil
}
