package handler

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type keyRouteBillingGateway interface {
	ResolveAPIKeyRouteSubscription(context.Context, *service.APIKey, *service.UserSubscription) (*service.UserSubscription, error)
	RebindKeyRouteProfitControl(context.Context, *int64) context.Context
}

// keyRouteMappingGateway is the optional capability used when a switch also has
// to resolve the new group's channel mapping for forwarding. Gateways without
// it (tests / minimal wiring) keep the caller's existing mapping.
type keyRouteMappingGateway interface {
	ResolveChannelMappingAndRestrict(context.Context, *int64, string) (service.ChannelMappingResult, bool)
}

func newKeyRouteBillingChecked(apiKey *service.APIKey) map[int64]struct{} {
	checked := make(map[int64]struct{})
	if apiKey != nil && apiKey.GroupID != nil && *apiKey.GroupID > 0 {
		checked[*apiKey.GroupID] = struct{}{}
	}
	return checked
}

// syncSelectedKeyRouteBilling rebinds subscription, profit-control gate and
// route-group eligibility after smart routing selects a group different from
// the authenticated entry group. The entry group was already checked at auth.
func syncSelectedKeyRouteBilling(
	c *gin.Context,
	gateway keyRouteBillingGateway,
	billing *service.BillingCacheService,
	apiKey *service.APIKey,
	currentSub *service.UserSubscription,
	checked map[int64]struct{},
) (*service.UserSubscription, error) {
	if c == nil || c.Request == nil || apiKey == nil || apiKey.Group == nil || apiKey.GroupID == nil ||
		!apiKey.IsSmartRouting() || gateway == nil {
		return currentSub, nil
	}
	groupID := *apiKey.GroupID
	if groupID <= 0 {
		return currentSub, nil
	}
	if checked == nil {
		checked = make(map[int64]struct{})
	}
	// Failover may switch A -> B -> A. Always restore the selected group's
	// profit gate and subscription; only the eligibility check is memoized.
	ctx := gateway.RebindKeyRouteProfitControl(c.Request.Context(), apiKey.GroupID)
	c.Request = c.Request.WithContext(ctx)
	sub, err := gateway.ResolveAPIKeyRouteSubscription(ctx, apiKey, currentSub)
	if err != nil {
		service.ReleaseActiveRouteProbe(ctx)
		return currentSub, err
	}
	if _, ok := checked[groupID]; !ok {
		if billing != nil {
			if err := billing.CheckAPIKeyRouteEligibility(ctx, apiKey.User, apiKey, apiKey.Group, sub, service.QuotaPlatform(ctx, apiKey)); err != nil {
				service.ReleaseActiveRouteProbe(ctx)
				return currentSub, err
			}
		}
		checked[groupID] = struct{}{}
	}
	return sub, nil
}

// inflightEstimatorOf adapts the route gateway to the inflight estimator used by
// reservation helpers; gateways without the capability yield a nil estimator so
// re-pricing falls back to "no estimate" (reservation released) instead of
// panicking.
func inflightEstimatorOf(gateway keyRouteBillingGateway) inflightReservationEstimator {
	estimator, _ := gateway.(inflightReservationEstimator)
	return estimator
}

// keyRouteBinding is the outcome of applying one smart-routing group switch.
type keyRouteBinding struct {
	Subscription *service.UserSubscription
	// Mapping is the selected group's channel mapping, resolved only when
	// GroupChanged is true and the caller asked for the mapping target.
	Mapping service.ChannelMappingResult
	// GroupChanged reports whether the selected group differs from the one whose
	// mapping the caller last applied; callers must refresh derived values
	// (forward model, mapped body) when it is true.
	GroupChanged bool
}

// bindSelectedKeyRoute centralizes the work a smart-routing group switch needs:
// profit-control gate rebind, subscription resolution, eligibility recheck,
// inflight-reservation re-pricing and channel mapping for the newly selected
// group. appliedGroupID tracks the group whose mapping the caller currently
// uses and is updated when a new group is bound. mappingTarget, when true,
// re-resolves mapping for the new group (mappingModel); callers that derive
// their own forward body/mapping keep it false and only use GroupChanged.
func bindSelectedKeyRoute(
	c *gin.Context,
	gateway keyRouteBillingGateway,
	billing *service.BillingCacheService,
	apiKey *service.APIKey,
	currentSub *service.UserSubscription,
	checked map[int64]struct{},
	appliedGroupID *int64,
	mappingModel string,
	mappingTarget bool,
	estimate service.InflightEstimateRequest,
) (keyRouteBinding, error) {
	out := keyRouteBinding{Subscription: currentSub}
	if c == nil || c.Request == nil || apiKey == nil || apiKey.Group == nil || apiKey.GroupID == nil ||
		*apiKey.GroupID <= 0 || !apiKey.IsSmartRouting() || gateway == nil {
		return out, nil
	}
	sub, err := syncSelectedKeyRouteBilling(c, gateway, billing, apiKey, currentSub, checked)
	if err != nil {
		return out, err
	}
	out.Subscription = sub
	groupID := *apiKey.GroupID
	if appliedGroupID != nil && *appliedGroupID == groupID {
		return out, nil
	}
	if err := resyncKeyRouteInflightReservation(c, billing, inflightEstimatorOf(gateway), apiKey, sub, estimate); err != nil {
		service.ReleaseActiveRouteProbe(c.Request.Context())
		return out, err
	}
	out.GroupChanged = true
	if appliedGroupID != nil {
		*appliedGroupID = groupID
	}
	if mappingTarget && mappingModel != "" {
		if mapper, ok := gateway.(keyRouteMappingGateway); ok && mapper != nil {
			out.Mapping, _ = mapper.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, mappingModel)
		}
	}
	return out, nil
}
