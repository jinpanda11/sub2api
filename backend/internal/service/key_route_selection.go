package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

type routeSkipCounter map[string]int

func (c routeSkipCounter) add(reason string) {
	if c == nil {
		return
	}
	c[reason]++
}

func (c routeSkipCounter) summary() string {
	if len(c) == 0 {
		return ""
	}
	parts := make([]string, 0, len(c))
	for reason, count := range c {
		parts = append(parts, fmt.Sprintf("%s=%d", reason, count))
	}
	return "routes_skipped=" + strings.Join(parts, " ")
}

func resolveRouteTargetPlatform(ctx context.Context, apiKey *APIKey, requestedModel string) string {
	if platform, ok := ResolvedTargetPlatformFromContext(ctx); ok {
		return platform
	}
	if platform, ok := DetectModelPlatform(requestedModel); ok {
		return platform
	}
	// Unknown model aliases should not be constrained to the primary group's
	// platform: candidate groups across platforms may map the alias to a model
	// their accounts support, and account selection validates each candidate.
	return ""
}

func routePlanForAPIKey(ctx context.Context, apiKey *APIKey, sessionHash, requestedModel string, deps routeGroupDeps) routeGroupPlan {
	return planRouteGroups(ctx, deps, apiKey, apiKey.CandidateGroupIDs(), requestedModel, sessionHash)
}

func (s *GatewayService) lookupRouteGroupForSelection(ctx context.Context, apiKey *APIKey, groupID int64) (*Group, error) {
	if apiKey != nil && apiKey.Group != nil && apiKey.Group.ID == groupID {
		return apiKey.Group, nil
	}
	return s.resolveGroupByID(ctx, groupID)
}

func (s *OpenAIGatewayService) lookupRouteGroupForSelection(ctx context.Context, apiKey *APIKey, groupID int64) (*Group, error) {
	if apiKey != nil && apiKey.Group != nil && apiKey.Group.ID == groupID {
		return apiKey.Group, nil
	}
	if s != nil && s.schedulerSnapshot != nil {
		group, err := s.schedulerSnapshot.GetGroupByIDLite(ctx, groupID)
		if err == nil && group != nil {
			return group, nil
		}
	}
	if s != nil && s.channelService != nil {
		if group, err := s.channelService.groupRepo.GetByIDLite(ctx, groupID); err == nil && group != nil {
			return group, nil
		}
	}
	return nil, ErrGroupNotFound
}

func recordRouteSelectionHealth(plan routeGroupPlan, groupID int64, model string, err error) {
	if plan.health == nil || groupID <= 0 || err == nil {
		return
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return
	}
	// Selection success only proves an account exists; health success is settled
	// after the upstream forward result, so a cooling group must not be healed by
	// merely having a schedulable account.
	plan.health.RecordFailureWithProbeGen(groupID, model, plan.probeGenFor(groupID))
}

func routeGroupSubscriptionUsable(ctx context.Context, repo UserSubscriptionRepository, apiKey *APIKey, group *Group) bool {
	if group == nil || !group.IsSubscriptionType() {
		return true
	}
	if repo == nil {
		return false
	}
	userID := apiKeyRouteUserID(apiKey)
	if userID <= 0 {
		return false
	}
	sub, err := repo.GetActiveByUserIDAndGroupID(ctx, userID, group.ID)
	if err != nil {
		return false
	}
	return validAPIKeyRouteSubscription(sub, userID, group.ID)
}

