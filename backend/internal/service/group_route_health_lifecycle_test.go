package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// ---------------------------------------------------------------- helpers

// healthTestClock is a mutex-guarded fake clock so the AfterFunc cleanup
// goroutine and the test goroutine never race on the tracker clock.
type healthTestClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *healthTestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *healthTestClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func newHealthTestTracker(t *testing.T, clock *healthTestClock) *RouteGroupHealthTracker {
	t.Helper()
	tracker := NewRouteGroupHealthTracker()
	tracker.now = clock.Now
	return tracker
}

// healthEventCounts reads the sliding window of (groupID, model) under the
// tracker lock. Read-only, does not mutate probe/cooldown state.
func healthEventCounts(t *testing.T, tracker *RouteGroupHealthTracker, groupID int64, model string) (successes, failures int) {
	t.Helper()
	key := routeGroupHealthKey{groupID: groupID, model: normalizeRouteHealthModel(model)}
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	entry := tracker.entries[key]
	if entry == nil {
		return 0, 0
	}
	for _, ev := range entry.events {
		if ev.success {
			successes++
		} else {
			failures++
		}
	}
	return successes, failures
}

// healthCooldownState reports cooldown level and probe ownership read-only.
func healthCooldownState(t *testing.T, tracker *RouteGroupHealthTracker, groupID int64, model string) (level int, probeInFlight bool, probeGen uint64) {
	t.Helper()
	key := routeGroupHealthKey{groupID: groupID, model: normalizeRouteHealthModel(model)}
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	entry := tracker.entries[key]
	if entry == nil {
		return 0, false, 0
	}
	return entry.cooldownLevel, entry.probeInFlight, entry.probeGen
}

// tripRouteHealthCooldown drives (groupID, model) into cooldown level 1.
func tripRouteHealthCooldown(tracker *RouteGroupHealthTracker, groupID int64, model string) {
	for i := 0; i < routeHealthConsecutiveTrip; i++ {
		tracker.RecordFailure(groupID, model)
	}
}

// claimHealthProbe expires cooldown and claims the half-open probe for the test.
func claimHealthProbe(t *testing.T, tracker *RouteGroupHealthTracker, clock *healthTestClock, groupID int64, model string) uint64 {
	t.Helper()
	tripRouteHealthCooldown(tracker, groupID, model)
	clock.Advance(routeHealthBackoff(1) + time.Second)
	state, _, gen := tracker.Evaluate(groupID, model)
	require.Equal(t, routeGroupHealthy, state, "expired cooldown must claim a half-open probe")
	require.NotZero(t, gen, "probe generation must be non-zero when claimed")
	return gen
}

func healthTestAPIKey(apiKeyID, groupID int64) *APIKey {
	entry := groupID
	return &APIKey{
		ID:                  apiKeyID,
		GroupID:             &entry,
		Group:               &Group{ID: entry, Platform: PlatformOpenAI},
		RouteGroupIDs:       []int64{groupID, groupID + 1},
		SmartRoutingEnabled: true,
	}
}

func healthTestIntPtr(v int) *int { return &v }

// healthTestBindingCache implements the optional CAS delete capability on top
// of the gateway cache interface (only DeleteRouteGroup is exercised here).
type healthTestBindingCache struct {
	GatewayCache

	mu       sync.Mutex
	bindings map[string]int64
	deletes  []string
}

func healthTestBindingKey(apiKeyID int64, model, session string) string {
	return fmt.Sprintf("%d|%s|%s", apiKeyID, normalizeRouteModel(model), session)
}

func newHealthTestBindingCache(bindings map[string]int64) *healthTestBindingCache {
	if bindings == nil {
		bindings = make(map[string]int64)
	}
	return &healthTestBindingCache{bindings: bindings}
}

func (c *healthTestBindingCache) DeleteRouteGroup(_ context.Context, apiKeyID int64, model, sessionHash string, expectedGroupID int64) error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	key := healthTestBindingKey(apiKeyID, model, sessionHash)
	if c.bindings[key] != expectedGroupID {
		// Compare-and-delete: a re-bound session is left alone.
		return nil
	}
	delete(c.bindings, key)
	c.deletes = append(c.deletes, key)
	return nil
}

func (c *healthTestBindingCache) binding(apiKeyID int64, model, session string) (int64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	groupID, ok := c.bindings[healthTestBindingKey(apiKeyID, model, session)]
	return groupID, ok
}

func (c *healthTestBindingCache) deleteCalls() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.deletes...)
}

// ------------------------------------------------- classification outcomes

