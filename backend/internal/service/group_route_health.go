package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// Real-time health and exponential cooldown for smart-routing groups.
//
// ChannelMonitorV2 snapshots aggregate over a 1h window with a 2m cache TTL,
// which is too slow to react when a cheap upstream group suddenly starts failing
// (or when the monitor is disabled). This lightweight in-memory tracker catches
// live failures per (group, model), demotes cooling groups behind healthy ones,
// and lets a single half-open probe verify recovery once cooldown expires.
const (
	routeHealthWindow          = 60 * time.Second
	routeHealthConsecutiveTrip = 3
	routeHealthRatioMinSamples = 6
	routeHealthRatioTrip       = 0.50
	routeHealthCooldownBase    = 15 * time.Second
	routeHealthCooldownCap     = 300 * time.Second
	routeHealthProbeTimeout    = 60 * time.Second
	routeHealthMaxEntries      = 5000
	routeHealthMaxWindowEvents = 64
	routeHealthMaxModelLen     = 256
)

type routeGroupHealthKey struct {
	groupID int64
	model   string
}

func normalizeRouteHealthModel(model string) string {
	m := normalizeRouteModel(model)
	if len(m) > routeHealthMaxModelLen {
		sum := sha256.Sum256([]byte(m))
		return "sha256:" + hex.EncodeToString(sum[:16])
	}
	return m
}

type routeHealthEvent struct {
	at      time.Time
	success bool
}

type routeGroupHealthState uint8

const (
	routeGroupHealthy routeGroupHealthState = iota
	routeGroupCooling
	routeGroupProbeOccupied
)

// RouteHealthOutcome classifies how a completed forward result affects
// smart-routing group health without coupling health to billing eligibility.
type RouteHealthOutcome uint8

const (
	RouteHealthOutcomeSuccess RouteHealthOutcome = iota
	// RouteHealthOutcomeNeutral resolves any claimed half-open probe without
	// clearing cooldown or recording an upstream provider failure (e.g.
	// cyber_policy refusal, request-scoped rejection, zero-output disconnect).
	RouteHealthOutcomeNeutral
	// RouteHealthOutcomeFailure records an upstream provider failure (and
	// escalates backoff if this request owns the active half-open probe),
	// e.g. Gemini HTTP 200 INTERNAL/UNAVAILABLE error envelopes.
	RouteHealthOutcomeFailure
)

type routeGroupHealthEntry struct {
	cooldownLevel  int
	cooldownUntil  time.Time
	probeInFlight  bool
	probeStartedAt time.Time
	probeGen       uint64
	lastTouched    time.Time
	events         []routeHealthEvent
}

// RouteGroupHealthTracker tracks short-term per-(group, model) failures and
// exponential cooldowns for smart-routing failover.
type RouteGroupHealthTracker struct {
	mu           sync.Mutex
	entries      map[routeGroupHealthKey]*routeGroupHealthEntry
	nextProbeGen uint64
	now          func() time.Time
}

func NewRouteGroupHealthTracker() *RouteGroupHealthTracker {
	return &RouteGroupHealthTracker{
		entries: make(map[routeGroupHealthKey]*routeGroupHealthEntry),
		now:     time.Now,
	}
}

func (t *RouteGroupHealthTracker) clock() time.Time {
	if t != nil && t.now != nil {
		return t.now()
	}
	return time.Now()
}

func (e *routeGroupHealthEntry) hasActiveCooldownOrProbe(now time.Time) bool {
	if !e.cooldownUntil.IsZero() && now.Before(e.cooldownUntil) {
		return true
	}
	return e.probeInFlight && now.Sub(e.probeStartedAt) < routeHealthProbeTimeout
}

