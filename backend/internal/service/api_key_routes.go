package service

import (
	"context"
	"errors"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
)

// UpstreamPlatformResolver maps a request model to the concrete account
// platform that should handle it.
type UpstreamPlatformResolver interface {
	UpstreamPlatformForModel(ctx context.Context, apiKey *APIKey, model string) (string, bool)
}

// CandidateGroupIDs returns the groups this key may actually be scheduled onto.
//
// Smart routing is an explicit opt-in: when SmartRoutingEnabled is false the key
// serves its bound group only. A stale or externally written route list must not
// turn one key into a multi-group route, otherwise selection would fan out over
// several groups while billing/session state still follows one group. Every
// selection entry point and RouteMode/RouteGroupCount share this one predicate.
func (k *APIKey) CandidateGroupIDs() []int64 {
	if k == nil {
		return nil
	}
	if !k.SmartRoutingEnabled {
		if k.GroupID != nil && *k.GroupID > 0 {
			return []int64{*k.GroupID}
		}
		return nil
	}
	if len(k.RouteGroupIDs) > 0 {
		seen := make(map[int64]struct{}, len(k.RouteGroupIDs))
		out := make([]int64, 0, len(k.RouteGroupIDs))
		for _, id := range k.RouteGroupIDs {
			if id <= 0 {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			out = append(out, id)
		}
		if len(out) > 0 {
			return out
		}
	}
	if k.GroupID != nil && *k.GroupID > 0 {
		return []int64{*k.GroupID}
	}
	return nil
}

const (
	APIKeyRouteModeNone   = "none"
	APIKeyRouteModeSingle = "single"
	APIKeyRouteModeSmart  = "smart"
)

func (k *APIKey) RouteGroupCount() int {
	return len(k.CandidateGroupIDs())
}

func (k *APIKey) IsSmartRouting() bool {
	// Smart routing is explicitly enabled by the API key. It also requires at
	// least two distinct usable candidates: with one candidate there is nothing
	// to route between, and the single-group path (with per-group billing,
	// sticky session and health settlement) is exactly equivalent. Both
	// CandidateGroupIDs and this predicate read the same flag, so a stale or
	// externally written route list on a key with the switch off can neither
	// enable multi-group selection nor change RouteMode.
	return k != nil && k.SmartRoutingEnabled && k.RouteGroupCount() > 1
}

func (k *APIKey) RouteMode() string {
	switch count := k.RouteGroupCount(); {
	case count <= 0:
		return APIKeyRouteModeNone
	case count == 1:
		return APIKeyRouteModeSingle
	default:
		return APIKeyRouteModeSmart
	}
}

func (k *APIKey) UsesRequestTargetPlatform() bool {
	if k == nil {
		return false
	}
	if k.Group != nil && k.Group.Platform == PlatformComposite {
		return true
	}
	return len(k.CandidateGroupIDs()) > 1
}

func groupAllowsRequestedModel(group *Group, model string) bool {
	if group == nil {
		return false
	}
	return group.ModelAllowlist.Allows(model)
}

func groupPlatformFitsRequest(groupPlatform, requestPlatform string) bool {
	groupPlatform = strings.TrimSpace(groupPlatform)
	requestPlatform = strings.TrimSpace(requestPlatform)
	if groupPlatform == "" || requestPlatform == "" {
		return true
	}
	if groupPlatform == requestPlatform || groupPlatform == PlatformComposite {
		return true
	}
	if groupPlatform == PlatformAntigravity && (requestPlatform == PlatformAnthropic || requestPlatform == PlatformGemini) {
		return true
	}
	return false
}

func groupUsableForRequest(group *Group, requestPlatform, model string, schedulablePlatforms ...map[string]struct{}) bool {
	if group == nil {
		return false
	}
	if !group.IsActive() {
		return false
	}
	if !groupAllowsRequestedModel(group, model) {
		return false
	}
	if groupPlatformFitsRequest(group.Platform, requestPlatform) {
		return true
	}
	var platforms map[string]struct{}
	if len(schedulablePlatforms) > 0 {
		platforms = schedulablePlatforms[0]
	}
	if len(platforms) == 0 {
		return false
	}
	if requestPlatform != "" {
		if _, ok := platforms[requestPlatform]; ok {
			return true
		}
	}
	for platform := range platforms {
		if groupPlatformFitsRequest(platform, requestPlatform) {
			return true
		}
	}
	return false
}

func cloneAPIKeyWithGroupID(apiKey *APIKey, group *Group) *APIKey {
	if apiKey == nil {
		return nil
	}
	cloned := *apiKey
	if group != nil {
		id := group.ID
		cloned.GroupID = &id
		cloned.Group = group
	}
	return &cloned
}

func applyRouteGroupToAPIKey(apiKey *APIKey, group *Group) {
	if apiKey == nil || group == nil {
		return
	}
	if apiKey.GroupID != nil {
		// Keep the original pointer so header-override scopes that already hold
		// *apiKey.GroupID observe the effective route group after failover.
		*apiKey.GroupID = group.ID
	} else {
		id := group.ID
		apiKey.GroupID = &id
	}
	apiKey.Group = group
}

// ContextWithAPIKeyRoute carries the selected billing group into scheduling and
// forwarding. For composite routes the API key still owns the parent group.
func ContextWithAPIKeyRoute(ctx context.Context, key *APIKey) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if key == nil || key.GroupID == nil || key.Group == nil || key.Group.ID != *key.GroupID {
		return ctx
	}
	return context.WithValue(ctx, ctxkey.Group, key.Group)
}

