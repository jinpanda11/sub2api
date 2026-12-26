//go:build unit

package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

// smartRouteAPIKeyRepoStub 记录 Update 的列掩码与最终对象，供智能路由持久化语义断言。
type smartRouteAPIKeyRepoStub struct {
	key          *APIKey
	getErr       error
	updateErr    error
	created      []*APIKey
	updateFields []APIKeyUpdateFields
	updated      []APIKey
}

func (s *smartRouteAPIKeyRepoStub) Create(_ context.Context, key *APIKey) error {
	if key.ID == 0 {
		key.ID = 100
	}
	clone := *key
	clone.RouteGroupIDs = append([]int64(nil), key.RouteGroupIDs...)
	s.created = append(s.created, &clone)
	return nil
}

func (s *smartRouteAPIKeyRepoStub) GetByID(context.Context, int64) (*APIKey, error) {
	if s.getErr != nil {
		return nil, s.getErr
	}
	if s.key == nil {
		return nil, ErrAPIKeyNotFound
	}
	clone := *s.key
	clone.RouteGroupIDs = append([]int64(nil), s.key.RouteGroupIDs...)
	return &clone, nil
}

func (s *smartRouteAPIKeyRepoStub) GetKeyAndOwnerID(context.Context, int64) (string, int64, error) {
	panic("unexpected GetKeyAndOwnerID call")
}

func (s *smartRouteAPIKeyRepoStub) GetByKey(context.Context, string) (*APIKey, error) {
	panic("unexpected GetByKey call")
}

func (s *smartRouteAPIKeyRepoStub) GetByKeyForAuth(context.Context, string) (*APIKey, error) {
	panic("unexpected GetByKeyForAuth call")
}

func (s *smartRouteAPIKeyRepoStub) Update(_ context.Context, key *APIKey, fields APIKeyUpdateFields) error {
	if s.updateErr != nil {
		return s.updateErr
	}
	s.updateFields = append(s.updateFields, fields)
	clone := *key
	clone.RouteGroupIDs = append([]int64(nil), key.RouteGroupIDs...)
	s.updated = append(s.updated, clone)
	return nil
}

func (s *smartRouteAPIKeyRepoStub) Delete(context.Context, int64) error {
	panic("unexpected Delete call")
}
func (s *smartRouteAPIKeyRepoStub) DeleteWithAudit(context.Context, int64) error {
	panic("unexpected DeleteWithAudit call")
}

func (s *smartRouteAPIKeyRepoStub) VerifyOwnership(context.Context, int64, []int64) ([]int64, error) {
	panic("unexpected VerifyOwnership call")
}

func (s *smartRouteAPIKeyRepoStub) CountByUserID(context.Context, int64) (int64, error) {
	panic("unexpected CountByUserID call")
}

func (s *smartRouteAPIKeyRepoStub) ExistsByKey(context.Context, string) (bool, error) {
	panic("unexpected ExistsByKey call")
}

func (s *smartRouteAPIKeyRepoStub) ListByUserID(context.Context, int64, pagination.PaginationParams, APIKeyListFilters) ([]APIKey, *pagination.PaginationResult, error) {
	panic("unexpected ListByUserID call")
}

func (s *smartRouteAPIKeyRepoStub) ListByGroupID(context.Context, int64, pagination.PaginationParams) ([]APIKey, *pagination.PaginationResult, error) {
	panic("unexpected ListByGroupID call")
}

func (s *smartRouteAPIKeyRepoStub) SearchAPIKeys(context.Context, int64, string, int) ([]APIKey, error) {
	panic("unexpected SearchAPIKeys call")
}

func (s *smartRouteAPIKeyRepoStub) ClearGroupIDByGroupID(context.Context, int64) (int64, error) {
	panic("unexpected ClearGroupIDByGroupID call")
}

func (s *smartRouteAPIKeyRepoStub) UpdateGroupIDByUserAndGroup(context.Context, int64, int64, int64) (int64, error) {
	panic("unexpected UpdateGroupIDByUserAndGroup call")
}

func (s *smartRouteAPIKeyRepoStub) CountByGroupID(context.Context, int64) (int64, error) {
	panic("unexpected CountByGroupID call")
}

