package service

import (
	"context"
	"log/slog"
	"sync"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
)

type requestAPIKeyContextKey struct{}

// routeAttemptGate is the single settlement gate shared by every view of one
// active route attempt: the request-scoped holder and any immutable snapshots
// attached to detached (async billing) contexts. Whoever claims the gate first
// settles the attempt; later settle/fail/release calls become no-ops, and the
// cancellation cleanup registered on the request context is stopped.
type routeAttemptGate struct {
	mu          sync.Mutex
	settled     bool
	stopCleanup func() bool
}

// claim marks the attempt settled. It returns the cancellation-cleanup stop
// function (possibly nil) and false when the attempt was already settled.
func (g *routeAttemptGate) claim() (stop func() bool, ok bool) {
	if g == nil {
		return nil, false
	}
	g.mu.Lock()
	if g.settled {
		g.mu.Unlock()
		return nil, false
	}
	g.settled = true
	stop = g.stopCleanup
	g.stopCleanup = nil
	g.mu.Unlock()
	return stop, true
}

// reset re-arms a settled attempt so a same-account retry in the same request
// can settle health again.
func (g *routeAttemptGate) reset() bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.settled {
		return false
	}
	g.settled = false
	return true
}

// installStop stores the cancellation-cleanup stop function. When the gate was
// already settled concurrently, stop is invoked immediately so the detached
// AfterFunc cannot release a probe another path already settled.
func (g *routeAttemptGate) installStop(stop func() bool) {
	if g == nil {
		if stop != nil {
			stop()
		}
		return
	}
	g.mu.Lock()
	if g.settled {
		g.mu.Unlock()
		if stop != nil {
			stop()
		}
		return
	}
	previous := g.stopCleanup
	g.stopCleanup = stop
	g.mu.Unlock()
	if previous != nil {
		previous()
	}
}