func apiKeyRouteGroupAllowed(key *APIKey) bool {
	if key == nil || key.User == nil || key.GroupID == nil || key.Group == nil ||
		key.Group.ID != *key.GroupID || !key.Group.IsActive() {
		return false
	}
	return key.User.CanBindGroup(key.Group.ID, key.Group.IsExclusive)
}

func (s *GatewayService) lookupRouteGroup(ctx context.Context, apiKey *APIKey, groupID int64) (*Group, error) {
	if apiKey != nil && apiKey.Group != nil && apiKey.Group.ID == groupID {
		return apiKey.Group, nil
	}
	if s != nil {
		// Snapshot-first: the plan already read these groups, and the lite view
		// skips the account-count aggregate on every candidate.
		return s.newRouteCandidateResolver(apiKey).group(ctx, groupID)
	}
	return nil, ErrGroupNotFound
}

// UpstreamPlatformForModel prefers the platform of a candidate group that can
// serve the requested model. It is intentionally catalog-light: account-level
// selection still validates each candidate before serving.
func (s *GatewayService) UpstreamPlatformForModel(ctx context.Context, apiKey *APIKey, model string) (string, bool) {
	if s == nil || apiKey == nil {
		return "", false
	}
	ids := apiKey.CandidateGroupIDs()
	if len(ids) == 0 && apiKey.Group != nil {
		ids = []int64{apiKey.Group.ID}
	}
	model = strings.TrimSpace(model)
	detected, detectedOK := DetectModelPlatform(model)
	groups := make([]*Group, 0, len(ids))
	resolver := s.newRouteCandidateResolver(apiKey)
	for _, gid := range ids {
		group, err := resolver.group(ctx, gid)
		if err != nil || group == nil || !group.IsActive() {
			continue
		}
		if !groupAllowsRequestedModel(group, model) {
			continue
		}
		groups = append(groups, group)
	}
	if len(groups) == 0 {
		return "", false
	}
	if detectedOK {
		for _, group := range groups {
			if groupPlatformFitsRequest(group.Platform, detected) {
				return detected, true
			}
		}
	}
	// Unknown model: only resolve when all candidates agree on one platform.
	first := groups[0].Platform
	for _, group := range groups[1:] {
		if group.Platform != first {
			return "", false
		}
	}
	return first, true
}

func shouldContinueAlongKeyRoutes(err error) bool {
	if err == nil {
		return false
	}
	return isNoAvailableRouteError(err) || errorsIs(err, ErrSchedulerCacheNotReady, ErrClaudeCodeOnly, ErrNoAvailableCompactAccounts, ErrGroupNotFound)
}

func errorsIs(err error, targets ...error) bool {
	for _, target := range targets {
		if target != nil && errors.Is(err, target) {
			return true
		}
	}
	return false
}

func isNoAvailableRouteError(err error) bool {
	return errors.Is(err, ErrNoAvailableAccounts)
}