// SelectAccountForModelWithExclusions selects an account, falling back across
// ordered route groups when the API key enables smart routing.
func (s *GatewayService) SelectAccountForModelWithExclusions(ctx context.Context, groupID *int64, sessionHash string, requestedModel string, excludedIDs map[int64]struct{}) (*Account, error) {
	apiKey := RequestAPIKeyFromContext(ctx)
	if apiKey == nil || len(apiKey.CandidateGroupIDs()) <= 1 {
		account, err := s.selectAccountForModelWithExclusionsSingleGroup(ctx, groupID, sessionHash, requestedModel, excludedIDs)
		if err == nil && apiKey != nil && apiKey.GroupID != nil {
			RecordDirectRouteSelection(ctx, apiKey.ID, requestedModel, sessionHash, *apiKey.GroupID)
		}
		return account, err
	}
	plan := routePlanForAPIKey(ctx, apiKey, sessionHash, requestedModel, s.routeGroupDeps(ctx, apiKey))
	targetPlatform := resolveRouteTargetPlatform(ctx, apiKey, requestedModel)
	skips := routeSkipCounter{}
	var lastErr error
	for _, sourceGroupID := range plan.Order {
		group, err := s.lookupRouteGroupForSelection(ctx, apiKey, sourceGroupID)
		if err != nil || group == nil {
			skips.add("group_unavailable")
			continue
		}
			if !groupUsableForRequest(group, targetPlatform, requestedModel) {
				skips.add("group_filtered")
				continue
			}
			if !routeGroupAllowedForSmartFailover(ctx, group) {
				skips.add("composite_unsupported")
				continue
			}
			routed := cloneAPIKeyWithGroupID(apiKey, group)
			if !apiKeyRouteGroupAllowed(routed) {
				skips.add("unauthorized")
				continue
			}
			if !routeGroupSubscriptionUsable(ctx, s.userSubRepo, routed, group) {
				skips.add("subscription_invalid")
				continue
			}
			routeCtx := ContextWithAPIKeyRoute(ctx, routed)
			account, err := s.selectAccountForModelWithExclusionsSingleGroup(routeCtx, routed.GroupID, sessionHash, requestedModel, excludedIDs)
		recordRouteSelectionHealth(plan, sourceGroupID, requestedModel, err)
		if err == nil {
			plan.releaseUnusedProbes(sourceGroupID)
			setActiveRoute(ctx, apiKey.ID, requestedModel, sessionHash, sourceGroupID, group.ID, plan.health, plan.probeGenFor(sourceGroupID))
			plan.remember(ctx, sourceGroupID)
			applyRouteGroupToAPIKey(apiKey, group)
			return account, nil
		}
		lastErr = err
		markRouteGroupFailed(ctx, sourceGroupID)
		if !shouldContinueAlongKeyRoutes(err) {
			plan.releaseUnusedProbes(0)
			return nil, err
		}
	}
	plan.releaseUnusedProbes(0)
	if lastErr != nil {
		if summary := skips.summary(); summary != "" && errors.Is(lastErr, ErrNoAvailableAccounts) {
			return nil, fmt.Errorf("%w (%s)", lastErr, summary)
		}
		return nil, lastErr
	}
	if summary := skips.summary(); summary != "" {
		return nil, fmt.Errorf("%w: model %s not available in any route group (%s)", ErrNoAvailableAccounts, requestedModel, summary)
	}
	return nil, fmt.Errorf("%w supporting model: %s (smart routing exhausted)", ErrNoAvailableAccounts, requestedModel)
}

// SelectAccountWithLoadAwareness wraps selection with smart-routing fallback.
func (s *GatewayService) SelectAccountWithLoadAwareness(ctx context.Context, groupID *int64, sessionHash string, requestedModel string, excludedIDs map[int64]struct{}, metadataUserID string, sub2apiUserID int64) (*AccountSelectionResult, error) {
	apiKey := RequestAPIKeyFromContext(ctx)
	if apiKey == nil || len(apiKey.CandidateGroupIDs()) <= 1 {
		result, err := s.selectAccountWithLoadAwarenessSingleGroup(ctx, groupID, sessionHash, requestedModel, excludedIDs, metadataUserID, sub2apiUserID)
		if err == nil && apiKey != nil && apiKey.GroupID != nil {
			RecordDirectRouteSelection(ctx, apiKey.ID, requestedModel, sessionHash, *apiKey.GroupID)
		}
		return result, err
	}
	plan := routePlanForAPIKey(ctx, apiKey, sessionHash, requestedModel, s.routeGroupDeps(ctx, apiKey))
	targetPlatform := resolveRouteTargetPlatform(ctx, apiKey, requestedModel)
	skips := routeSkipCounter{}
	var lastErr error
	for _, sourceGroupID := range plan.Order {
		group, err := s.lookupRouteGroupForSelection(ctx, apiKey, sourceGroupID)
		if err != nil || group == nil {
			skips.add("group_unavailable")
			continue
		}
			if !groupUsableForRequest(group, targetPlatform, requestedModel) {
				skips.add("group_filtered")
				continue
			}
			if !routeGroupAllowedForSmartFailover(ctx, group) {
				skips.add("composite_unsupported")
				continue
			}
			routed := cloneAPIKeyWithGroupID(apiKey, group)
			if !apiKeyRouteGroupAllowed(routed) {
				skips.add("unauthorized")
				continue
			}
			if !routeGroupSubscriptionUsable(ctx, s.userSubRepo, routed, group) {
				skips.add("subscription_invalid")
				continue
			}
			routeCtx := ContextWithAPIKeyRoute(ctx, routed)
			result, err := s.selectAccountWithLoadAwarenessSingleGroup(routeCtx, routed.GroupID, sessionHash, requestedModel, excludedIDs, metadataUserID, sub2apiUserID)
		recordRouteSelectionHealth(plan, sourceGroupID, requestedModel, err)
		if err == nil {
			plan.releaseUnusedProbes(sourceGroupID)
			setActiveRoute(ctx, apiKey.ID, requestedModel, sessionHash, sourceGroupID, group.ID, plan.health, plan.probeGenFor(sourceGroupID))
			plan.remember(ctx, sourceGroupID)
			applyRouteGroupToAPIKey(apiKey, group)
			return result, nil
		}
		lastErr = err
		markRouteGroupFailed(ctx, sourceGroupID)
		if !shouldContinueAlongKeyRoutes(err) {
			plan.releaseUnusedProbes(0)
			return nil, err
		}
	}
	plan.releaseUnusedProbes(0)
	if lastErr != nil {
		if summary := skips.summary(); summary != "" && errors.Is(lastErr, ErrNoAvailableAccounts) {
			return nil, fmt.Errorf("%w (%s)", lastErr, summary)
		}
		return nil, lastErr
	}
	if summary := skips.summary(); summary != "" {
		return nil, fmt.Errorf("%w: model %s not available in any route group (%s)", ErrNoAvailableAccounts, requestedModel, summary)
	}
	return nil, fmt.Errorf("%w supporting model: %s (smart routing exhausted)", ErrNoAvailableAccounts, requestedModel)
}

