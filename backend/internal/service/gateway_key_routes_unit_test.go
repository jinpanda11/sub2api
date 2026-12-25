//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRouteCandidateResolverSelectionModelUsesCandidateChannelMapping(t *testing.T) {
	channelSvc := newTestChannelService(makeStandardRepo(Channel{
		ID:                 1,
		Status:             StatusActive,
		GroupIDs:           []int64{2},
		BillingModelSource: BillingModelSourceChannelMapped,
		ModelMapping:       map[string]map[string]string{PlatformOpenAI: {"gpt-4o": "gpt-4o-2024-08-06"}},
	}, map[int64]string{2: PlatformOpenAI}))

	entryID := int64(1)
	key := routeCandidateTestKey(entryID, PlatformOpenAI, 1, 2)
	r := newRouteCandidateResolver(key)
	r.channel = channelSvc
	ctx := context.Background()

	// The entry group keeps the caller's model: the handler already applied that
	// group's channel mapping before selection.
	require.Equal(t, "gpt-4o", r.selectionModel(ctx, key.Group, "gpt-4o"))

	// Other candidates are judged by their own channel mapping, matching the
	// body the handler forwards once that group is chosen.
	require.Equal(t, "gpt-4o-2024-08-06", r.selectionModel(ctx, &Group{ID: 2, Platform: PlatformOpenAI}, "gpt-4o"))

	// Composite candidates defer to the handler's per-target-platform mapping.
	require.Equal(t, "gpt-4o", r.selectionModel(ctx, &Group{ID: 2, Platform: PlatformComposite}, "gpt-4o"))
}

// wrappersSelectionFixture builds a real GatewayService with two route groups
// and one schedulable anthropic account in the second group.
type wrappersSelectionFixture struct {
	svc      *GatewayService
	ctx      context.Context
	key      *APIKey
	groupID  int64
	fallback int64
	tracker  *RouteGroupHealthTracker
}

func newWrappersSelectionFixture(t *testing.T, smartEnabled bool) *wrappersSelectionFixture {
	t.Helper()

	entryID, fallbackID := int64(10), int64(11)
	entryGroup := smartRouteTestGroup(entryID, PlatformAnthropic, 1)
	entryGroup.ClaudeCodeOnly = true
	fallbackGroup := smartRouteTestGroup(fallbackID, PlatformAnthropic, 1)
	fallbackGroup.ClaudeCodeOnly = false

	accountRepo := &mockAccountRepoForPlatform{
		accounts: []Account{{
			ID: 21, Platform: PlatformAnthropic, Priority: 1, Status: StatusActive, Schedulable: true, Concurrency: 5,
		}},
		accountsByID: map[int64]*Account{},
	}
	for i := range accountRepo.accounts {
		accountRepo.accountsByID[accountRepo.accounts[i].ID] = &accountRepo.accounts[i]
	}
	groupRepo := &mockGroupRepoForGateway{groups: map[int64]*Group{entryID: entryGroup, fallbackID: fallbackGroup}}

	tracker := NewRouteGroupHealthTracker()
	svc := &GatewayService{
		accountRepo: accountRepo,
		groupRepo:   groupRepo,
		cfg:         testConfig(),
		routeHealth: tracker,
	}
	key := &APIKey{
		ID:                  7,
		UserID:              9,
		User:                &User{ID: 9, Status: StatusActive},
		GroupID:             &entryID,
		Group:               entryGroup,
		RouteGroupIDs:       []int64{entryID, fallbackID},
		SmartRoutingEnabled: smartEnabled,
	}
	return &wrappersSelectionFixture{
		svc:      svc,
		ctx:      WithRequestAPIKey(context.Background(), key),
		key:      key,
		groupID:  entryID,
		fallback: fallbackID,
		tracker:  tracker,
	}
}

// With smart routing switched off, CandidateGroupIDs collapses to the bound
// group, so the wrapper must take the single-group path even when a stale route
// list is present. The bound group is ClaudeCodeOnly and this is not a Claude
// Code client, so it surfaces ErrClaudeCodeOnly instead of quietly failing over
// to the second group.
func TestSelectionWrappersIgnoreStaleRouteListWhenSmartRoutingDisabled(t *testing.T) {
	f := newWrappersSelectionFixture(t, false)
	_, err := f.svc.SelectAccountForModelWithExclusions(f.ctx, &f.groupID, "", "claude-sonnet-4", nil)
	require.ErrorIs(t, err, ErrClaudeCodeOnly, "a disabled key must not fall over across groups")

	_, err = f.svc.SelectAccountWithLoadAwareness(f.ctx, &f.groupID, "", "claude-sonnet-4", nil, "", 0)
	require.ErrorIs(t, err, ErrClaudeCodeOnly)
}

// With smart routing enabled the wrapper falls over to the second group. The
// first group's selection failure (ClaudeCodeOnly) must not cool its health.
func TestSelectionWrappersFailOverWithoutCoolingGroupHealth(t *testing.T) {
	f := newWrappersSelectionFixture(t, true)
	account, err := f.svc.SelectAccountForModelWithExclusions(f.ctx, &f.groupID, "", "claude-sonnet-4", nil)
	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, int64(21), account.ID)

	require.False(t, f.tracker.IsCooling(f.groupID, "claude-sonnet-4"),
		"a request-scoped selection failure must not cool the group")
	require.False(t, f.tracker.IsCooling(f.fallback, "claude-sonnet-4"))

	// The request key's effective group follows the selected candidate so
	// billing and sticky state use the group that served.
	require.NotNil(t, f.key.Group)
	require.Equal(t, f.fallback, f.key.Group.ID)
	require.Equal(t, f.fallback, *f.key.GroupID)
}
