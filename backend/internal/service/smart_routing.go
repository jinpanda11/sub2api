package service

import (
	"context"
	"sync"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
)

type requestAPIKeyContextKey struct{}

type activeRouteAttempt struct {
	sourceGroupID    int64
	effectiveGroupID int64
	model            string
	probeGen         uint64
	settled          bool
}

type requestAPIKeyHolder struct {
	apiKey *APIKey
	mu     sync.Mutex

	// entryGroupID/entryGroupPlatform capture the authenticated group before
	// smart routing mutates apiKey in place. They tell the route iterator
	// whether a candidate is the entry group and whether request-scoped
	// composite decisions were resolved for that entry group.
	entryGroupID       int64
	entryGroupPlatform string

	failedGroups   map[int64]int
	upstreamFailed bool
	active         *activeRouteAttempt
}

type requestAPIKeyContext struct {
	context.Context
	holder *requestAPIKeyHolder
}

// Value makes ctxkey.Group track the request key's effective group. Smart-routing
// selection updates apiKey.Group in place; without this indirection downstream
// scheduling, pricing, forwarding and usage would keep reading the entry group.
func (c *requestAPIKeyContext) Value(key any) any {
	if c == nil {
		return nil
	}
	if key == (requestAPIKeyContextKey{}) {
		return c.holder
	}
	if key == (ctxkey.Group) && c.holder != nil && c.holder.apiKey != nil &&
		IsGroupContextValid(c.holder.apiKey.Group) {
		return c.holder.apiKey.Group
	}
	return c.Context.Value(key)
}

// WithRequestAPIKey binds the request-scoped API key object to the request context.
// Smart-routing selection mutates this object's effective group so downstream
// forwarding, billing and usage logging all use the group that actually served.
func WithRequestAPIKey(ctx context.Context, apiKey *APIKey) context.Context {
	if ctx == nil || apiKey == nil {
		return ctx
	}
	holder := &requestAPIKeyHolder{
		apiKey:       apiKey,
		failedGroups: make(map[int64]int),
	}
	if apiKey.GroupID != nil {
		holder.entryGroupID = *apiKey.GroupID
	}
	if apiKey.Group != nil {
		holder.entryGroupPlatform = apiKey.Group.Platform
	}
	return &requestAPIKeyContext{
		Context: ctx,
		holder:  holder,
	}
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

func (h *requestAPIKeyHolder) markFailedGroup(groupID int64) {
	if h == nil || groupID <= 0 {
		return
	}
	h.mu.Lock()
	if h.failedGroups == nil {
		h.failedGroups = make(map[int64]int)
	}
	h.failedGroups[groupID]++
	h.upstreamFailed = true
	h.mu.Unlock()
}

func (h *requestAPIKeyHolder) failedGroupsSnapshot() map[int64]int {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.failedGroups) == 0 {
		return nil
	}
	out := make(map[int64]int, len(h.failedGroups))
	for k, v := range h.failedGroups {
		out[k] = v
	}
	return out
}

func (h *requestAPIKeyHolder) hasUpstreamFailure() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.upstreamFailed
}

func routeFailedGroups(ctx context.Context) map[int64]int {
	return requestAPIKeyHolderFromContext(ctx).failedGroupsSnapshot()
}

func requestHasUpstreamFailure(ctx context.Context) bool {
	return requestAPIKeyHolderFromContext(ctx).hasUpstreamFailure()
}

func markRouteGroupFailed(ctx context.Context, groupID int64) {
	requestAPIKeyHolderFromContext(ctx).markFailedGroup(groupID)
}

// routeGroupAllowedForSmartFailover reports whether a candidate group other
// than the entry group may be tried. Composite groups carry request-scoped
// route decisions resolved at admission from the entry group; switching into
// or out of one from the route iterator would reuse the wrong decision/body.
// Keeping composite as the entry group preserves its existing behavior while
// preventing cross-platform smart-routing failover from bypassing it.
func routeGroupAllowedForSmartFailover(ctx context.Context, group *Group) bool {
	if group == nil {
		return false
	}
	holder := requestAPIKeyHolderFromContext(ctx)
	if holder == nil || holder.entryGroupID <= 0 || group.ID == holder.entryGroupID {
		return true
	}
	if group.Platform == PlatformComposite || holder.entryGroupPlatform == PlatformComposite {
		return false
	}
	return true
}

// smartRoutingRouteListActive reports whether the request key has multiple
// smart-routing candidates active. Used by gateway fallback group resolution.
func smartRoutingRouteListActive(ctx context.Context) bool {
	holder := requestAPIKeyHolderFromContext(ctx)
	return holder != nil && holder.apiKey != nil && holder.apiKey.IsSmartRouting()
}

func setActiveRoute(ctx context.Context, apiKeyID int64, model, session string, sourceGroupID, effectiveGroupID int64, tracker *RouteGroupHealthTracker, probeGen uint64) func() {
	holder := requestAPIKeyHolderFromContext(ctx)
	if holder == nil {
		return nil
	}
	holder.mu.Lock()
	holder.active = &activeRouteAttempt{
		sourceGroupID:    sourceGroupID,
		effectiveGroupID: effectiveGroupID,
		model:            model,
		probeGen:         probeGen,
	}
	holder.mu.Unlock()
	return nil
}

// RecordDirectRouteSelection records route health attribution for keys that
// select directly (no smart-routing plan needed).
func RecordDirectRouteSelection(ctx context.Context, apiKeyID int64, model, session string, groupID int64) {
	_ = setActiveRoute(ctx, apiKeyID, model, session, groupID, groupID, nil, 0)
}

func settleActiveRoute(ctx context.Context, tracker *RouteGroupHealthTracker, fallbackModel string, outcome RouteHealthOutcome) {
	if tracker == nil {
		return
	}
	holder := requestAPIKeyHolderFromContext(ctx)
	if holder == nil {
		return
	}
	holder.mu.Lock()
	route := holder.active
	if route == nil || route.settled || route.sourceGroupID <= 0 {
		holder.mu.Unlock()
		return
	}
	route.settled = true
	groupID, model, probeGen := route.sourceGroupID, route.model, route.probeGen
	holder.mu.Unlock()
	if model == "" {
		model = fallbackModel
	}
	applyRouteGroupHealthOutcome(tracker, groupID, model, probeGen, outcome)
}

func requestFailedRouteGroups(ctx context.Context) map[int64]int {
	return routeFailedGroups(ctx)
}

// failActiveRoute records an upstream forward failure for the route group that
// was selected for the current request, and marks that group failed so the next
// failover selection in the same request prefers another candidate.
func failActiveRoute(ctx context.Context, tracker *RouteGroupHealthTracker, fallbackModel string) {
	holder := requestAPIKeyHolderFromContext(ctx)
	if holder == nil {
		return
	}
	holder.mu.Lock()
	route := holder.active
	if route == nil || route.settled || route.sourceGroupID <= 0 {
		holder.mu.Unlock()
		return
	}
	route.settled = true
	groupID, model, probeGen := route.sourceGroupID, route.model, route.probeGen
	holder.mu.Unlock()
	holder.markFailedGroup(groupID)
	if tracker == nil {
		return
	}
	if model == "" {
		model = fallbackModel
	}
	applyRouteGroupHealthOutcome(tracker, groupID, model, probeGen, RouteHealthOutcomeFailure)
}