func (s *smartRouteAPIKeyRepoStub) ListKeysByUserID(context.Context, int64) ([]string, error) {
	panic("unexpected ListKeysByUserID call")
}

func (s *smartRouteAPIKeyRepoStub) ListKeysByGroupID(context.Context, int64) ([]string, error) {
	panic("unexpected ListKeysByGroupID call")
}

func (s *smartRouteAPIKeyRepoStub) IncrementQuotaUsed(context.Context, int64, float64) (float64, error) {
	panic("unexpected IncrementQuotaUsed call")
}

func (s *smartRouteAPIKeyRepoStub) UpdateLastUsed(context.Context, int64, time.Time) error {
	panic("unexpected UpdateLastUsed call")
}

func (s *smartRouteAPIKeyRepoStub) IncrementRateLimitUsage(context.Context, int64, float64) error {
	panic("unexpected IncrementRateLimitUsage call")
}

func (s *smartRouteAPIKeyRepoStub) ResetRateLimitWindows(context.Context, int64) error {
	panic("unexpected ResetRateLimitWindows call")
}

func (s *smartRouteAPIKeyRepoStub) GetRateLimitData(context.Context, int64) (*APIKeyRateLimitData, error) {
	panic("unexpected GetRateLimitData call")
}

// smartRouteGroupRepoStub 只实现 GetByID，按 ID 返回活跃分组。
type smartRouteGroupRepoStub struct {
	groupRepoStubForAdmin
}

func (s *smartRouteGroupRepoStub) GetByID(_ context.Context, id int64) (*Group, error) {
	if s.getByIDByID != nil {
		if group, ok := s.getByIDByID[id]; ok {
			return group, nil
		}
	}
	return nil, ErrGroupNotFound
}

func newSmartRouteService(key *APIKey, groups ...*Group) (*APIKeyService, *smartRouteAPIKeyRepoStub, *smartRouteGroupRepoStub) {
	repo := &smartRouteAPIKeyRepoStub{key: key}
	byID := make(map[int64]*Group, len(groups))
	for _, group := range groups {
		byID[group.ID] = group
	}
	groupRepo := &smartRouteGroupRepoStub{groupRepoStubForAdmin: groupRepoStubForAdmin{getByIDByID: byID}}
	svc := &APIKeyService{
		apiKeyRepo: repo,
		userRepo:   &userRepoStub{user: &User{ID: key.UserID}},
		groupRepo:  groupRepo,
		cache:      &apiKeyCacheStub{},
	}
	return svc, repo, groupRepo
}

func activeSmartGroup(id int64) *Group {
	return &Group{ID: id, Name: fmt.Sprintf("group-%d", id), Platform: PlatformOpenAI, Status: StatusActive}
}

func int64PtrList(ids ...int64) *[]int64 {
	out := append([]int64(nil), ids...)
	return &out
}

func smartRouteInt64Ptr(v int64) *int64 { return &v }

func smartRoutingKey() *APIKey {
	return &APIKey{
		ID: 1, UserID: 7, Key: "sk-smart", Name: "smart", Status: StatusActive,
		GroupID:             smartRouteInt64Ptr(1),
		SmartRoutingEnabled: true,
		RouteGroupIDs:       []int64{1, 2},
	}
}

// 前端快捷改组只发 group_id：若放行，备用路由会被静默清空，必须拒绝并给出明确错误码。
func TestAPIKeyUpdate_RejectsGroupIDOnlyEditOfSmartRoutingKey(t *testing.T) {
	svc, repo, _ := newSmartRouteService(smartRoutingKey(), activeSmartGroup(1), activeSmartGroup(2), activeSmartGroup(3))

	_, err := svc.Update(context.Background(), 1, 7, UpdateAPIKeyRequest{GroupID: smartRouteInt64Ptr(3)})
	require.ErrorIs(t, err, ErrAPIKeySmartRoutesRequireGroupIDs)
	require.Empty(t, repo.updateFields, "rejected update must not reach the repository")

	status, body := infraerrors.ToHTTP(err)
	require.Equal(t, 400, status)
	require.Equal(t, "API_KEY_SMART_ROUTES_REQUIRE_GROUP_IDS", body.Reason)

	// 显式关闭智能路由后，快捷改组是合法操作。
	disabled := false
	updated, err := svc.Update(context.Background(), 1, 7, UpdateAPIKeyRequest{
		GroupID: smartRouteInt64Ptr(3), SmartRoutingEnabled: &disabled,
	})
	require.NoError(t, err)
	require.Len(t, repo.updateFields, 1)
	require.False(t, updated.SmartRoutingEnabled)
	require.Empty(t, updated.RouteGroupIDs)
	require.Equal(t, int64(3), *updated.GroupID)
	require.NotNil(t, updated.Group)
	require.Equal(t, int64(3), updated.Group.ID, "response must carry the final primary group")
}