func (t *RouteGroupHealthTracker) getOrCreateLocked(key routeGroupHealthKey, now time.Time) *routeGroupHealthEntry {
	if t.entries == nil {
		t.entries = make(map[routeGroupHealthKey]*routeGroupHealthEntry)
	}
	if entry, ok := t.entries[key]; ok {
		entry.lastTouched = now
		return entry
	}
	if len(t.entries) >= routeHealthMaxEntries && !t.evictOldestLocked(now) {
		return nil
	}
	// Detach inserted map key from any large caller request buffer.
	ownedKey := routeGroupHealthKey{
		groupID: key.groupID,
		model:   strings.Clone(key.model),
	}
	entry := &routeGroupHealthEntry{lastTouched: now}
	t.entries[ownedKey] = entry
	return entry
}

func (t *RouteGroupHealthTracker) evictOldestLocked(now time.Time) bool {
	cutoff := now.Add(-routeHealthCooldownCap * 2)
	removed := 0
	for k, e := range t.entries {
		if e.lastTouched.Before(cutoff) && !e.hasActiveCooldownOrProbe(now) {
			delete(t.entries, k)
			removed++
		}
	}
	if removed > 0 || len(t.entries) < routeHealthMaxEntries {
		return true
	}
	var oldestKey routeGroupHealthKey
	var oldestAt time.Time
	found := false
	for k, e := range t.entries {
		if e.hasActiveCooldownOrProbe(now) {
			continue
		}
		if !found || e.lastTouched.Before(oldestAt) {
			oldestKey = k
			oldestAt = e.lastTouched
			found = true
		}
	}
	if !found {
		return false
	}
	delete(t.entries, oldestKey)
	return true
}

func (e *routeGroupHealthEntry) pruneEvents(now time.Time) {
	if len(e.events) == 0 {
		return
	}
	cutoff := now.Add(-routeHealthWindow)
	keep := 0
	for keep < len(e.events) && e.events[keep].at.Before(cutoff) {
		keep++
	}
	if keep > 0 {
		copy(e.events, e.events[keep:])
		e.events = e.events[:len(e.events)-keep]
	}
}

func (e *routeGroupHealthEntry) appendEvent(now time.Time, success bool) {
	e.pruneEvents(now)
	if len(e.events) >= routeHealthMaxWindowEvents {
		copy(e.events, e.events[1:])
		e.events[len(e.events)-1] = routeHealthEvent{at: now, success: success}
		return
	}
	e.events = append(e.events, routeHealthEvent{at: now, success: success})
}

func (e *routeGroupHealthEntry) trailingConsecutiveFailures() int {
	count := 0
	for i := len(e.events) - 1; i >= 0; i-- {
		if e.events[i].success {
			break
		}
		count++
	}
	return count
}

func (e *routeGroupHealthEntry) windowFailureRatio() (total int, ratio float64) {
	total = len(e.events)
	if total == 0 {
		return 0, 0
	}
	failed := 0
	for _, ev := range e.events {
		if !ev.success {
			failed++
		}
	}
	return total, float64(failed) / float64(total)
}

func routeHealthBackoff(level int) time.Duration {
	if level <= 1 {
		return routeHealthCooldownBase
	}
	d := routeHealthCooldownBase
	for i := 1; i < level; i++ {
		if d >= routeHealthCooldownCap/2 {
			return routeHealthCooldownCap
		}
		d *= 2
	}
	if d > routeHealthCooldownCap {
		return routeHealthCooldownCap
	}
	return d
}

// RecordSuccess clears any active cooldown or half-open probe for (groupID, model)
// so traffic can return immediately to the recovered group. It also retains
// successes in the bounded sliding window so an isolated cluster of errors after
// many successes does not falsely trip the failure-ratio threshold.
func (t *RouteGroupHealthTracker) RecordSuccess(groupID int64, model string) {
	t.RecordSuccessWithProbeGen(groupID, model, 0)
}

