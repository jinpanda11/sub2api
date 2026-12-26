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
	return s.newRouteCandidateResolver(apiKey).group(ctx, groupID)
}

func (s *OpenAIGatewayService) lookupRouteGroupForSelection(ctx context.Context, apiKey *APIKey, groupID int64) (*Group, error) {
	return s.newRouteCandidateResolver(apiKey).group(ctx, groupID)
}

// recordRouteSelectionHealth records the outcome of one candidate account
// selection. Account selection failures are request-scoped evidence only:
// ErrNoAvailableAccounts and friends mean "this group cannot serve this request
// right now" (local capability, exhausted quota, no model support), not that the
// upstream group is unhealthy. Recording them as health failures would cool a
// healthy group and hide it from other keys. Only release the half-open probe
// this request claimed so the next caller can retry it.
func recordRouteSelectionHealth(plan routeGroupPlan, groupID int64, model string, err error) {
	if plan.health == nil || groupID <= 0 || err == nil {
		return
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return
	}
	if gen := plan.probeGenFor(groupID); gen > 0 {
		plan.health.ReleaseProbe(groupID, model, gen)
	}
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
	if !apiKey.IsSmartRouting() {
		account, err := s.selectAccountForModelWithExclusionsSingleGroup(ctx, groupID, sessionHash, requestedModel, excludedIDs)
		if err == nil && apiKey != nil && apiKey.GroupID != nil {
			RecordDirectRouteSelection(ctx, apiKey.ID, requestedModel, sessionHash, *apiKey.GroupID)
		}
		return account, err
	}
	resolver := s.newRouteCandidateResolver(apiKey)
	plan := routePlanForAPIKey(ctx, apiKey, sessionHash, requestedModel, s.routeGroupDepsWithResolver(ctx, apiKey, resolver))
	opts := routeCandidateOptionsFromContext(ctx, resolveRouteTargetPlatform(ctx, apiKey, requestedModel), requestedModel)
	iter := newRouteCandidateIterator(ctx, apiKey, requestedModel, sessionHash, opts, resolver, plan)
	for candidate := iter.Next(); candidate != nil; candidate = iter.Next() {
		account, err := s.selectAccountForModelWithExclusionsSingleGroup(candidate.RouteCtx, candidate.BillingKey.GroupID, sessionHash, candidate.SelectionModel, excludedIDs)
		if err == nil {
			iter.Settle(candidate)
			return account, nil
		}
		if !iter.Fail(candidate, err) {
			return nil, err
		}
	}
	return nil, iter.Finish()
}