// 普通（非智能路由）Key 的快捷改组不受影响。
func TestAPIKeyUpdate_GroupIDOnlyEditOfPlainKeyStillWorks(t *testing.T) {
	key := &APIKey{
		ID: 2, UserID: 7, Key: "sk-plain", Name: "plain", Status: StatusActive,
		GroupID: smartRouteInt64Ptr(1),
	}
	svc, repo, _ := newSmartRouteService(key, activeSmartGroup(1), activeSmartGroup(3))

	updated, err := svc.Update(context.Background(), 2, 7, UpdateAPIKeyRequest{GroupID: smartRouteInt64Ptr(3)})
	require.NoError(t, err)
	require.Len(t, repo.updateFields, 1)
	require.Equal(t, APIKeyUpdateFields{GroupID: true}, repo.updateFields[0])
	require.Equal(t, int64(3), *updated.GroupID)
	require.Equal(t, int64(3), updated.Group.ID)
}

// 智能路由 Key 携带完整路由列表时，group_id 与首项一致即接受，并回填主分组。
func TestAPIKeyUpdate_SmartRoutingPrimaryMismatchRejected(t *testing.T) {
	svc, repo, _ := newSmartRouteService(smartRoutingKey(), activeSmartGroup(1), activeSmartGroup(2), activeSmartGroup(3))

	_, err := svc.Update(context.Background(), 1, 7, UpdateAPIKeyRequest{
		GroupID:       smartRouteInt64Ptr(2),
		RouteGroupIDs: int64PtrList(3, 2),
	})
	require.ErrorIs(t, err, ErrSmartRoutingPrimaryMismatch)

	status, body := infraerrors.ToHTTP(err)
	require.Equal(t, 400, status)
	require.Equal(t, "SMART_ROUTING_PRIMARY_GROUP_MISMATCH", body.Reason)
	require.Empty(t, repo.updateFields)
}

func TestAPIKeyUpdate_SmartRoutingRoutesReorderUpdatesPrimaryGroup(t *testing.T) {
	svc, repo, _ := newSmartRouteService(smartRoutingKey(), activeSmartGroup(1), activeSmartGroup(2), activeSmartGroup(3))

	updated, err := svc.Update(context.Background(), 1, 7, UpdateAPIKeyRequest{
		GroupID:       smartRouteInt64Ptr(3),
		RouteGroupIDs: int64PtrList(3, 2),
	})
	require.NoError(t, err)
	require.Len(t, repo.updateFields, 1)
	require.Equal(t, APIKeyUpdateFields{
		GroupID: true, SmartRoutingEnabled: true, RouteGroups: true,
	}, repo.updateFields[0])
	require.Equal(t, []int64{3, 2}, updated.RouteGroupIDs)
	require.Equal(t, int64(3), *updated.GroupID)
	require.NotNil(t, updated.Group)
	require.Equal(t, int64(3), updated.Group.ID)
	require.True(t, updated.IsSmartRouting())
}