// RecordSuccessWithProbeGen records a successful forward for (groupID, model).
// When probeGen is non-zero (a half-open probe completion), cooldown/probe state
// is cleared only if probeGen still matches the live probe (or no replacement
// cooldown/probe is active), preventing a delayed probe completion from clearing
// a newer replacement probe or fresh cooldown. When probeGen is zero (a normal
// non-probe success), any live in-flight probe owned by another request is left
// intact while ordinary cooldown fallback successes still heal immediately.
func (t *RouteGroupHealthTracker) RecordSuccessWithProbeGen(groupID int64, model string, probeGen uint64) {
	if t == nil || groupID <= 0 {
		return
	}
	key := routeGroupHealthKey{groupID: groupID, model: normalizeRouteHealthModel(model)}

	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.clock()
	entry := t.getOrCreateLocked(key, now)
	if entry == nil {
		return
	}
	entry.appendEvent(now, true)
	liveProbe := entry.probeInFlight && now.Sub(entry.probeStartedAt) < routeHealthProbeTimeout
	if probeGen > 0 {
		if entry.probeInFlight && entry.probeGen == probeGen {
			entry.cooldownLevel = 0
			entry.cooldownUntil = time.Time{}
			entry.probeInFlight = false
			entry.probeStartedAt = time.Time{}
			entry.probeGen = 0
			return
		}
		if entry.hasActiveCooldownOrProbe(now) {
			return
		}
	} else if liveProbe {
		// Do not let an unrelated non-probe success (e.g. a long stream started
		// before cooldown) clear another request's in-flight half-open probe.
		return
	}
	entry.cooldownLevel = 0
	entry.cooldownUntil = time.Time{}
	entry.probeInFlight = false
	entry.probeStartedAt = time.Time{}
	entry.probeGen = 0
}

// RecordFailure records an upstream failure for (groupID, model) and opens or
// escalates an exponential cooldown when the failure threshold is reached.
func (t *RouteGroupHealthTracker) RecordFailure(groupID int64, model string) {
	t.RecordFailureWithProbeGen(groupID, model, 0)
}

// RecordFailureWithProbeGen records an upstream failure for (groupID, model).
// Half-open probe escalation is applied only when probeGen matches the live
// probe claim so an unrelated or stale failure cannot clear another request's
// active probe or prematurely double its cooldown.
func (t *RouteGroupHealthTracker) RecordFailureWithProbeGen(groupID int64, model string, probeGen uint64) {
	if t == nil || groupID <= 0 {
		return
	}
	key := routeGroupHealthKey{groupID: groupID, model: normalizeRouteHealthModel(model)}

	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.clock()
	entry := t.getOrCreateLocked(key, now)
	if entry == nil {
		return
	}
	entry.appendEvent(now, false)

	// A failed half-open probe immediately re-enters cooldown with doubled duration,
	// but only when the failing attempt owns the active probe generation.
	if probeGen > 0 && entry.probeInFlight && entry.probeGen == probeGen {
		entry.probeInFlight = false
		entry.probeStartedAt = time.Time{}
		entry.probeGen = 0
		entry.cooldownLevel++
		entry.cooldownUntil = now.Add(routeHealthBackoff(entry.cooldownLevel))
		return
	}

	// Another request currently owns a live half-open probe: retain this failure
	// in the sliding window without clearing or escalating the live probe.
	if entry.probeInFlight && now.Sub(entry.probeStartedAt) < routeHealthProbeTimeout {
		return
	}

	// Already in active cooldown: leave the current deadline intact.
	if !entry.cooldownUntil.IsZero() && now.Before(entry.cooldownUntil) {
		return
	}

	consecutive := entry.trailingConsecutiveFailures()
	total, ratio := entry.windowFailureRatio()
	tripped := consecutive >= routeHealthConsecutiveTrip ||
		(total >= routeHealthRatioMinSamples && ratio >= routeHealthRatioTrip)
	if !tripped {
		return
	}
	if entry.cooldownLevel <= 0 {
		entry.cooldownLevel = 1
	} else {
		entry.cooldownLevel++
	}
	entry.cooldownUntil = now.Add(routeHealthBackoff(entry.cooldownLevel))
}

