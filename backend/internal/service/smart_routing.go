package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
)

type requestAPIKeyContextKey struct{}

type requestAPIKeyHolder struct {
	apiKey *APIKey
	mu     sync.Mutex
	states map[string]*smartRouteState
}

// WithRequestAPIKey binds the request-scoped API key object to the request context.
// Gateway scheduling may update this request-scoped copy to the effective group.
func WithRequestAPIKey(ctx context.Context, apiKey *APIKey) context.Context {
	if ctx == nil || apiKey == nil {
		return ctx
	}
	return context.WithValue(ctx, requestAPIKeyContextKey{}, &requestAPIKeyHolder{
		apiKey: apiKey,
		states: make(map[string]*smartRouteState),
	})
}

// RequestAPIKeyFromContext returns the request-scoped API key pointer.
func RequestAPIKeyFromContext(ctx context.Context) *APIKey {
	holder := requestAPIKeyHolderFromContext(ctx)
	if holder == nil {
		return nil
	}
	return holder.apiKey
}

func requestAPIKeyHolderFromContext(ctx context.Context) *requestAPIKeyHolder {
	if ctx == nil {
		return nil
	}
	holder, _ := ctx.Value(requestAPIKeyContextKey{}).(*requestAPIKeyHolder)
	return holder
}

type smartRouteAttempt struct {
	GroupID int64
	Stage   string
	Reason  string
}

type smartRouteState struct {
	initialized  bool
	candidates   []*Group
	attempts     []smartRouteAttempt
	currentIndex int
}

func (h *requestAPIKeyHolder) stateFor(model string) *smartRouteState {
	h.mu.Lock()
	defer h.mu.Unlock()
	state := h.states[model]
	if state == nil {
		state = &smartRouteState{}
		h.states[model] = state
	}
	return state
}

func smartRoutingPlatformsForGroup(group *Group) []string {
	if group == nil || strings.TrimSpace(group.Platform) == "" {
		return nil
	}
	switch group.Platform {
	case PlatformAnthropic, PlatformGemini:
		return []string{group.Platform, PlatformAntigravity}
	case PlatformComposite:
		return compositeOwnershipQueryPlatforms()
	default:
		return []string{group.Platform}
	}
}

func (s *GatewayService) buildSmartRouteCandidates(ctx context.Context, apiKey *APIKey, model string) ([]*Group, []smartRouteAttempt) {
	candidates := make([]*Group, 0, len(apiKey.RouteGroupIDs))
	attempts := make([]smartRouteAttempt, 0, len(apiKey.RouteGroupIDs))
	primaryPlatform := ""
	if apiKey.Group != nil {
		primaryPlatform = apiKey.Group.Platform
	}
	for i, groupID := range apiKey.RouteGroupIDs {
		group, err := s.groupRepo.GetByIDLite(ctx, groupID)
		if err != nil || group == nil {
			attempts = append(attempts, smartRouteAttempt{GroupID: groupID, Stage: "catalog", Reason: "group_unavailable"})
			continue
		}
		if !group.IsActive() {
			attempts = append(attempts, smartRouteAttempt{GroupID: groupID, Stage: "catalog", Reason: "group_inactive"})
			continue
		}
		if i == 0 {
			if primaryPlatform == "" {
				primaryPlatform = group.Platform
			}
		} else if group.Platform != primaryPlatform {
			attempts = append(attempts, smartRouteAttempt{GroupID: groupID, Stage: "catalog", Reason: "platform_mismatch"})
			continue
		}
		if group.Platform != primaryPlatform {
			attempts = append(attempts, smartRouteAttempt{GroupID: groupID, Stage: "catalog", Reason: "platform_mismatch"})
			continue
		}
		if !group.ModelAllowlist.Allows(model) {
			attempts = append(attempts, smartRouteAttempt{GroupID: groupID, Stage: "catalog", Reason: "model_not_allowed"})
			continue
		}
		platforms := smartRoutingPlatformsForGroup(group)
		accounts, err := s.accountRepo.ListModelAvailabilityCandidates(ctx, &group.ID, platforms, false)
		if err != nil {
			attempts = append(attempts, smartRouteAttempt{GroupID: groupID, Stage: "catalog", Reason: "account_catalog_error"})
			continue
		}
		modelSupported := false
		for j := range accounts {
			if s.gatewaySchedulingModelSupported(ctx, &accounts[j], model) {
				modelSupported = true
				break
			}
		}
		if !modelSupported {
			attempts = append(attempts, smartRouteAttempt{GroupID: groupID, Stage: "catalog", Reason: "model_not_in_catalog"})
			continue
		}
		candidates = append(candidates, group)
	}
	return candidates, attempts
}

func smartRouteReason(err error) string {
	if err == nil {
		return "selected"
	}
	if errors.Is(err, ErrNoAvailableAccounts) {
		return "no_available_accounts"
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return "context_canceled"
	}
	return "selection_failed: " + err.Error()
}

func formatSmartRouteAttempts(attempts []smartRouteAttempt) string {
	if len(attempts) == 0 {
		return "none"
	}
	parts := make([]string, 0, len(attempts))
	for _, attempt := range attempts {
		parts = append(parts, fmt.Sprintf("%d:%s:%s", attempt.GroupID, attempt.Stage, attempt.Reason))
	}
	return strings.Join(parts, ",")
}

func (s *GatewayService) logSmartRouteFailure(apiKey *APIKey, model string, state *smartRouteState) {
	if apiKey == nil || state == nil {
		return
	}
	slog.Warn("smart_routing_exhausted",
		"api_key_id", apiKey.ID,
		"model", model,
		"primary_group_id", derefGroupID(apiKey.GroupID),
		"attempted_groups", formatSmartRouteAttempts(state.attempts),
	)
}