func TestRouteHealthGatewayForwardOutcomeClassification(t *testing.T) {
	firstToken := healthTestIntPtr(120)
	usage := ClaudeUsage{InputTokens: 11, OutputTokens: 2}

	tests := []struct {
		name           string
		result         *ForwardResult
		upstreamStatus int
		wroteOutput    bool
		want           RouteHealthOutcome
	}{
		{name: "nil result", result: nil, want: RouteHealthOutcomeNeutral},
		{name: "plain success", result: &ForwardResult{Model: "gpt-4o"}, want: RouteHealthOutcomeSuccess},
		{name: "stream success with first token", result: &ForwardResult{Stream: true, FirstTokenMs: firstToken}, want: RouteHealthOutcomeSuccess},
		{name: "stream success with usage only", result: &ForwardResult{Stream: true, Usage: usage}, want: RouteHealthOutcomeSuccess},
		{name: "client disconnect", result: &ForwardResult{Stream: true, ClientDisconnect: true}, want: RouteHealthOutcomeNeutral},
		{name: "zero-output disconnect", result: &ForwardResult{Stream: true, ClientDisconnect: true, FirstTokenMs: nil}, want: RouteHealthOutcomeNeutral},
		{name: "truncated zero-output stream", result: &ForwardResult{Stream: true}, want: RouteHealthOutcomeFailure},
		{name: "zero-output stream with written bytes", result: &ForwardResult{Stream: true}, wroteOutput: true, want: RouteHealthOutcomeSuccess},
		{name: "zero-output stream with media", result: &ForwardResult{Stream: true, ImageCount: 2}, want: RouteHealthOutcomeSuccess},
		{name: "upstream rate limit passthrough", result: &ForwardResult{Model: "gpt-4o"}, upstreamStatus: http.StatusTooManyRequests, want: RouteHealthOutcomeFailure},
		{name: "upstream 5xx passthrough", result: &ForwardResult{Model: "gpt-4o"}, upstreamStatus: http.StatusBadGateway, want: RouteHealthOutcomeFailure},
		{name: "upstream auth passthrough", result: &ForwardResult{Model: "gpt-4o"}, upstreamStatus: http.StatusUnauthorized, want: RouteHealthOutcomeFailure},
		{name: "model capability 404", result: &ForwardResult{Model: "gpt-4o"}, upstreamStatus: http.StatusNotFound, want: RouteHealthOutcomeFailure},
		{name: "request-scoped 400", result: &ForwardResult{Model: "gpt-4o"}, upstreamStatus: http.StatusBadRequest, want: RouteHealthOutcomeNeutral},
		{name: "request-scoped 422", result: &ForwardResult{Model: "gpt-4o"}, upstreamStatus: http.StatusUnprocessableEntity, want: RouteHealthOutcomeNeutral},
		{name: "client closed request 499", result: &ForwardResult{Model: "gpt-4o"}, upstreamStatus: 499, want: RouteHealthOutcomeNeutral},
		{name: "disconnect wins over error status", result: &ForwardResult{ClientDisconnect: true}, upstreamStatus: http.StatusBadGateway, want: RouteHealthOutcomeNeutral},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, classifyGatewayForwardRouteOutcome(tt.result, tt.upstreamStatus, tt.wroteOutput))
		})
	}
}