// SelectAccountWithSchedulerForCapability routes OpenAI-compatible selection
// across the API key's ordered candidates.
func (s *OpenAIGatewayService) SelectAccountWithSchedulerForCapability(
	ctx context.Context,
	groupID *int64,
	previousResponseID string,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredTransport OpenAIUpstreamTransport,
	requiredCapability OpenAIEndpointCapability,
	requireCompact bool,
	previousResponseCanMove bool,
	useUpstreamTokenCost bool,
	platformOverride ...string,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	apiKey := RequestAPIKeyFromContext(ctx)
	if apiKey == nil || len(apiKey.CandidateGroupIDs()) <= 1 {
		selection, decision, err := s.selectAccountWithSchedulerForCapabilitySingleGroup(
			ctx, groupID, previousResponseID, sessionHash, requestedModel, excludedIDs,
			requiredTransport, requiredCapability, requireCompact, previousResponseCanMove, useUpstreamTokenCost, platformOverride...)
		if err == nil && apiKey != nil && apiKey.GroupID != nil {
			RecordDirectRouteSelection(ctx, apiKey.ID, requestedModel, sessionHash, *apiKey.GroupID)
		}
		return selection, decision, err
	}
	plan := routePlanForAPIKey(ctx, apiKey, sessionHash, requestedModel, s.routeGroupDeps(ctx, apiKey))
	basePlatform := PlatformOpenAI
	if len(platformOverride) > 0 && strings.TrimSpace(platformOverride[0]) != "" {
		basePlatform = platformOverride[0]
	} else {
		basePlatform = resolveRouteTargetPlatform(ctx, apiKey, requestedModel)
	}
	skips := routeSkipCounter{}
	var lastErr error
	var lastDecision OpenAIAccountScheduleDecision
	for _, sourceGroupID := range plan.Order {
		group, err := s.lookupRouteGroupForSelection(ctx, apiKey, sourceGroupID)
		if err != nil || group == nil {
			skips.add("group_unavailable")
			continue
		}
			if !groupUsableForRequest(group, basePlatform, requestedModel) {
				skips.add("group_filtered")
				continue
			}
			if !routeGroupAllowedForSmartFailover(ctx, group) {
				skips.add("composite_unsupported")
				continue
			}
			routed := cloneAPIKeyWithGroupID(apiKey, group)
		if !apiKeyRouteGroupAllowed(routed) {
			skips.add("unauthorized")
			continue
		}
		if !routeGroupSubscriptionUsable(ctx, s.userSubRepo, routed, group) {
			skips.add("subscription_invalid")
			continue
		}
		candidatePlatform := group.Platform
		routeCtx := ContextWithAPIKeyRoute(ctx, routed)
		selection, decision, err := s.selectAccountWithSchedulerForCapabilitySingleGroup(
			routeCtx, routed.GroupID, previousResponseID, sessionHash, requestedModel, excludedIDs,
			requiredTransport, requiredCapability, requireCompact, previousResponseCanMove, useUpstreamTokenCost, candidatePlatform)
		recordRouteSelectionHealth(plan, sourceGroupID, requestedModel, err)
		if err == nil {
			plan.releaseUnusedProbes(sourceGroupID)
			setActiveRoute(ctx, apiKey.ID, requestedModel, sessionHash, sourceGroupID, group.ID, plan.health, plan.probeGenFor(sourceGroupID))
			plan.remember(ctx, sourceGroupID)
			applyRouteGroupToAPIKey(apiKey, group)
			return selection, decision, nil
		}
		lastErr = err
		lastDecision = decision
		markRouteGroupFailed(ctx, sourceGroupID)
		if !shouldContinueAlongKeyRoutes(err) {
			plan.releaseUnusedProbes(0)
			return nil, decision, err
		}
	}
	plan.releaseUnusedProbes(0)
	if lastErr != nil {
		if summary := skips.summary(); summary != "" && errors.Is(lastErr, ErrNoAvailableAccounts) {
			return nil, lastDecision, fmt.Errorf("%w (%s)", lastErr, summary)
		}
		return nil, lastDecision, lastErr
	}
	if summary := skips.summary(); summary != "" {
		return nil, lastDecision, fmt.Errorf("%w: model %s not available in any route group (%s)", ErrNoAvailableAccounts, requestedModel, summary)
	}
	return nil, lastDecision, fmt.Errorf("%w supporting model: %s (smart routing exhausted)", ErrNoAvailableAccounts, requestedModel)
}