func smartRoutingRouteListActive(ctx context.Context) bool {
	holder := requestAPIKeyHolderFromContext(ctx)
	return holder != nil && holder.apiKey != nil && holder.apiKey.SmartRoutingEnabled && len(holder.apiKey.RouteGroupIDs) > 1
}

func (s *GatewayService) smartRouteSelectionEnabled(ctx context.Context, requestedModel string) (*requestAPIKeyHolder, *APIKey) {
	if s == nil || strings.TrimSpace(requestedModel) == "" {
		return nil, nil
	}
	if forcePlatform, ok := ctx.Value(ctxkey.ForcePlatform).(string); ok && forcePlatform != "" {
		return nil, nil
	}
	holder := requestAPIKeyHolderFromContext(ctx)
	if holder == nil || holder.apiKey == nil {
		return nil, nil
	}
	apiKey := holder.apiKey
	if !apiKey.SmartRoutingEnabled || len(apiKey.RouteGroupIDs) <= 1 {
		return nil, nil
	}
	return holder, apiKey
}

func (s *GatewayService) prepareSmartRouteState(ctx context.Context, holder *requestAPIKeyHolder, apiKey *APIKey, model string) (*smartRouteState, error) {
	state := holder.stateFor(model)
	if state.initialized {
		return state, nil
	}
	candidates, attempts := s.buildSmartRouteCandidates(ctx, apiKey, model)
	state.candidates = candidates
	state.attempts = attempts
	state.initialized = true
	if len(candidates) == 0 {
		s.logSmartRouteFailure(apiKey, model, state)
		return nil, fmt.Errorf("%w supporting model: %s (smart routing: no candidate group has model)", ErrNoAvailableAccounts, model)
	}
	return state, nil
}

func applySmartRouteEffectiveGroup(apiKey *APIKey, group *Group) {
	if apiKey == nil || group == nil {
		return
	}
	if apiKey.GroupID != nil {
		*apiKey.GroupID = group.ID
	} else {
		id := group.ID
		apiKey.GroupID = &id
	}
	apiKey.Group = group
}

func (s *GatewayService) runSmartRouteFallback(ctx context.Context, state *smartRouteState, apiKey *APIKey, model string, selectGroup func(group *Group) error) (*Group, error) {
	var lastErr error
	for state.currentIndex < len(state.candidates) {
		group := state.candidates[state.currentIndex]
		selectErr := selectGroup(group)
		if selectErr == nil {
			applySmartRouteEffectiveGroup(apiKey, group)
			state.attempts = append(state.attempts, smartRouteAttempt{GroupID: group.ID, Stage: "selection", Reason: "selected"})
			return group, nil
		}
		state.attempts = append(state.attempts, smartRouteAttempt{GroupID: group.ID, Stage: "selection", Reason: smartRouteReason(selectErr)})
		lastErr = selectErr
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		state.currentIndex++
	}
	s.logSmartRouteFailure(apiKey, model, state)
	if lastErr != nil {
		return nil, fmt.Errorf("%w supporting model: %s (smart routing exhausted: %v)", ErrNoAvailableAccounts, model, lastErr)
	}
	return nil, fmt.Errorf("%w supporting model: %s (smart routing exhausted)", ErrNoAvailableAccounts, model)
}

// SelectAccountForModelWithExclusions selects an account, falling back across ordered
// route groups when the API key enables smart routing and multiple groups are configured.
func (s *GatewayService) SelectAccountForModelWithExclusions(ctx context.Context, groupID *int64, sessionHash string, requestedModel string, excludedIDs map[int64]struct{}) (*Account, error) {
	holder, apiKey := s.smartRouteSelectionEnabled(ctx, requestedModel)
	if holder == nil {
		return s.selectAccountForModelWithExclusionsSingleGroup(ctx, groupID, sessionHash, requestedModel, excludedIDs)
	}
	state, err := s.prepareSmartRouteState(ctx, holder, apiKey, requestedModel)
	if err != nil {
		return nil, err
	}
	var account *Account
	if _, err := s.runSmartRouteFallback(ctx, state, apiKey, requestedModel, func(group *Group) error {
		groupIDCopy := group.ID
		var selectErr error
		account, selectErr = s.selectAccountForModelWithExclusionsSingleGroup(ctx, &groupIDCopy, sessionHash, requestedModel, excludedIDs)
		return selectErr
	}); err != nil {
		return nil, err
	}
	return account, nil
}

// SelectAccountWithLoadAwareness wraps selection with smart-routing fallback.
func (s *GatewayService) SelectAccountWithLoadAwareness(ctx context.Context, groupID *int64, sessionHash string, requestedModel string, excludedIDs map[int64]struct{}, metadataUserID string, sub2apiUserID int64) (*AccountSelectionResult, error) {
	holder, apiKey := s.smartRouteSelectionEnabled(ctx, requestedModel)
	if holder == nil {
		return s.selectAccountWithLoadAwarenessSingleGroup(ctx, groupID, sessionHash, requestedModel, excludedIDs, metadataUserID, sub2apiUserID)
	}
	state, err := s.prepareSmartRouteState(ctx, holder, apiKey, requestedModel)
	if err != nil {
		return nil, err
	}
	var result *AccountSelectionResult
	if _, err := s.runSmartRouteFallback(ctx, state, apiKey, requestedModel, func(group *Group) error {
		groupIDCopy := group.ID
		var selectErr error
		result, selectErr = s.selectAccountWithLoadAwarenessSingleGroup(ctx, &groupIDCopy, sessionHash, requestedModel, excludedIDs, metadataUserID, sub2apiUserID)
		return selectErr
	}); err != nil {
		return nil, err
	}
	return result, nil
}