func TestRouteHealthOpenAIForwardOutcomeClassification(t *testing.T) {
	tests := []struct {
		name           string
		result         *OpenAIForwardResult
		upstreamStatus int
		wroteOutput    bool
		want           RouteHealthOutcome
	}{
		{name: "nil result", result: nil, want: RouteHealthOutcomeNeutral},
		{name: "http success", result: &OpenAIForwardResult{Model: "gpt-5"}, want: RouteHealthOutcomeSuccess},
		{name: "client disconnect", result: &OpenAIForwardResult{ClientDisconnect: true, Stream: true}, want: RouteHealthOutcomeNeutral},
		{name: "ws completed", result: &OpenAIForwardResult{OpenAIWSMode: true, UpstreamTerminalEvent: "response.completed"}, want: RouteHealthOutcomeSuccess},
		{name: "ws done", result: &OpenAIForwardResult{OpenAIWSMode: true, UpstreamTerminalEvent: "response.done"}, want: RouteHealthOutcomeSuccess},
		{name: "ws failed", result: &OpenAIForwardResult{OpenAIWSMode: true, UpstreamTerminalEvent: "response.failed"}, want: RouteHealthOutcomeFailure},
		{name: "ws incomplete without client disconnect", result: &OpenAIForwardResult{OpenAIWSMode: true, UpstreamTerminalEvent: "response.incomplete"}, want: RouteHealthOutcomeFailure},
		{name: "ws cancelled", result: &OpenAIForwardResult{OpenAIWSMode: true, UpstreamTerminalEvent: "response.cancelled"}, want: RouteHealthOutcomeFailure},
		{name: "ws client disconnect wins", result: &OpenAIForwardResult{OpenAIWSMode: true, UpstreamTerminalEvent: "response.failed", ClientDisconnect: true}, want: RouteHealthOutcomeNeutral},
		{name: "non-ws legacy zero value", result: &OpenAIForwardResult{}, want: RouteHealthOutcomeSuccess},
		{name: "zero-output stream", result: &OpenAIForwardResult{Stream: true}, want: RouteHealthOutcomeFailure},
		{name: "zero-output stream with written bytes", result: &OpenAIForwardResult{Stream: true}, wroteOutput: true, want: RouteHealthOutcomeSuccess},
		{name: "zero-output stream with first token", result: &OpenAIForwardResult{Stream: true, FirstTokenMs: healthTestIntPtr(30)}, want: RouteHealthOutcomeSuccess},
		{name: "zero-output stream with usage", result: &OpenAIForwardResult{Stream: true, Usage: OpenAIUsage{InputTokens: 5}}, want: RouteHealthOutcomeSuccess},
		{name: "zero-output image stream", result: &OpenAIForwardResult{Stream: true, ImageCount: 1}, want: RouteHealthOutcomeSuccess},
		{name: "zero-output voice stream", result: &OpenAIForwardResult{Stream: true, AudioUsage: &AudioUsage{Mode: "realtime", DurationOrUnits: 0.5}}, want: RouteHealthOutcomeSuccess},
		{name: "zero-output disconnect", result: &OpenAIForwardResult{Stream: true, ClientDisconnect: true}, want: RouteHealthOutcomeNeutral},
		{name: "error status passthrough", result: &OpenAIForwardResult{Model: "gpt-5"}, upstreamStatus: http.StatusTooManyRequests, want: RouteHealthOutcomeFailure},
		{name: "request-scoped error status", result: &OpenAIForwardResult{Model: "gpt-5"}, upstreamStatus: http.StatusBadRequest, want: RouteHealthOutcomeNeutral},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, classifyOpenAIForwardRouteOutcome(tt.result, tt.upstreamStatus, tt.wroteOutput))
		})
	}
}

// TestRouteHealthSettleUsesForwardedStatus verifies the writer status the
// forward actually produced (e.g. a 429 error body passed through with a nil
// error) is attributed to the group rather than counted as a success.
func TestRouteHealthSettleUsesForwardedStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)

	clock := &healthTestClock{now: time.Now()}
	tracker := newHealthTestTracker(t, clock)
	svc := &GatewayService{}
	svc.SetRouteGroupHealthTracker(tracker)

	groupID, keyID := int64(1), int64(7)
	key := healthTestAPIKey(keyID, groupID)
	ctx := WithRequestAPIKey(context.Background(), key)
	setActiveRoute(ctx, key.ID, "gpt-4o", "sess", groupID, groupID, tracker, 0)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Status(http.StatusTooManyRequests)

	svc.SettleRouteGroupForwardResult(ctx, c, key, "gpt-4o", &ForwardResult{Model: "gpt-4o"})

	_, failures := healthEventCounts(t, tracker, groupID, "gpt-4o")
	require.Equal(t, 1, failures, "passthrough 429 with nil error must count as a group failure")
	successes, _ := healthEventCounts(t, tracker, groupID, "gpt-4o")
	require.Zero(t, successes)
}

// TestRouteHealthSettleRequestScopedErrorIsNeutral verifies a request-scoped
// ops failure (client payload, cache miss) never cools the group.
func TestRouteHealthSettleRequestScopedErrorIsNeutral(t *testing.T) {
	gin.SetMode(gin.TestMode)

	clock := &healthTestClock{now: time.Now()}
	tracker := newHealthTestTracker(t, clock)
	svc := &GatewayService{}
	svc.SetRouteGroupHealthTracker(tracker)

	groupID, keyID, model := int64(1), int64(7), "gpt-4o"
	gen := claimHealthProbe(t, tracker, clock, groupID, model)
	key := healthTestAPIKey(keyID, groupID)
	ctx := WithRequestAPIKey(context.Background(), key)
	setActiveRoute(ctx, key.ID, model, "sess", groupID, groupID, tracker, gen)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Status(http.StatusInternalServerError)
	MarkOpsRequestScopedError(c, "client_error")

	svc.SettleRouteGroupForwardResult(ctx, c, key, model, &ForwardResult{Model: model})

	level, probeInFlight, _ := healthCooldownState(t, tracker, groupID, model)
	require.Equal(t, 1, level, "request-scoped errors must not escalate cooldown")
	require.False(t, probeInFlight, "request-scoped settlement must still resolve the probe")
	_, failures := healthEventCounts(t, tracker, groupID, model)
	require.Equal(t, routeHealthConsecutiveTrip, failures)
}

