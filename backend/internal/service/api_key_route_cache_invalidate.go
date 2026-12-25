package service

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
)

// RouteGroupBindingInvalidator clears smart-routing session bindings for one
// API key. The Redis gateway cache implements it; implementations that do not
// simply leave bindings to expire by TTL.
type RouteGroupBindingInvalidator interface {
	DeleteRouteGroupsByAPIKey(ctx context.Context, apiKeyID int64) error
}

// DeleteRouteGroupsByAPIKey removes all session→group route bindings of a key,
// so a removed and later re-added group cannot resurface a stale binding.
func (s *APIKeyService) DeleteRouteGroupsByAPIKey(ctx context.Context, apiKeyID int64) error {
	if s == nil || s.cache == nil || apiKeyID <= 0 {
		return nil
	}
	invalidator, ok := s.cache.(RouteGroupBindingInvalidator)
	if !ok || invalidator == nil {
		return nil
	}
	return invalidator.DeleteRouteGroupsByAPIKey(ctx, apiKeyID)
}

type apiKeyIDsByGroupLister interface {
	ListAPIKeyIDsByGroupID(ctx context.Context, groupID int64) ([]int64, error)
}

// DeleteRouteGroupsByGroupID invalidates route bindings for every key that
// references groupID (as primary group or smart-routing candidate).
func (s *APIKeyService) DeleteRouteGroupsByGroupID(ctx context.Context, groupID int64) error {
	if s == nil || s.apiKeyRepo == nil || groupID <= 0 {
		return nil
	}
	lister, ok := s.apiKeyRepo.(apiKeyIDsByGroupLister)
	if !ok {
		return nil
	}
	ids, err := lister.ListAPIKeyIDsByGroupID(ctx, groupID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.DeleteRouteGroupsByAPIKey(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// DeleteRouteGroupsByUserID invalidates route bindings for all keys owned by userID.
func (s *APIKeyService) DeleteRouteGroupsByUserID(ctx context.Context, userID int64) error {
	if s == nil || s.apiKeyRepo == nil || userID <= 0 {
		return nil
	}
	lister, ok := s.apiKeyRepo.(apiKeyAllByUserIDLister)
	if !ok {
		return nil
	}
	keys, err := lister.ListAllByUserID(ctx, userID, APIKeyListFilters{})
	if err != nil {
		return err
	}
	for i := range keys {
		if err := s.DeleteRouteGroupsByAPIKey(ctx, keys[i].ID); err != nil {
			return err
		}
	}
	return nil
}

func (s *APIKeyService) invalidateRouteGroupBindings(ctx context.Context, apiKeyID int64) {
	if err := s.DeleteRouteGroupsByAPIKey(ctx, apiKeyID); err != nil {
		logger.LegacyPrintf("service.api_key", "Warning: invalidate route group bindings failed for api_key %d: %v", apiKeyID, err)
	}
}

type routeGroupBindingInvalidatorByGroupID interface {
	DeleteRouteGroupsByGroupID(ctx context.Context, groupID int64) error
}

type routeGroupBindingInvalidatorByUserID interface {
	DeleteRouteGroupsByUserID(ctx context.Context, userID int64) error
}

func (s *adminServiceImpl) invalidateRouteGroupBindingsByKey(ctx context.Context, apiKeyID int64) {
	if s == nil || s.authCacheInvalidator == nil || apiKeyID <= 0 {
		return
	}
	invalidator, ok := s.authCacheInvalidator.(RouteGroupBindingInvalidator)
	if !ok || invalidator == nil {
		return
	}
	if err := invalidator.DeleteRouteGroupsByAPIKey(ctx, apiKeyID); err != nil {
		logger.LegacyPrintf("service.admin", "Warning: invalidate route group bindings failed for api_key %d: %v", apiKeyID, err)
	}
}

func (s *adminServiceImpl) invalidateRouteGroupBindingsByGroup(ctx context.Context, groupID int64) {
	if s == nil || s.authCacheInvalidator == nil || groupID <= 0 {
		return
	}
	invalidator, ok := s.authCacheInvalidator.(routeGroupBindingInvalidatorByGroupID)
	if !ok || invalidator == nil {
		return
	}
	if err := invalidator.DeleteRouteGroupsByGroupID(ctx, groupID); err != nil {
		logger.LegacyPrintf("service.admin", "Warning: invalidate route group bindings failed for group %d: %v", groupID, err)
	}
}

func (s *adminServiceImpl) invalidateRouteGroupBindingsByUser(ctx context.Context, userID int64) {
	if s == nil || s.authCacheInvalidator == nil || userID <= 0 {
		return
	}
	invalidator, ok := s.authCacheInvalidator.(routeGroupBindingInvalidatorByUserID)
	if !ok || invalidator == nil {
		return
	}
	if err := invalidator.DeleteRouteGroupsByUserID(ctx, userID); err != nil {
		logger.LegacyPrintf("service.admin", "Warning: invalidate route group bindings failed for user %d: %v", userID, err)
	}
}