// IsCooling reports whether (groupID, model) is currently cooling down or has a
// half-open probe already in flight, without mutating probe state.
func (t *RouteGroupHealthTracker) IsCooling(groupID int64, model string) bool {
	if t == nil || groupID <= 0 {
		return false
	}
	key := routeGroupHealthKey{groupID: groupID, model: normalizeRouteHealthModel(model)}

	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.clock()
	entry, ok := t.entries[key]
	if !ok || entry.cooldownUntil.IsZero() {
		return false
	}
	if now.Before(entry.cooldownUntil) {
		return true
	}
	return entry.probeInFlight && now.Sub(entry.probeStartedAt) < routeHealthProbeTimeout
}

// Evaluate checks (groupID, model) for routing. When cooldown has expired and no
// probe is active, it atomically claims a single-flight half-open probe and
// returns its non-zero generation token so cleanup only releases its own claim.
// When another probe is already active, it reports routeGroupProbeOccupied with
// that probe's expiration time so callers know when the next claim can proceed.
func (t *RouteGroupHealthTracker) Evaluate(groupID int64, model string) (state routeGroupHealthState, retryAfter time.Time, probeGen uint64) {
	if t == nil || groupID <= 0 {
		return routeGroupHealthy, time.Time{}, 0
	}
	key := routeGroupHealthKey{groupID: groupID, model: normalizeRouteHealthModel(model)}

	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.clock()
	entry, ok := t.entries[key]
	if !ok || entry.cooldownUntil.IsZero() {
		return routeGroupHealthy, time.Time{}, 0
	}
	entry.lastTouched = now
	if now.Before(entry.cooldownUntil) {
		return routeGroupCooling, entry.cooldownUntil, 0
	}
	if entry.probeInFlight && now.Sub(entry.probeStartedAt) < routeHealthProbeTimeout {
		return routeGroupProbeOccupied, entry.probeStartedAt.Add(routeHealthProbeTimeout), 0
	}
	t.nextProbeGen++
	entry.probeInFlight = true
	entry.probeStartedAt = now
	entry.probeGen = t.nextProbeGen
	return routeGroupHealthy, time.Time{}, entry.probeGen
}

// ReleaseProbe releases a previously claimed half-open probe only when gen
// still matches the active probe generation, preventing a late cleanup from
// clearing a newer caller's probe slot.
func (t *RouteGroupHealthTracker) ReleaseProbe(groupID int64, model string, gen uint64) {
	if t == nil || groupID <= 0 || gen == 0 {
		return
	}
	key := routeGroupHealthKey{groupID: groupID, model: normalizeRouteHealthModel(model)}

	t.mu.Lock()
	defer t.mu.Unlock()
	if entry, ok := t.entries[key]; ok && entry.probeInFlight && entry.probeGen == gen {
		entry.probeInFlight = false
		entry.probeStartedAt = time.Time{}
		entry.probeGen = 0
	}
}

var (
	defaultRouteHealthMu      sync.RWMutex
	defaultRouteHealthTracker = NewRouteGroupHealthTracker()
)

// DefaultRouteGroupHealthTracker returns the process-wide smart-routing health tracker.
func DefaultRouteGroupHealthTracker() *RouteGroupHealthTracker {
	defaultRouteHealthMu.RLock()
	tracker := defaultRouteHealthTracker
	defaultRouteHealthMu.RUnlock()
	return tracker
}

// SetDefaultRouteGroupHealthTracker replaces the process-wide tracker (used by tests).
func SetDefaultRouteGroupHealthTracker(tracker *RouteGroupHealthTracker) {
	defaultRouteHealthMu.Lock()
	defaultRouteHealthTracker = tracker
	defaultRouteHealthMu.Unlock()
}