// TestRouteHealthZeroOutputStreamSettlesFailure verifies a truncated stream
// that returned a result (no error) never heals the group.
func TestRouteHealthZeroOutputStreamSettlesFailure(t *testing.T) {
	clock := &healthTestClock{now: time.Now()}
	tracker := newHealthTestTracker(t, clock)
	svc := &GatewayService{}
	svc.SetRouteGroupHealthTracker(tracker)

	groupID, keyID := int64(1), int64(7)
	key := healthTestAPIKey(keyID, groupID)
	ctx := WithRequestAPIKey(context.Background(), key)
	setActiveRoute(ctx, key.ID, "gpt-4o", "sess", groupID, groupID, tracker, 0)

	svc.SettleRouteGroupForwardResult(ctx, nil, key, "gpt-4o", &ForwardResult{Model: "gpt-4o", Stream: true})

	successes, failures := healthEventCounts(t, tracker, groupID, "gpt-4o")
	require.Zero(t, successes)
	require.Equal(t, 1, failures)
}

// TestRouteHealthNeutralOutcomeReleasesProbeWithoutCooling covers cyber-policy
// refusals: the probe is resolved and no additional window event is recorded.
func TestRouteHealthNeutralOutcomeReleasesProbeWithoutCooling(t *testing.T) {
	clock := &healthTestClock{now: time.Now()}
	tracker := newHealthTestTracker(t, clock)
	groupID, model := int64(1), "gpt-5"
	gen := claimHealthProbe(t, tracker, clock, groupID, model)
	baselineSuccesses, baselineFailures := healthEventCounts(t, tracker, groupID, model)

	key := healthTestAPIKey(7, groupID)
	ctx := WithRequestAPIKey(context.Background(), key)
	setActiveRoute(ctx, key.ID, model, "sess", groupID, groupID, tracker, gen)

	svc := &OpenAIGatewayService{}
	svc.SetRouteGroupHealthTracker(tracker)
	svc.SettleRouteGroupForwardResult(ctx, nil, key, model, &OpenAIForwardResult{Model: model}, true)

	level, probeInFlight, _ := healthCooldownState(t, tracker, groupID, model)
	require.Equal(t, 1, level, "neutral settlement must not escalate cooldown")
	require.False(t, probeInFlight, "neutral settlement must release the probe")

	successes, failures := healthEventCounts(t, tracker, groupID, model)
	require.Equal(t, baselineSuccesses, successes)
	require.Equal(t, baselineFailures, failures, "neutral settlement must not append window events")
}

// ------------------------------------------------ cancellation lifecycle

func TestRequestCancellationReleasesProbeWithoutCooling(t *testing.T) {
	clock := &healthTestClock{now: time.Now()}
	tracker := newHealthTestTracker(t, clock)
	groupID, model := int64(1), "gpt-4o"
	gen := claimHealthProbe(t, tracker, clock, groupID, model)

	key := healthTestAPIKey(7, groupID)
	base, cancel := context.WithCancel(context.Background())
	ctx := WithRequestAPIKey(base, key)
	setActiveRoute(ctx, key.ID, model, "sess", groupID, groupID, tracker, gen)

	cancel()

	require.Eventually(t, func() bool {
		state, _, newGen := tracker.Evaluate(groupID, model)
		return state == routeGroupHealthy && newGen != gen
	}, 3*time.Second, 10*time.Millisecond, "canceled request must release its half-open probe")

	level, _, _ := healthCooldownState(t, tracker, groupID, model)
	require.Equal(t, 1, level, "cancellation must not escalate cooldown")
	_, failures := healthEventCounts(t, tracker, groupID, model)
	require.Equal(t, routeHealthConsecutiveTrip, failures, "cancellation must not append a failure event")

	// Settlement after the cancellation cleanup is a no-op.
	svc := &GatewayService{}
	svc.SetRouteGroupHealthTracker(tracker)
	svc.RecordRouteGroupForwardFailure(ctx, model)
	level, _, _ = healthCooldownState(t, tracker, groupID, model)
	require.Equal(t, 1, level, "late failure after cancellation must not cool the group")
	require.Empty(t, routeFailedGroups(ctx), "late failure must not mark the request group failed")
}

func TestReleaseActiveRouteProbeIsIdempotent(t *testing.T) {
	clock := &healthTestClock{now: time.Now()}
	tracker := newHealthTestTracker(t, clock)
	groupID, model := int64(1), "gpt-4o"
	gen := claimHealthProbe(t, tracker, clock, groupID, model)

	key := healthTestAPIKey(7, groupID)
	ctx := WithRequestAPIKey(context.Background(), key)
	setActiveRoute(ctx, key.ID, model, "sess", groupID, groupID, tracker, gen)

	ReleaseActiveRouteProbe(ctx)
	ReleaseActiveRouteProbe(ctx)
	ReleaseActiveRouteProbe(context.Background())

	state, _, releasedGen := tracker.Evaluate(groupID, model)
	require.Equal(t, routeGroupHealthy, state)
	require.NotEqual(t, gen, releasedGen, "released probe slot must be claimable again")
	level, _, _ := healthCooldownState(t, tracker, groupID, model)
	require.Equal(t, 1, level, "explicit release must not cool the group")
	_, failures := healthEventCounts(t, tracker, groupID, model)
	require.Equal(t, routeHealthConsecutiveTrip, failures)
}