func (s *OpenAIGatewayService) SelectAccountWithSchedulerForImages(
	ctx context.Context,
	groupID *int64,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredCapability OpenAIImagesCapability,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	apiKey := RequestAPIKeyFromContext(ctx)
	if apiKey == nil || len(apiKey.CandidateGroupIDs()) <= 1 {
		selection, decision, err := s.selectAccountWithSchedulerForImagesSingleGroup(ctx, groupID, sessionHash, requestedModel, excludedIDs, requiredCapability)
		if err == nil && apiKey != nil && apiKey.GroupID != nil {
			RecordDirectRouteSelection(ctx, apiKey.ID, requestedModel, sessionHash, *apiKey.GroupID)
		}
		return selection, decision, err
	}
	plan := routePlanForAPIKey(ctx, apiKey, sessionHash, requestedModel, s.routeGroupDeps(ctx, apiKey))
	targetPlatform := resolveRouteTargetPlatform(ctx, apiKey, requestedModel)
	if targetPlatform == "" {
		targetPlatform = PlatformOpenAI
	}
	skips := routeSkipCounter{}
	var lastErr error
	var lastDecision OpenAIAccountScheduleDecision
	for _, sourceGroupID := range plan.Order {
		group, err := s.lookupRouteGroupForSelection(ctx, apiKey, sourceGroupID)
		if err != nil || group == nil {
			skips.add("group_unavailable")
			continue
		}
			if !groupUsableForRequest(group, targetPlatform, requestedModel) {
				skips.add("group_filtered")
				continue
			}
			if !routeGroupAllowedForSmartFailover(ctx, group) {
				skips.add("composite_unsupported")
				continue
			}
			routed := cloneAPIKeyWithGroupID(apiKey, group)
			if !apiKeyRouteGroupAllowed(routed) {
				skips.add("unauthorized")
				continue
			}
			if !routeGroupSubscriptionUsable(ctx, s.userSubRepo, routed, group) {
				skips.add("subscription_invalid")
				continue
			}
			routeCtx := ContextWithAPIKeyRoute(ctx, routed)
			selection, decision, err := s.selectAccountWithSchedulerForImagesSingleGroup(routeCtx, routed.GroupID, sessionHash, requestedModel, excludedIDs, requiredCapability)
		recordRouteSelectionHealth(plan, sourceGroupID, requestedModel, err)
		if err == nil {
			plan.releaseUnusedProbes(sourceGroupID)
			setActiveRoute(ctx, apiKey.ID, requestedModel, sessionHash, sourceGroupID, group.ID, plan.health, plan.probeGenFor(sourceGroupID))
			plan.remember(ctx, sourceGroupID)
			applyRouteGroupToAPIKey(apiKey, group)
			return selection, decision, nil
		}
		lastErr = err
		lastDecision = decision
		markRouteGroupFailed(ctx, sourceGroupID)
		if !shouldContinueAlongKeyRoutes(err) {
			plan.releaseUnusedProbes(0)
			return nil, decision, err
		}
	}
	plan.releaseUnusedProbes(0)
	if lastErr != nil {
		if summary := skips.summary(); summary != "" && errors.Is(lastErr, ErrNoAvailableAccounts) {
			return nil, lastDecision, fmt.Errorf("%w (%s)", lastErr, summary)
		}
		return nil, lastDecision, lastErr
	}
	return nil, lastDecision, fmt.Errorf("%w supporting model: %s (smart routing exhausted)", ErrNoAvailableAccounts, requestedModel)
}
