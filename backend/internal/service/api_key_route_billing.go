package service

import (
	"context"
	"errors"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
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

func validAPIKeyRouteSubscription(sub *UserSubscription, userID, groupID int64) bool {
	now := time.Now()
	return sub != nil && sub.ID > 0 && sub.UserID == userID && sub.GroupID == groupID &&
		sub.Status == SubscriptionStatusActive && sub.DeletedAt == nil &&
		!sub.StartsAt.After(now) && sub.ExpiresAt.After(now) &&
		(sub.User == nil || sub.User.ID == userID) && (sub.Group == nil || sub.Group.ID == groupID)
}

func resolveAPIKeyRouteSubscription(ctx context.Context, repo UserSubscriptionRepository, key *APIKey, current *UserSubscription) (*UserSubscription, error) {
	if key == nil || key.Group == nil || !key.Group.IsSubscriptionType() {
		return nil, nil
	}
	userID := apiKeyRouteUserID(key)
	if userID <= 0 || key.GroupID == nil || *key.GroupID <= 0 || key.Group.ID != *key.GroupID {
		return nil, ErrSubscriptionInvalid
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

// CheckAPIKeyRouteEligibility re-checks balance/subscription and platform quota
// for a route group selected after the entry admission. It intentionally skips
// RPM and API-key limit counters, which were already charged at authentication.
func (s *BillingCacheService) CheckAPIKeyRouteEligibility(ctx context.Context, user *User, apiKey *APIKey, group *Group, subscription *UserSubscription, platform string) error {
	if s == nil || user == nil || group == nil {
		return nil
	}
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		return nil
	}
	if s.circuitBreaker != nil && !s.circuitBreaker.Allow() {
		return ErrBillingServiceUnavailable
	}
	isSubscriptionMode := group.IsSubscriptionType() && subscription != nil
	if isSubscriptionMode {
		if err := s.checkSubscriptionEligibility(ctx, user.ID, group, subscription); err != nil {
			return err
		}
	} else {
		if err := s.checkBalanceEligibility(ctx, user.ID); err != nil {
			return err
		}
		if err := s.checkUserPlatformQuotaEligibility(ctx, user.ID, platform); err != nil {
			return err
		}
	}
	return nil
}