func TestReplacedAttemptReleasesPreviousProbe(t *testing.T) {
	clock := &healthTestClock{now: time.Now()}
	tracker := newHealthTestTracker(t, clock)
	groupID, model := int64(1), "gpt-4o"
	gen := claimHealthProbe(t, tracker, clock, groupID, model)

	key := healthTestAPIKey(7, groupID)
	ctx := WithRequestAPIKey(context.Background(), key)
	setActiveRoute(ctx, key.ID, model, "sess", groupID, groupID, tracker, gen)
	// Failover picks another candidate: the previous attempt can no longer
	// settle, so its probe must not stay occupied.
	setActiveRoute(ctx, key.ID, model, "sess", groupID+1, groupID+1, tracker, 0)

	state, _, nextGen := tracker.Evaluate(groupID, model)
	require.Equal(t, routeGroupHealthy, state, "replaced attempt must release the probe")
	require.NotEqual(t, gen, nextGen)

	// A late settlement for the replaced attempt is ignored.
	svc := &GatewayService{}
	svc.SetRouteGroupHealthTracker(tracker)
	svc.SettleRouteGroupForwardResult(ctx, nil, key, model, &ForwardResult{Model: model, Stream: true, FirstTokenMs: healthTestIntPtr(9)})
	_, failures := healthEventCounts(t, tracker, groupID, model)
	require.Equal(t, routeHealthConsecutiveTrip, failures, "replaced attempt must not settle")
}

// -------------------------------------------- binding delete on failure

func TestUpstreamFailureDeletesSessionRouteBinding(t *testing.T) {
	clock := &healthTestClock{now: time.Now()}
	tracker := newHealthTestTracker(t, clock)
	groupID, keyID, model, session := int64(1), int64(7), "gpt-4o", "sess"
	cache := newHealthTestBindingCache(map[string]int64{
		healthTestBindingKey(keyID, model, session): groupID,
	})

	svc := &GatewayService{cache: cache}
	svc.SetRouteGroupHealthTracker(tracker)

	key := healthTestAPIKey(keyID, groupID)
	ctx := WithRequestAPIKey(context.Background(), key)
	setActiveRoute(ctx, key.ID, model, session, groupID, groupID, tracker, 0)
	tracker.RecordFailure(groupID, model)
	tracker.RecordFailure(groupID, model)

	svc.RecordRouteGroupForwardFailure(ctx, model)

	require.Equal(t, []string{healthTestBindingKey(keyID, model, session)}, cache.deleteCalls(),
		"upstream failure must CAS-delete the session's route group binding")
	_, stillBound := cache.binding(keyID, model, session)
	require.False(t, stillBound)
	require.True(t, tracker.IsCooling(groupID, model))
	require.Equal(t, 1, routeFailedGroups(ctx)[groupID])
	require.True(t, requestHasUpstreamFailure(ctx))
}

func TestUpstreamFailureBindingDeleteRespectsCAS(t *testing.T) {
	clock := &healthTestClock{now: time.Now()}
	tracker := newHealthTestTracker(t, clock)
	groupID, reboundGroupID, keyID, model, session := int64(1), int64(2), int64(7), "gpt-4o", "sess"
	cache := newHealthTestBindingCache(map[string]int64{
		healthTestBindingKey(keyID, model, session): reboundGroupID,
	})

	svc := &GatewayService{cache: cache}
	svc.SetRouteGroupHealthTracker(tracker)

	key := healthTestAPIKey(keyID, groupID)
	ctx := WithRequestAPIKey(context.Background(), key)
	setActiveRoute(ctx, key.ID, model, session, groupID, groupID, tracker, 0)

	svc.RecordRouteGroupForwardFailure(ctx, model)

	require.Empty(t, cache.deleteCalls(), "a session re-bound to another group must not be deleted")
	bound, ok := cache.binding(keyID, model, session)
	require.True(t, ok)
	require.Equal(t, reboundGroupID, bound)
	// Health still cools the failed group (fail-open, cache trouble never blocks health).
	_, failures := healthEventCounts(t, tracker, groupID, model)
	require.Equal(t, 1, failures)
}