// activeRouteAttempt records the route group that was selected for the current
// request attempt. The fields are immutable after creation; only the shared
// gate carries mutable settlement state so snapshots stay race-free.
type activeRouteAttempt struct {
	apiKeyID         int64
	sourceGroupID    int64
	effectiveGroupID int64
	model            string
	sessionHash      string
	probeGen         uint64
	tracker          *RouteGroupHealthTracker
	gate             *routeAttemptGate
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

// setActiveRoute records the route attempt selected for this request and arms
// its lifecycle: when the request context is canceled before the attempt is
// settled, the half-open probe (if any) is released without recording a
// failure. Local routing keeps the attempt on the request-scoped holder;
// WithRouteHealthOutcomeContext copies the same attempt into detached async
// contexts.
func setActiveRoute(ctx context.Context, apiKeyID int64, model, session string, sourceGroupID, effectiveGroupID int64, tracker *RouteGroupHealthTracker, probeGen uint64) func() {
	holder := requestAPIKeyHolderFromContext(ctx)
	if holder == nil {
		return nil
	}
	attempt := &activeRouteAttempt{
		apiKeyID:         apiKeyID,
		sourceGroupID:    sourceGroupID,
		effectiveGroupID: effectiveGroupID,
		model:            model,
		sessionHash:      session,
		probeGen:         probeGen,
		tracker:          tracker,
		gate:             &routeAttemptGate{},
	}
	holder.mu.Lock()
	previous := holder.active
	holder.active = attempt
	holder.mu.Unlock()
	// A replaced attempt can no longer settle. Stop its cancellation cleanup and
	// release any probe it still owns so a half-open slot cannot stay occupied.
	releaseRouteAttemptProbe(previous)
	if ctx != nil && ctx.Done() != nil && probeGen > 0 {
		attempt.gate.installStop(context.AfterFunc(ctx, func() {
			releaseRouteAttemptProbe(attempt)
		}))
	}
	return nil
}

// releaseRouteAttemptProbe claims an attempt and releases its half-open probe
// without recording success or failure. Settled attempts are left untouched, so
// repeated (or racing) release calls are no-ops.
func releaseRouteAttemptProbe(attempt *activeRouteAttempt) {
	if attempt == nil || attempt.gate == nil {
		return
	}
	stop, ok := attempt.gate.claim()
	if !ok {
		return
	}
	if stop != nil {
		stop()
	}
	releaseRouteAttemptProbeClaimed(attempt)
}

// RouteHealthOutcomeSnapshot is the immutable view of the active route attempt
// attached to a detached async context. Snapshots share the attempt's
// settlement gate, so the main request path and an async billing path settle
// the same attempt exactly once.
type RouteHealthOutcomeSnapshot struct {
	attempt *activeRouteAttempt
}

type routeHealthOutcomeContextKey struct{}

func routeHealthOutcomeSkipped(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	skipped, _ := ctx.Value(routeHealthOutcomeSkippedContextKey{}).(bool)
	return skipped
}

// activeRouteAttemptFromContext resolves the attempt a settle/release call
// refers to. A snapshot attached to a detached context wins over the holder so
// a late async settlement cannot target a newer attempt that replaced it.
func activeRouteAttemptFromContext(ctx context.Context) *activeRouteAttempt {
	if ctx == nil {
		return nil
	}
	if snapshot, ok := ctx.Value(routeHealthOutcomeContextKey{}).(*RouteHealthOutcomeSnapshot); ok && snapshot != nil && snapshot.attempt != nil {
		return snapshot.attempt
	}
	holder := requestAPIKeyHolderFromContext(ctx)
	if holder == nil {
		return nil
	}
	holder.mu.Lock()
	defer holder.mu.Unlock()
	return holder.active
}

// claimActiveRouteAttempt resolves and settles the attempt referred to by ctx.
// It returns the attempt when this call won the settlement gate.
func claimActiveRouteAttempt(ctx context.Context) (*activeRouteAttempt, bool) {
	if routeHealthOutcomeSkipped(ctx) {
		return nil, false
	}
	attempt := activeRouteAttemptFromContext(ctx)
	if attempt == nil || attempt.gate == nil || attempt.sourceGroupID <= 0 {
		return nil, false
	}
	stop, ok := attempt.gate.claim()
	if !ok {
		return nil, false
	}
	if stop != nil {
		stop()
	}
	return attempt, true
}

// ReleaseActiveRouteProbe resolves the request's active attempt without
// recording health: the half-open probe is released and no failure/success is
// attributed. Handlers call it on early rejection paths (billing admission,
// concurrency slot failure, profit-gate veto, policy interception) where no
// upstream forward happened. Repeated calls are no-ops.
func ReleaseActiveRouteProbe(ctx context.Context) {
	if attempt, ok := claimActiveRouteAttempt(ctx); ok {
		releaseRouteAttemptProbeClaimed(attempt)
	}
}

func releaseRouteAttemptProbeClaimed(attempt *activeRouteAttempt) {
	if attempt == nil || attempt.probeGen <= 0 || attempt.tracker == nil || attempt.sourceGroupID <= 0 {
		return
	}
	attempt.tracker.ReleaseProbe(attempt.sourceGroupID, attempt.model, attempt.probeGen)
}

// ResetActiveRouteAttemptOutcome re-arms the active attempt so a same-account
// retry inside the same request can settle route health again instead of being
// blocked by the previous attempt's failure. It never records health; when the
// request context is still alive and the attempt still owns a probe, the
// cancellation cleanup is re-registered so a canceled retry still releases it.
func ResetActiveRouteAttemptOutcome(ctx context.Context) bool {
	attempt := activeRouteAttemptFromContext(ctx)
	if attempt == nil || attempt.gate == nil {
		return false
	}
	if !attempt.gate.reset() {
		return false
	}
	if ctx != nil && ctx.Done() != nil && ctx.Err() == nil && attempt.probeGen > 0 {
		attempt.gate.installStop(context.AfterFunc(ctx, func() {
			releaseRouteAttemptProbe(attempt)
		}))
	}
	return true
}

// RecordDirectRouteSelection records route health attribution for keys that
// select directly (no smart-routing plan needed).
func RecordDirectRouteSelection(ctx context.Context, apiKeyID int64, model, session string, groupID int64) {
	_ = setActiveRoute(ctx, apiKeyID, model, session, groupID, groupID, nil, 0)
}

// settleActiveRoute settles the request's active attempt with a forward
// outcome. It prefers the attempt's own tracker so detached snapshots settle
// against the tracker that claimed the probe. A canceled request context only
// releases its probe (neutral): a cancellation is not group health evidence.
func settleActiveRoute(ctx context.Context, tracker *RouteGroupHealthTracker, fallbackModel string, outcome RouteHealthOutcome) {
	attempt, ok := claimActiveRouteAttempt(ctx)
	if !ok {
		return
	}
	if attempt.tracker != nil {
		tracker = attempt.tracker
	}
	if ctx != nil && ctx.Err() != nil {
		releaseRouteAttemptProbeClaimed(attempt)
		return
	}
	if tracker == nil {
		return
	}
	model := attempt.model
	if model == "" {
		model = fallbackModel
	}
	applyRouteGroupHealthOutcome(tracker, attempt.sourceGroupID, model, attempt.probeGen, outcome)
}

func requestFailedRouteGroups(ctx context.Context) map[int64]int {
	return routeFailedGroups(ctx)
}

// failActiveRoute records an upstream forward failure for the route group that
// was selected for the current request, marks that group failed so the next
// failover selection in the same request prefers another candidate, and deletes
// the session's route group binding (CAS, only when it still points at the
// failed group). A canceled request context is treated as neutral: it releases
// its own probe but never cools the group.
func failActiveRoute(ctx context.Context, tracker *RouteGroupHealthTracker, fallbackModel string, bindingDeleter RouteGroupBindingDeleter) {
	attempt, ok := claimActiveRouteAttempt(ctx)
	if !ok {
		return
	}
	if attempt.tracker != nil {
		tracker = attempt.tracker
	}
	if ctx != nil && ctx.Err() != nil {
		releaseRouteAttemptProbeClaimed(attempt)
		return
	}
	markRouteGroupFailed(ctx, attempt.sourceGroupID)
	if tracker != nil {
		model := attempt.model
		if model == "" {
			model = fallbackModel
		}
		applyRouteGroupHealthOutcome(tracker, attempt.sourceGroupID, model, attempt.probeGen, RouteHealthOutcomeFailure)
	}
	deleteRouteGroupBindingOnFailure(ctx, bindingDeleter, attempt)
}

// deleteRouteGroupBindingOnFailure asks the gateway cache to delete the route
// group binding of the failed session. The delete is compare-and-delete against
// the failed group so a concurrent re-bind survives; a cache without the
// capability (or a missing session/api key) simply skips it.
func deleteRouteGroupBindingOnFailure(ctx context.Context, deleter RouteGroupBindingDeleter, attempt *activeRouteAttempt) {
	if deleter == nil || attempt == nil {
		return
	}
	if attempt.apiKeyID <= 0 || attempt.sessionHash == "" || attempt.sourceGroupID <= 0 {
		return
	}
	base := ctx
	if base == nil {
		base = context.Background()
	}
	deleteCtx, cancel := context.WithTimeout(context.WithoutCancel(base), routeGroupBindingTimeout)
	defer cancel()
	if err := deleter.DeleteRouteGroup(deleteCtx, attempt.apiKeyID, normalizeRouteModel(attempt.model), attempt.sessionHash, attempt.sourceGroupID); err != nil {
		slog.Debug("route_group.delete_on_failure_failed",
			"api_key_id", attempt.apiKeyID,
			"group_id", attempt.sourceGroupID,
			"error", err,
		)
	}
}