// SetRouteGroupHealthTracker installs an explicit health tracker on GatewayService.
func (s *GatewayService) SetRouteGroupHealthTracker(tracker *RouteGroupHealthTracker) {
	if s == nil {
		return
	}
	s.routeHealth = tracker
}

func (s *GatewayService) routeGroupHealthTracker() *RouteGroupHealthTracker {
	if s != nil && s.routeHealth != nil {
		return s.routeHealth
	}
	return DefaultRouteGroupHealthTracker()
}

// SetRouteGroupHealthTracker installs an explicit health tracker on OpenAIGatewayService.
func (s *OpenAIGatewayService) SetRouteGroupHealthTracker(tracker *RouteGroupHealthTracker) {
	if s == nil {
		return
	}
	s.routeHealth = tracker
}

func (s *OpenAIGatewayService) routeGroupHealthTracker() *RouteGroupHealthTracker {
	if s != nil && s.routeHealth != nil {
		return s.routeHealth
	}
	return DefaultRouteGroupHealthTracker()
}

type routeHealthOutcomeSkippedContextKey struct{}

// WithRouteHealthOutcomeSkipped marks a detached async billing submission so it
// does not claim/settle the active route health state.
func WithRouteHealthOutcomeSkipped(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, routeHealthOutcomeSkippedContextKey{}, true)
}

// WithRouteHealthOutcomeContext attaches an immutable snapshot of the parent
// request's active route attempt to a detached context (e.g. an async billing
// submission). The snapshot shares the attempt's settlement gate, so a late
// settle/fail/release after the request holder is gone still resolves the probe
// and health exactly once; the main path and the async path cannot both write.
func WithRouteHealthOutcomeContext(parent context.Context, base context.Context) context.Context {
	if base == nil {
		base = context.Background()
	}
	if routeHealthOutcomeSkipped(parent) || routeHealthOutcomeSkipped(base) {
		return base
	}
	attempt := activeRouteAttemptFromContext(parent)
	if attempt == nil {
		return base
	}
	if existing, ok := base.Value(routeHealthOutcomeContextKey{}).(*RouteHealthOutcomeSnapshot); ok && existing != nil && existing.attempt == attempt {
		return base
	}
	return context.WithValue(base, routeHealthOutcomeContextKey{}, &RouteHealthOutcomeSnapshot{attempt: attempt})
}

func applyRouteGroupHealthOutcome(tracker *RouteGroupHealthTracker, groupID int64, model string, probeGen uint64, outcome RouteHealthOutcome) {
	if tracker == nil || groupID <= 0 {
		return
	}
	switch outcome {
	case RouteHealthOutcomeSuccess:
		tracker.RecordSuccessWithProbeGen(groupID, model, probeGen)
	case RouteHealthOutcomeFailure:
		tracker.RecordFailureWithProbeGen(groupID, model, probeGen)
	case RouteHealthOutcomeNeutral:
		if probeGen > 0 {
			tracker.ReleaseProbe(groupID, model, probeGen)
		}
	}
}

// SettleRouteGroupForwardResult records route health on successful/failed forwards.
func (s *GatewayService) SettleRouteGroupForwardResult(ctx context.Context, c *gin.Context, apiKey *APIKey, clientRequestedModel string, result *ForwardResult) {
	if s == nil || result == nil {
		return
	}
	outcome := classifyGatewayForwardRouteOutcome(result, forwardedResponseStatus(c), forwardWroteOutput(c))
	if GetOpsCyberPolicy(c) != nil || (outcome != RouteHealthOutcomeSuccess && IsOpsRequestScopedError(c)) {
		// A cyber/safeguard refusal is a request-level result, and other
		// request-scoped failures (client payload, cache miss) are equally not
		// evidence about the group: resolve the probe without cooling and
		// without healing.
		outcome = RouteHealthOutcomeNeutral
	}
	settleActiveRoute(ctx, s.routeGroupHealthTracker(), firstNonEmptyModel(clientRequestedModel, result.Model), outcome)
}