func TestUpstreamFailureWithoutDeleterCapabilityStillCools(t *testing.T) {
	clock := &healthTestClock{now: time.Now()}
	tracker := newHealthTestTracker(t, clock)
	groupID, keyID, model := int64(1), int64(7), "gpt-4o"

	// nil cache: no deleter capability at all.
	svc := &GatewayService{}
	svc.SetRouteGroupHealthTracker(tracker)

	key := healthTestAPIKey(keyID, groupID)
	ctx := WithRequestAPIKey(context.Background(), key)
	setActiveRoute(ctx, key.ID, model, "sess", groupID, groupID, tracker, 0)

	require.NotPanics(t, func() { svc.RecordRouteGroupForwardFailure(ctx, model) })
	_, failures := healthEventCounts(t, tracker, groupID, model)
	require.Equal(t, 1, failures)
}

func TestCanceledContextFailureIsNeutral(t *testing.T) {
	clock := &healthTestClock{now: time.Now()}
	tracker := newHealthTestTracker(t, clock)
	groupID, keyID, model, session := int64(1), int64(7), "gpt-4o", "sess"
	cache := newHealthTestBindingCache(map[string]int64{
		healthTestBindingKey(keyID, model, session): groupID,
	})

	svc := &GatewayService{cache: cache}
	svc.SetRouteGroupHealthTracker(tracker)

	key := healthTestAPIKey(keyID, groupID)
	base, cancel := context.WithCancel(context.Background())
	ctx := WithRequestAPIKey(base, key)
	setActiveRoute(ctx, key.ID, model, session, groupID, groupID, tracker, 0)
	cancel()

	svc.RecordRouteGroupForwardFailure(ctx, model)

	_, failures := healthEventCounts(t, tracker, groupID, model)
	require.Zero(t, failures, "a canceled request must not record an upstream failure")
	require.False(t, tracker.IsCooling(groupID, model))
	require.Empty(t, routeFailedGroups(ctx))
	require.Empty(t, cache.deleteCalls(), "a canceled request must not delete the binding")
}

// ------------------------------------------- detached async context

func TestWithRouteHealthOutcomeContextSettlesDetachedAttemptOnce(t *testing.T) {
	clock := &healthTestClock{now: time.Now()}
	tracker := newHealthTestTracker(t, clock)
	groupID, keyID, model := int64(1), int64(7), "gpt-4o"
	gen := claimHealthProbe(t, tracker, clock, groupID, model)
	baselineSuccesses, baselineFailures := healthEventCounts(t, tracker, groupID, model)

	key := healthTestAPIKey(keyID, groupID)
	parent := WithRequestAPIKey(context.Background(), key)
	setActiveRoute(parent, key.ID, model, "sess", groupID, groupID, tracker, gen)

	// Detached async context: no request holder survives here.
	detached := WithRouteHealthOutcomeContext(parent, context.Background())
	require.NotNil(t, detached.Value(routeHealthOutcomeContextKey{}), "detached context must carry the attempt snapshot")

	svc := &GatewayService{}
	svc.SetRouteGroupHealthTracker(tracker)

	svc.SettleRouteGroupForwardResult(detached, nil, key, model, &ForwardResult{Model: model, Stream: true, FirstTokenMs: healthTestIntPtr(42)})

	successes, failures := healthEventCounts(t, tracker, groupID, model)
	require.Equal(t, baselineSuccesses+1, successes, "detached settlement must record the success")
	require.Equal(t, baselineFailures, failures)
	level, probeInFlight, _ := healthCooldownState(t, tracker, groupID, model)
	require.Zero(t, level, "probe success must clear cooldown")
	require.False(t, probeInFlight, "probe success must release the probe")

	// The request path settles the same attempt: it must not double-write.
	svc.RecordRouteGroupForwardFailure(parent, model)
	successes, failures = healthEventCounts(t, tracker, groupID, model)
	require.Equal(t, baselineSuccesses+1, successes)
	require.Equal(t, baselineFailures, failures, "the same attempt must settle only once")
	require.Empty(t, routeFailedGroups(parent))

	// Repeated detached settlement is also a no-op.
	svc.SettleRouteGroupForwardResult(detached, nil, key, model, &ForwardResult{Model: model})
	successes, _ = healthEventCounts(t, tracker, groupID, model)
	require.Equal(t, baselineSuccesses+1, successes)
}

func TestWithRouteHealthOutcomeContextSkipsWithoutAttempt(t *testing.T) {
	parent := WithRequestAPIKey(context.Background(), healthTestAPIKey(7, 1))
	base := context.Background()
	require.Equal(t, base, WithRouteHealthOutcomeContext(parent, base), "no active attempt leaves the detached context untouched")

	// Explicit skip must win over any active attempt.
	key := healthTestAPIKey(7, 1)
	parent = WithRequestAPIKey(context.Background(), key)
	setActiveRoute(parent, key.ID, "gpt-4o", "sess", 1, 1, nil, 0)
	skippedParent := WithRouteHealthOutcomeSkipped(parent)
	require.Equal(t, base, WithRouteHealthOutcomeContext(skippedParent, base))

	var nilCtx context.Context
	require.NotNil(t, WithRouteHealthOutcomeContext(nilCtx, nil))
	require.Equal(t, base, WithRouteHealthOutcomeContext(nilCtx, base))
}