// group_ids 作为 route_group_ids 的别名，单独使用即可完成智能路由更新。
func TestAPIKeyUpdate_AcceptsGroupIDsAlias(t *testing.T) {
	svc, repo, _ := newSmartRouteService(smartRoutingKey(), activeSmartGroup(1), activeSmartGroup(2), activeSmartGroup(3))

	updated, err := svc.Update(context.Background(), 1, 7, UpdateAPIKeyRequest{
		GroupIDs:            int64PtrList(2, 3),
		SmartRoutingEnabled: boolPtrForImageBillingTest(true),
	})
	require.NoError(t, err)
	require.Equal(t, []int64{2, 3}, updated.RouteGroupIDs)
	require.Equal(t, int64(2), *updated.GroupID)
	require.NotNil(t, updated.Group)
	require.Equal(t, int64(2), updated.Group.ID)
	require.Equal(t, APIKeyUpdateFields{
		GroupID: true, SmartRoutingEnabled: true, RouteGroups: true,
	}, repo.updateFields[0])
}

func TestAPIKeyUpdate_RejectsConflictingRouteAliases(t *testing.T) {
	svc, repo, _ := newSmartRouteService(smartRoutingKey(), activeSmartGroup(1), activeSmartGroup(2), activeSmartGroup(3))

	_, err := svc.Update(context.Background(), 1, 7, UpdateAPIKeyRequest{
		RouteGroupIDs: int64PtrList(1, 2),
		GroupIDs:      int64PtrList(2, 1),
	})
	require.ErrorIs(t, err, ErrSmartRoutingInputConflict)

	status, body := infraerrors.ToHTTP(err)
	require.Equal(t, 400, status)
	require.Equal(t, "SMART_ROUTING_ROUTE_INPUT_CONFLICT", body.Reason)
	require.Empty(t, repo.updateFields)

	// 内容一致的重复提交允许。
	_, err = svc.Update(context.Background(), 1, 7, UpdateAPIKeyRequest{
		RouteGroupIDs: int64PtrList(1, 2),
		GroupIDs:      int64PtrList(1, 2),
	})
	require.NoError(t, err)
}

// 去重后只剩一个候选分组：关闭智能路由，不写 route 行，主分组保留。
func TestAPIKeyUpdate_SingleRouteNormalizesToPlainGroup(t *testing.T) {
	svc, repo, _ := newSmartRouteService(smartRoutingKey(), activeSmartGroup(1), activeSmartGroup(2))

	updated, err := svc.Update(context.Background(), 1, 7, UpdateAPIKeyRequest{
		RouteGroupIDs: int64PtrList(2),
	})
	require.NoError(t, err)
	require.False(t, updated.SmartRoutingEnabled, "flag must not stay enabled with one candidate")
	require.Empty(t, updated.RouteGroupIDs, "no route rows for a single group")
	require.Equal(t, int64(2), *updated.GroupID)
	require.Equal(t, APIKeyRouteModeSingle, updated.RouteMode())
	require.False(t, updated.IsSmartRouting())
	require.Contains(t, repo.updateFields, APIKeyUpdateFields{
		GroupID: true, SmartRoutingEnabled: true, RouteGroups: true,
	})
}

func TestAPIKeyCreate_SingleRouteNormalizesToPlainGroup(t *testing.T) {
	svc, repo, _ := newSmartRouteService(&APIKey{UserID: 7}, activeSmartGroup(1))
	svc.cfg = &config.Config{Default: config.DefaultConfig{APIKeyPrefix: "sk-"}}

	created, err := svc.Create(context.Background(), 7, CreateAPIKeyRequest{
		Name:                "smart single",
		SmartRoutingEnabled: true,
		RouteGroupIDs:       []int64{1},
	})
	require.NoError(t, err)
	require.Len(t, repo.created, 1)
	require.False(t, created.SmartRoutingEnabled)
	require.Empty(t, created.RouteGroupIDs)
	require.Equal(t, int64(1), *created.GroupID)
	require.NotNil(t, created.Group)
	require.Equal(t, int64(1), created.Group.ID)
	require.Equal(t, APIKeyRouteModeSingle, created.RouteMode())
}