// forwardedResponseStatus returns the status the forward wrote to the client.
// It is 0 when the forward could not have written one (e.g. an in-band WS
// success). A status >= 400 that the service itself passed through means the
// result is an error body, never a health success.
func forwardedResponseStatus(c *gin.Context) int {
	if c == nil || c.Writer == nil {
		return 0
	}
	return c.Writer.Status()
}

// forwardWroteOutput reports whether the forward wrote any bytes to the client.
// A stream result without a first token/usage but with written bytes (e.g. an
// emulated web-search stream) did deliver output and is not zero-output.
func forwardWroteOutput(c *gin.Context) bool {
	if c == nil || c.Writer == nil {
		return false
	}
	return c.Writer.Size() > 0
}

// classifyUpstreamErrorStatus maps an upstream HTTP status written by the
// forward onto route health. Request-scoped client/request errors (bad payload,
// too large, unsupported media, slow upload, client closed) never say the group
// is unhealthy; authentication, balance, quota and provider failures do.
// Missing model / method (404 / 405) is model-capability evidence: a group that
// cannot serve the requested model must not be probed as healthy, so it stays a
// failure.
func classifyUpstreamErrorStatus(status int) RouteHealthOutcome {
	if status < 400 {
		return RouteHealthOutcomeSuccess
	}
	switch status {
	case http.StatusBadRequest, http.StatusRequestTimeout, http.StatusConflict,
		http.StatusRequestEntityTooLarge, http.StatusUnsupportedMediaType,
		http.StatusUnprocessableEntity,
		499: // client closed request
		return RouteHealthOutcomeNeutral
	default:
		return RouteHealthOutcomeFailure
	}
}

func classifyGatewayForwardRouteOutcome(result *ForwardResult, upstreamStatus int, wroteOutput bool) RouteHealthOutcome {
	if result == nil {
		return RouteHealthOutcomeNeutral
	}
	// A client disconnect — including a zero-output one — says nothing about the
	// upstream group: resolve any half-open probe without cooling it.
	if result.ClientDisconnect {
		return RouteHealthOutcomeNeutral
	}
	if upstreamStatus >= 400 {
		return classifyUpstreamErrorStatus(upstreamStatus)
	}
	// A stream that delivered nothing to the client (no first token, no observed
	// usage, no written bytes, no media output) is incomplete rather than a
	// disconnect: count it against the group.
	if result.Stream && result.FirstTokenMs == nil && !result.Usage.hasObservedTokens() &&
		!wroteOutput && !result.hasMediaOutput() {
		return RouteHealthOutcomeFailure
	}
	return RouteHealthOutcomeSuccess
}

// hasMediaOutput reports whether the result carries non-token billable output
// (or a usage-bearing call) that justifies a success even without tokens.
func (r *ForwardResult) hasMediaOutput() bool {
	if r == nil {
		return false
	}
	return r.ImageCount > 0 || r.SearchCount > 0 || r.AudioUsage != nil
}

// SettleRouteGroupForwardResult records route health on successful/failed forwards.
func (s *OpenAIGatewayService) SettleRouteGroupForwardResult(ctx context.Context, c *gin.Context, apiKey *APIKey, clientRequestedModel string, result *OpenAIForwardResult, cyberBlocked bool) {
	if s == nil || result == nil || cyberBlocked {
		if result != nil {
			settleActiveRoute(ctx, s.routeGroupHealthTracker(), firstNonEmptyModel(clientRequestedModel, result.Model), RouteHealthOutcomeNeutral)
		}
		return
	}
	outcome := classifyOpenAIForwardRouteOutcome(result, forwardedResponseStatus(c), forwardWroteOutput(c))
	if outcome != RouteHealthOutcomeSuccess && IsOpsRequestScopedError(c) {
		outcome = RouteHealthOutcomeNeutral
	}
	settleActiveRoute(ctx, s.routeGroupHealthTracker(), firstNonEmptyModel(clientRequestedModel, result.Model), outcome)
}