// TestWithRouteHealthOutcomeSkippedPreventsSettlement verifies a skipped async
// context neither writes health nor releases the probe it claims to skip.
func TestWithRouteHealthOutcomeSkippedPreventsSettlement(t *testing.T) {
	clock := &healthTestClock{now: time.Now()}
	tracker := newHealthTestTracker(t, clock)
	groupID, keyID, model := int64(1), int64(7), "gpt-4o"
	gen := claimHealthProbe(t, tracker, clock, groupID, model)
	baselineSuccesses, baselineFailures := healthEventCounts(t, tracker, groupID, model)

	key := healthTestAPIKey(keyID, groupID)
	parent := WithRequestAPIKey(context.Background(), key)
	setActiveRoute(parent, key.ID, model, "sess", groupID, groupID, tracker, gen)
	skipped := WithRouteHealthOutcomeSkipped(context.WithoutCancel(parent))

	svc := &GatewayService{}
	svc.SetRouteGroupHealthTracker(tracker)
	svc.SettleRouteGroupForwardResult(skipped, nil, key, model, &ForwardResult{Model: model})
	svc.RecordRouteGroupForwardFailure(skipped, model)
	ReleaseActiveRouteProbe(skipped)

	successes, failures := healthEventCounts(t, tracker, groupID, model)
	require.Equal(t, baselineSuccesses, successes)
	require.Equal(t, baselineFailures, failures)
	level, probeInFlight, _ := healthCooldownState(t, tracker, groupID, model)
	require.Equal(t, 1, level)
	require.True(t, probeInFlight, "skipped context must leave the probe untouched")
}

// TestConcurrentSettlementRecordsOnce settles the same attempt from several
// goroutines: the shared gate admits exactly one write.
func TestConcurrentSettlementRecordsOnce(t *testing.T) {
	clock := &healthTestClock{now: time.Now()}
	tracker := newHealthTestTracker(t, clock)
	groupID, keyID, model := int64(1), int64(7), "gpt-4o"

	key := healthTestAPIKey(keyID, groupID)
	parent := WithRequestAPIKey(context.Background(), key)
	setActiveRoute(parent, key.ID, model, "sess", groupID, groupID, tracker, 0)
	detached := WithRouteHealthOutcomeContext(parent, context.Background())

	svc := &GatewayService{}
	svc.SetRouteGroupHealthTracker(tracker)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(ctx context.Context) {
			defer wg.Done()
			svc.SettleRouteGroupForwardResult(ctx, nil, key, model, &ForwardResult{Model: model})
		}(detached)
		wg.Add(1)
		go func(ctx context.Context) {
			defer wg.Done()
			svc.RecordRouteGroupForwardFailure(ctx, model)
		}(parent)
	}
	wg.Wait()

	successes, failures := healthEventCounts(t, tracker, groupID, model)
	require.Equal(t, 1, successes+failures, "exactly one settlement may write health state")
}

func TestDetachedSnapshotSettlesAfterHolderGone(t *testing.T) {
	clock := &healthTestClock{now: time.Now()}
	tracker := newHealthTestTracker(t, clock)
	groupID, keyID, model := int64(1), int64(7), "gpt-4o"
	gen := claimHealthProbe(t, tracker, clock, groupID, model)
	_, baselineFailures := healthEventCounts(t, tracker, groupID, model)

	key := healthTestAPIKey(keyID, groupID)
	parent := WithRequestAPIKey(context.Background(), key)
	setActiveRoute(parent, key.ID, model, "sess", groupID, groupID, tracker, gen)
	// Detached base has no request holder at all, mirroring an async worker that
	// only kept the snapshot.
	detached := WithRouteHealthOutcomeContext(parent, context.Background())
	require.Nil(t, requestAPIKeyHolderFromContext(detached))

	svc := &GatewayService{}
	svc.SetRouteGroupHealthTracker(tracker)
	svc.RecordRouteGroupForwardFailure(detached, model)

	_, failures := healthEventCounts(t, tracker, groupID, model)
	require.Equal(t, baselineFailures+1, failures, "snapshot must settle even when no request holder is reachable")
	level, probeInFlight, _ := healthCooldownState(t, tracker, groupID, model)
	require.Equal(t, 2, level, "a failed half-open probe must escalate cooldown")
	require.False(t, probeInFlight)
	require.Empty(t, routeFailedGroups(detached), "detached context has no request-level failed groups to mark")
}

