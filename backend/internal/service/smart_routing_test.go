//go:build unit

package service

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

type smartRouteGroupRepoStub struct {
	GroupRepository
	groups map[int64]*Group
}

func (r *smartRouteGroupRepoStub) GetByID(_ context.Context, id int64) (*Group, error) {
	group, ok := r.groups[id]
	if !ok {
		return nil, ErrGroupNotFound
	}
	return group, nil
}

func (r *smartRouteGroupRepoStub) GetByIDLite(ctx context.Context, id int64) (*Group, error) {
	return r.GetByID(ctx, id)
}

type smartRouteAccountRepoStub struct {
	AccountRepository
	accounts map[int64][]Account
}

func (r *smartRouteAccountRepoStub) ListModelAvailabilityCandidates(_ context.Context, groupID *int64, _ []string, _ bool) ([]Account, error) {
	if groupID == nil {
		return nil, nil
	}
	return r.accounts[*groupID], nil
}

func smartRouteTestAccount(platform, model string) Account {
	credentials := map[string]any{}
	if model != "" {
		credentials["model_mapping"] = map[string]any{model: model}
	}
	return Account{
		Platform:    platform,
		Type:        AccountTypeAPIKey,
		Credentials: credentials,
	}
}

func smartRouteInt64Ptr(v int64) *int64 { return &v }

func TestSmartRoutingCandidateFilteringSamePlatformAndModelCatalog(t *testing.T) {
	activeJSON := GroupModelAllowlist{Enabled: false}
	groups := map[int64]*Group{
		1: {ID: 1, Name: "openai-primary", Platform: PlatformOpenAI, Status: StatusActive, ModelAllowlist: activeJSON},
		2: {ID: 2, Name: "anthropic-cross-platform", Platform: PlatformAnthropic, Status: StatusActive, ModelAllowlist: activeJSON},
		3: {ID: 3, Name: "openai-other-model", Platform: PlatformOpenAI, Status: StatusActive, ModelAllowlist: activeJSON},
		4: {ID: 4, Name: "openai-empty", Platform: PlatformOpenAI, Status: StatusActive, ModelAllowlist: activeJSON},
	}
	accounts := map[int64][]Account{
		1: {smartRouteTestAccount(PlatformOpenAI, "gpt-4o")},
		2: {smartRouteTestAccount(PlatformAnthropic, "gpt-4o")},
		3: {smartRouteTestAccount(PlatformOpenAI, "gpt-4o-mini")},
		4: {},
	}
	svc := &GatewayService{
		groupRepo:   &smartRouteGroupRepoStub{groups: groups},
		accountRepo: &smartRouteAccountRepoStub{accounts: accounts},
	}
	apiKey := &APIKey{
		ID:                  1,
		GroupID:             smartRouteInt64Ptr(1),
		Group:               groups[1],
		SmartRoutingEnabled: true,
		RouteGroupIDs:       []int64{1, 2, 3, 4},
	}
	candidates, attempts := svc.buildSmartRouteCandidates(context.Background(), apiKey, "gpt-4o")
	require.Len(t, candidates, 1)
	require.Equal(t, int64(1), candidates[0].ID)

	reasons := make(map[int64]string, len(attempts))
	for _, attempt := range attempts {
		reasons[attempt.GroupID] = attempt.Reason
	}
	require.Equal(t, "platform_mismatch", reasons[2])
	require.Equal(t, "model_not_in_catalog", reasons[3])
	require.Equal(t, "model_not_in_catalog", reasons[4])
}

func TestSmartRoutingFallbackToNextGroupWhenPrimaryNoAvailableAccount(t *testing.T) {
	primary := &Group{ID: 1, Name: "primary", Platform: PlatformOpenAI, Status: StatusActive}
	backup := &Group{ID: 2, Name: "backup", Platform: PlatformOpenAI, Status: StatusActive}
	apiKey := &APIKey{
		ID:                  10,
		GroupID:             smartRouteInt64Ptr(primary.ID),
		Group:               primary,
		SmartRoutingEnabled: true,
		RouteGroupIDs:       []int64{primary.ID, backup.ID},
	}
	state := &smartRouteState{
		initialized: true,
		candidates:  []*Group{primary, backup},
	}
	var tried []int64
	svc := &GatewayService{}
	selectedGroup, err := svc.runSmartRouteFallback(context.Background(), state, apiKey, "gpt-4o", func(group *Group) error {
		tried = append(tried, group.ID)
		if group.ID == primary.ID {
			return fmt.Errorf("%w supporting model: gpt-4o", ErrNoAvailableAccounts)
		}
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, []int64{primary.ID, backup.ID}, tried)
	require.Same(t, backup, selectedGroup)
	require.Equal(t, backup.ID, *apiKey.GroupID)
	require.Same(t, backup, apiKey.Group)
	require.Equal(t, 1, state.currentIndex)
	require.Len(t, state.attempts, 2)
	require.Equal(t, "no_available_accounts", state.attempts[0].Reason)
	require.Equal(t, "selected", state.attempts[1].Reason)
}

func TestSmartRoutingAllGroupsExhaustedReturnsStandardError(t *testing.T) {
	group := &Group{ID: 1, Platform: PlatformOpenAI, Status: StatusActive}
	apiKey := &APIKey{
		ID:                  11,
		GroupID:             smartRouteInt64Ptr(group.ID),
		Group:               group,
		SmartRoutingEnabled: true,
		RouteGroupIDs:       []int64{group.ID, 2},
	}
	state := &smartRouteState{
		initialized: true,
		candidates:  []*Group{group},
	}
	_, err := (&GatewayService{}).runSmartRouteFallback(context.Background(), state, apiKey, "gpt-4o", func(*Group) error {
		return errors.New("no schedulable account")
	})
	require.Error(t, err)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Len(t, state.attempts, 1)
}

func TestSmartRoutingSkipsEmptyOrProbeModel(t *testing.T) {
	apiKey := &APIKey{ID: 12, SmartRoutingEnabled: true, RouteGroupIDs: []int64{1, 2}}
	ctx := WithRequestAPIKey(context.Background(), apiKey)
	require.NotNil(t, RequestAPIKeyFromContext(ctx))
	holder, resolved := (&GatewayService{}).smartRouteSelectionEnabled(ctx, "")
	require.Nil(t, holder)
	require.Nil(t, resolved)
	holder, resolved = (&GatewayService{}).smartRouteSelectionEnabled(ctx, "gpt-4o")
	require.NotNil(t, holder)
	require.Same(t, apiKey, resolved)
}