// SelectAccountWithLoadAwareness wraps selection with smart-routing fallback.
func (s *GatewayService) SelectAccountWithLoadAwareness(ctx context.Context, groupID *int64, sessionHash string, requestedModel string, excludedIDs map[int64]struct{}, metadataUserID string, sub2apiUserID int64) (*AccountSelectionResult, error) {
	apiKey := RequestAPIKeyFromContext(ctx)
	if !apiKey.IsSmartRouting() {
		result, err := s.selectAccountWithLoadAwarenessSingleGroup(ctx, groupID, sessionHash, requestedModel, excludedIDs, metadataUserID, sub2apiUserID)
		if err == nil && apiKey != nil && apiKey.GroupID != nil {
			RecordDirectRouteSelection(ctx, apiKey.ID, requestedModel, sessionHash, *apiKey.GroupID)
		}
		return result, err
	}
	resolver := s.newRouteCandidateResolver(apiKey)
	plan := routePlanForAPIKey(ctx, apiKey, sessionHash, requestedModel, s.routeGroupDepsWithResolver(ctx, apiKey, resolver))
	opts := routeCandidateOptionsFromContext(ctx, resolveRouteTargetPlatform(ctx, apiKey, requestedModel), requestedModel)
	iter := newRouteCandidateIterator(ctx, apiKey, requestedModel, sessionHash, opts, resolver, plan)
	for candidate := iter.Next(); candidate != nil; candidate = iter.Next() {
		result, err := s.selectAccountWithLoadAwarenessSingleGroup(candidate.RouteCtx, candidate.BillingKey.GroupID, sessionHash, candidate.SelectionModel, excludedIDs, metadataUserID, sub2apiUserID)
		if err == nil {
			iter.Settle(candidate)
			return result, nil
		}
		if !iter.Fail(candidate, err) {
			return nil, err
		}
	}
	return nil, iter.Finish()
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
	if !apiKey.IsSmartRouting() {
		selection, decision, err := s.selectAccountWithSchedulerForCapabilitySingleGroup(
			ctx, groupID, previousResponseID, sessionHash, requestedModel, excludedIDs,
			requiredTransport, requiredCapability, requireCompact, previousResponseCanMove, useUpstreamTokenCost, platformOverride...)
		if err == nil && apiKey != nil && apiKey.GroupID != nil {
			RecordDirectRouteSelection(ctx, apiKey.ID, requestedModel, sessionHash, *apiKey.GroupID)
		}
		return selection, decision, err
	}
	resolver := s.newRouteCandidateResolver(apiKey)
	plan := routePlanForAPIKey(ctx, apiKey, sessionHash, requestedModel, s.routeGroupDepsWithResolver(ctx, apiKey, resolver))
	basePlatform := ""
	if len(platformOverride) > 0 && strings.TrimSpace(platformOverride[0]) != "" {
		basePlatform = strings.TrimSpace(platformOverride[0])
	} else {
		basePlatform = resolveRouteTargetPlatform(ctx, apiKey, requestedModel)
	}
	opts := routeCandidateOptionsFromContext(ctx, basePlatform, requestedModel)
	iter := newRouteCandidateIterator(ctx, apiKey, requestedModel, sessionHash, opts, resolver, plan)
	var lastDecision OpenAIAccountScheduleDecision
	for candidate := iter.Next(); candidate != nil; candidate = iter.Next() {
		candidatePlatform := candidate.Group.Platform
		selection, decision, err := s.selectAccountWithSchedulerForCapabilitySingleGroup(
			candidate.RouteCtx, candidate.BillingKey.GroupID, previousResponseID, sessionHash, candidate.SelectionModel, excludedIDs,
			requiredTransport, requiredCapability, requireCompact, previousResponseCanMove, useUpstreamTokenCost, candidatePlatform)
		if err == nil {
			iter.Settle(candidate)
			return selection, decision, nil
		}
		lastDecision = decision
		if !iter.Fail(candidate, err) {
			return nil, decision, err
		}
	}
	return nil, lastDecision, iter.Finish()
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
	if !apiKey.IsSmartRouting() {
		selection, decision, err := s.selectAccountWithSchedulerForImagesSingleGroup(ctx, groupID, sessionHash, requestedModel, excludedIDs, requiredCapability)
		if err == nil && apiKey != nil && apiKey.GroupID != nil {
			RecordDirectRouteSelection(ctx, apiKey.ID, requestedModel, sessionHash, *apiKey.GroupID)
		}
		return selection, decision, err
	}
	resolver := s.newRouteCandidateResolver(apiKey)
	plan := routePlanForAPIKey(ctx, apiKey, sessionHash, requestedModel, s.routeGroupDepsWithResolver(ctx, apiKey, resolver))
	targetPlatform := resolveRouteTargetPlatform(ctx, apiKey, requestedModel)
	if targetPlatform == "" {
		targetPlatform = PlatformOpenAI
	}
	opts := routeCandidateOptionsFromContext(ctx, targetPlatform, requestedModel)
	opts.imageIntent = true
	iter := newRouteCandidateIterator(ctx, apiKey, requestedModel, sessionHash, opts, resolver, plan)
	var lastDecision OpenAIAccountScheduleDecision
	for candidate := iter.Next(); candidate != nil; candidate = iter.Next() {
		selection, decision, err := s.selectAccountWithSchedulerForImagesSingleGroup(candidate.RouteCtx, candidate.BillingKey.GroupID, sessionHash, candidate.SelectionModel, excludedIDs, requiredCapability)
		if err == nil {
			iter.Settle(candidate)
			return selection, decision, nil
		}
		lastDecision = decision
		if !iter.Fail(candidate, err) {
			return nil, decision, err
		}
	}
	return nil, lastDecision, iter.Finish()
}