func TestAPIKeyCreate_AcceptsGroupIDsAlias(t *testing.T) {
	svc, repo, _ := newSmartRouteService(&APIKey{UserID: 7}, activeSmartGroup(1), activeSmartGroup(2))
	svc.cfg = &config.Config{Default: config.DefaultConfig{APIKeyPrefix: "sk-"}}

	created, err := svc.Create(context.Background(), 7, CreateAPIKeyRequest{
		Name:                "smart alias",
		SmartRoutingEnabled: true,
		GroupIDs:            []int64{2, 1},
	})
	require.NoError(t, err)
	require.Len(t, repo.created, 1)
	require.Equal(t, []int64{2, 1}, created.RouteGroupIDs)
	require.Equal(t, int64(2), *created.GroupID)
	require.NotNil(t, created.Group)
	require.Equal(t, int64(2), created.Group.ID)
	require.True(t, created.IsSmartRouting())
	require.Equal(t, APIKeyRouteModeSmart, created.RouteMode())
}

func TestAPIKeyCreate_RejectsConflictingRouteAliases(t *testing.T) {
	svc, repo, _ := newSmartRouteService(&APIKey{UserID: 7}, activeSmartGroup(1), activeSmartGroup(2))
	svc.cfg = &config.Config{Default: config.DefaultConfig{APIKeyPrefix: "sk-"}}

	_, err := svc.Create(context.Background(), 7, CreateAPIKeyRequest{
		Name:                "smart conflict",
		SmartRoutingEnabled: true,
		RouteGroupIDs:       []int64{1, 2},
		GroupIDs:            []int64{2, 1},
	})
	require.ErrorIs(t, err, ErrSmartRoutingInputConflict)
	require.Empty(t, repo.created)
}

func TestAPIKeyCreate_RejectsPrimaryGroupMismatch(t *testing.T) {
	svc, _, _ := newSmartRouteService(&APIKey{UserID: 7}, activeSmartGroup(1), activeSmartGroup(2))
	svc.cfg = &config.Config{Default: config.DefaultConfig{APIKeyPrefix: "sk-"}}

	_, err := svc.Create(context.Background(), 7, CreateAPIKeyRequest{
		Name:                "smart mismatch",
		SmartRoutingEnabled: true,
		GroupID:             smartRouteInt64Ptr(2),
		RouteGroupIDs:       []int64{1, 2},
	})
	require.ErrorIs(t, err, ErrSmartRoutingPrimaryMismatch)
}

// 关闭智能路由但仍传路由列表时，按列表首项落主分组，保证别名语义一致。
func TestAPIKeyUpdate_DisableSmartRoutingWithRouteListKeepsFirstGroup(t *testing.T) {
	svc, repo, _ := newSmartRouteService(smartRoutingKey(), activeSmartGroup(1), activeSmartGroup(2), activeSmartGroup(3))
	disabled := false

	updated, err := svc.Update(context.Background(), 1, 7, UpdateAPIKeyRequest{
		SmartRoutingEnabled: &disabled,
		RouteGroupIDs:       int64PtrList(3, 2),
	})
	require.NoError(t, err)
	require.False(t, updated.SmartRoutingEnabled)
	require.Empty(t, updated.RouteGroupIDs)
	require.Equal(t, int64(3), *updated.GroupID)
	require.NotNil(t, updated.Group)
	require.Equal(t, int64(3), updated.Group.ID)
	require.Len(t, repo.updateFields, 1)
}

// 未开启智能路由但只提交路由列表（别名）：按首项绑定主分组，不写 route 行。
func TestAPIKeyCreate_RouteListWithoutSmartFlagBindsFirstGroup(t *testing.T) {
	svc, repo, _ := newSmartRouteService(&APIKey{UserID: 7}, activeSmartGroup(1), activeSmartGroup(2))
	svc.cfg = &config.Config{Default: config.DefaultConfig{APIKeyPrefix: "sk-"}}

	created, err := svc.Create(context.Background(), 7, CreateAPIKeyRequest{
		Name:          "alias only",
		RouteGroupIDs: []int64{2, 1},
	})
	require.NoError(t, err)
	require.Len(t, repo.created, 1)
	require.False(t, created.SmartRoutingEnabled)
	require.Empty(t, created.RouteGroupIDs)
	require.Equal(t, int64(2), *created.GroupID)
	require.NotNil(t, created.Group)
	require.Equal(t, int64(2), created.Group.ID)
	require.Equal(t, APIKeyRouteModeSingle, created.RouteMode())
}