// TestDetachedSnapshotWinsOverNewerAttempt verifies a snapshot keeps settling
// the attempt it captured: a failover that replaced holder.active must not
// redirect a late async settlement onto the newer attempt.
func TestDetachedSnapshotWinsOverNewerAttempt(t *testing.T) {
	clock := &healthTestClock{now: time.Now()}
	tracker := newHealthTestTracker(t, clock)
	firstGroupID, secondGroupID, keyID, model := int64(1), int64(2), int64(7), "gpt-4o"

	key := healthTestAPIKey(keyID, firstGroupID)
	parent := WithRequestAPIKey(context.Background(), key)
	setActiveRoute(parent, key.ID, model, "sess", firstGroupID, firstGroupID, tracker, 0)
	detached := WithRouteHealthOutcomeContext(parent, context.WithoutCancel(parent))
	require.NotNil(t, requestAPIKeyHolderFromContext(detached), "WithoutCancel keeps the holder, so the snapshot must win")

	// The same request fails over to another candidate group. Replacing the
	// attempt resolves the previous one (its probe, if any, is released).
	setActiveRoute(parent, key.ID, model, "sess", secondGroupID, secondGroupID, tracker, 0)

	svc := &GatewayService{}
	svc.SetRouteGroupHealthTracker(tracker)
	svc.RecordRouteGroupForwardFailure(detached, model)

	_, firstFailures := healthEventCounts(t, tracker, firstGroupID, model)
	require.Zero(t, firstFailures, "the replaced attempt was already resolved by the failover")
	_, secondFailures := healthEventCounts(t, tracker, secondGroupID, model)
	require.Zero(t, secondFailures, "the newer attempt must not be settled by the stale snapshot")

	// The newer attempt still settles normally through the holder.
	svc.SettleRouteGroupForwardResult(parent, nil, key, model, &ForwardResult{Model: model})
	secondSuccesses, _ := healthEventCounts(t, tracker, secondGroupID, model)
	require.Equal(t, 1, secondSuccesses)
}

// ------------------------------------------------ reset for WS retries

func TestResetActiveRouteAttemptOutcomeAllowsResettle(t *testing.T) {
	clock := &healthTestClock{now: time.Now()}
	tracker := newHealthTestTracker(t, clock)
	groupID, keyID, model := int64(1), int64(7), "gpt-4o"

	key := healthTestAPIKey(keyID, groupID)
	ctx := WithRequestAPIKey(context.Background(), key)
	setActiveRoute(ctx, key.ID, model, "sess", groupID, groupID, tracker, 0)

	svc := &GatewayService{}
	svc.SetRouteGroupHealthTracker(tracker)

	require.False(t, ResetActiveRouteAttemptOutcome(ctx), "an unsettled attempt has nothing to reset")
	require.False(t, ResetActiveRouteAttemptOutcome(context.Background()))

	svc.RecordRouteGroupForwardFailure(ctx, model)
	_, failures := healthEventCounts(t, tracker, groupID, model)
	require.Equal(t, 1, failures)

	require.True(t, ResetActiveRouteAttemptOutcome(ctx))
	svc.SettleRouteGroupForwardResult(ctx, nil, key, model, &ForwardResult{Model: model})
	successes, _ := healthEventCounts(t, tracker, groupID, model)
	require.Equal(t, 1, successes, "reset must allow the same-account retry to settle")

	// Without a reset the next attempt result is ignored.
	svc.RecordRouteGroupForwardFailure(ctx, model)
	_, failures = healthEventCounts(t, tracker, groupID, model)
	require.Equal(t, 1, failures, "a settled attempt must ignore further failures")

	require.True(t, ResetActiveRouteAttemptOutcome(ctx))
	svc.RecordRouteGroupForwardFailure(ctx, model)
	_, failures = healthEventCounts(t, tracker, groupID, model)
	require.Equal(t, 2, failures)
}

// TestResetKeepsCancellationCleanup proves a reset attempt still releases its
// probe when the request is canceled before it settles.
func TestResetKeepsCancellationCleanup(t *testing.T) {
	clock := &healthTestClock{now: time.Now()}
	tracker := newHealthTestTracker(t, clock)
	groupID, keyID, model := int64(1), int64(7), "gpt-4o"
	gen := claimHealthProbe(t, tracker, clock, groupID, model)

	key := healthTestAPIKey(keyID, groupID)
	base, cancel := context.WithCancel(context.Background())
	ctx := WithRequestAPIKey(base, key)
	setActiveRoute(ctx, key.ID, model, "sess", groupID, groupID, tracker, gen)

	// First attempt fails (owned probe already escalated cooldown).
	svc := &GatewayService{}
	svc.SetRouteGroupHealthTracker(tracker)
	svc.RecordRouteGroupForwardFailure(ctx, model)
	require.True(t, ResetActiveRouteAttemptOutcome(ctx))

	cancel()

	require.Eventually(t, func() bool {
		_, probeInFlight, _ := healthCooldownState(t, tracker, groupID, model)
		return !probeInFlight
	}, 3*time.Second, 10*time.Millisecond, "canceled reset attempt must not leave the probe occupied")
}