func classifyOpenAIForwardRouteOutcome(result *OpenAIForwardResult, upstreamStatus int, wroteOutput bool) RouteHealthOutcome {
	if result == nil {
		return RouteHealthOutcomeNeutral
	}
	if result.ClientDisconnect {
		return RouteHealthOutcomeNeutral
	}
	if upstreamStatus >= 400 {
		return classifyUpstreamErrorStatus(upstreamStatus)
	}
	// Responses WebSocket turns report a normalized terminal event. Only a
	// completed/done turn is a health success: failed, incomplete (non-client
	// truncation) and cancelled terminals are upstream failures.
	if result.OpenAIWSMode && result.UpstreamTerminalEvent != "" && !result.SucceededForScheduling() {
		return RouteHealthOutcomeFailure
	}
	// Same zero-output rule as the Anthropic path: a client-facing stream that
	// produced no output chunk, no billable usage and no written bytes never
	// delivered content.
	if result.Stream && result.FirstTokenMs == nil && !openAIUsageHasBillableTokens(result.Usage) &&
		!wroteOutput && !result.hasMediaOutput() {
		return RouteHealthOutcomeFailure
	}
	return RouteHealthOutcomeSuccess
}

// hasMediaOutput reports whether the result carries non-token billable output
// (or a usage-bearing call) that justifies a success even without tokens.
func (r *OpenAIForwardResult) hasMediaOutput() bool {
	if r == nil {
		return false
	}
	return r.ImageCount > 0 || r.VideoCount > 0 || r.WebSearchCalls > 0 ||
		r.SearchCount > 0 || r.AudioUsage != nil
}

// RecordRouteGroupForwardFailure records an upstream forward failure for the
// active smart-routing group. A failed forward also deletes the session's route
// group binding (CAS on the failed group) so the next request re-plans instead
// of sticking to a broken group. Canceled request contexts stay neutral.
func (s *GatewayService) RecordRouteGroupForwardFailure(ctx context.Context, clientRequestedModel string) {
	if s == nil {
		return
	}
	failActiveRoute(ctx, s.routeGroupHealthTracker(), clientRequestedModel, s.routeGroupBindingDeleter())
}

// routeGroupBindingDeleter exposes the gateway cache's optional CAS delete
// capability; a cache (or test stub) without it yields nil and the delete is
// skipped (fail-open: health still cools the group).
func (s *GatewayService) routeGroupBindingDeleter() RouteGroupBindingDeleter {
	if s == nil || s.cache == nil {
		return nil
	}
	deleter, _ := s.cache.(RouteGroupBindingDeleter)
	return deleter
}

func (s *OpenAIGatewayService) routeGroupBindingDeleter() RouteGroupBindingDeleter {
	if s == nil || s.cache == nil {
		return nil
	}
	deleter, _ := s.cache.(RouteGroupBindingDeleter)
	return deleter
}

// RecordRouteGroupForwardFailure records an upstream forward failure for the
// active smart-routing group. Cyber-policy refusals are settled as neutral.
func (s *OpenAIGatewayService) RecordRouteGroupForwardFailure(ctx context.Context, clientRequestedModel string, cyberBlocked bool) {
	if s == nil {
		return
	}
	if cyberBlocked {
		settleActiveRoute(ctx, s.routeGroupHealthTracker(), clientRequestedModel, RouteHealthOutcomeNeutral)
		return
	}
	failActiveRoute(ctx, s.routeGroupHealthTracker(), clientRequestedModel, s.routeGroupBindingDeleter())
}

func firstNonEmptyModel(primary, fallback string) string {
	if m := strings.TrimSpace(primary); m != "" {
		return m
	}
	return strings.TrimSpace(fallback)
}
