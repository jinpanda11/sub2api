package repository

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"strings"
	"testing"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/apikeyroutegroup"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	_ "modernc.org/sqlite"
)

// SQLite 的 foreign_keys 是连接级 PRAGMA；用 DSN 参数保证整个连接池都启用，
// 这样 route/group 外键冲突在单测里与 Postgres 行为一致。
func newAPIKeyRouteRepoSQLite(t *testing.T) (*apiKeyRepository, *dbent.Client) {
	t.Helper()

	name := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name())
	dsn := "file:" + url.PathEscape(name) + "?mode=memory&cache=shared&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	drv := entsql.OpenDB(dialect.SQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })

	return newAPIKeyRepositoryWithSQL(client, db), client
}

func mustCreateRouteGroup(t *testing.T, ctx context.Context, client *dbent.Client, name string) int64 {
	t.Helper()
	g, err := client.Group.Create().SetName(name).Save(ctx)
	require.NoError(t, err)
	return g.ID
}

func mustCreateRouteRepoKey(t *testing.T, ctx context.Context, repo *apiKeyRepository, userID int64, keyName string) *service.APIKey {
	t.Helper()
	key := &service.APIKey{
		UserID: userID,
		Key:    "sk-" + keyName,
		Name:   keyName,
		Status: service.StatusActive,
	}
	require.NoError(t, repo.Create(ctx, key))
	return key
}

func countRouteRows(t *testing.T, ctx context.Context, client *dbent.Client, apiKeyID int64) int {
	t.Helper()
	n, err := client.APIKeyRouteGroup.Query().
		Where(apikeyroutegroup.APIKeyIDEQ(apiKeyID)).
		Count(ctx)
	require.NoError(t, err)
	return n
}

func mustRouteRows(t *testing.T, ctx context.Context, client *dbent.Client, apiKeyID int64) []*dbent.APIKeyRouteGroup {
	t.Helper()
	rows, err := client.APIKeyRouteGroup.Query().
		Where(apikeyroutegroup.APIKeyIDEQ(apiKeyID)).
		Order(dbent.Asc(apikeyroutegroup.FieldPriority)).
		All(ctx)
	require.NoError(t, err)
	return rows
}

func TestAPIKeyRepositoryCreate_RouteGroupInsertFailureRollsBackKey(t *testing.T) {
	repo, client := newAPIKeyRouteRepoSQLite(t)
	ctx := context.Background()
	user := mustCreateAPIKeyRepoUser(t, ctx, client, "route-create-fk@test.com")
	groupID := mustCreateRouteGroup(t, ctx, client, "route-create-fk-group")

	key := &service.APIKey{
		UserID:              user.ID,
		Key:                 "sk-route-create-fk",
		Name:                "route-create-fk",
		Status:              service.StatusActive,
		GroupID:             &groupID,
		SmartRoutingEnabled: true,
		RouteGroupIDs:       []int64{groupID, 999999},
	}

	err := repo.Create(ctx, key)
	require.ErrorIs(t, err, service.ErrGroupNotFound, "missing route group must map to ErrGroupNotFound")

	count, countErr := client.APIKey.Query().Count(ctx)
	require.NoError(t, countErr)
	require.Zero(t, count, "a failed route insert must not leave a half-written api key")
	require.Zero(t, key.ID, "failed create must not expose a persisted id")
}

func TestAPIKeyRepositoryCreate_PrimaryGroupFKConflictMapsToGroupNotFound(t *testing.T) {
	repo, client := newAPIKeyRouteRepoSQLite(t)
	ctx := context.Background()
	user := mustCreateAPIKeyRepoUser(t, ctx, client, "route-create-primary-fk@test.com")

	missing := int64(999999)
	key := &service.APIKey{
		UserID:  user.ID,
		Key:     "sk-route-create-primary-fk",
		Name:    "route-create-primary-fk",
		Status:  service.StatusActive,
		GroupID: &missing,
	}

	err := repo.Create(ctx, key)
	require.ErrorIs(t, err, service.ErrGroupNotFound)
	require.NotErrorIs(t, err, service.ErrAPIKeyExists, "a group FK violation must not surface as a key conflict")

	count, countErr := client.APIKey.Query().Count(ctx)
	require.NoError(t, countErr)
	require.Zero(t, count)
}

func TestAPIKeyRepositoryCreate_PersistsOrderedRouteGroups(t *testing.T) {
	repo, client := newAPIKeyRouteRepoSQLite(t)
	ctx := context.Background()
	user := mustCreateAPIKeyRepoUser(t, ctx, client, "route-create-ordered@test.com")
	g1 := mustCreateRouteGroup(t, ctx, client, "route-order-a")
	g2 := mustCreateRouteGroup(t, ctx, client, "route-order-b")

	key := &service.APIKey{
		UserID:              user.ID,
		Key:                 "sk-route-create-ordered",
		Name:                "route-create-ordered",
		Status:              service.StatusActive,
		GroupID:             &g1,
		SmartRoutingEnabled: true,
		RouteGroupIDs:       []int64{g2, g1},
	}
	require.NoError(t, repo.Create(ctx, key))

	got, err := repo.GetByID(ctx, key.ID)
	require.NoError(t, err)
	require.True(t, got.SmartRoutingEnabled)
	require.Equal(t, []int64{g2, g1}, got.RouteGroupIDs, "route order is the priority order")

	var priorities []int
	for _, row := range mustRouteRows(t, ctx, client, key.ID) {
		priorities = append(priorities, row.Priority)
	}
	require.Equal(t, []int{0, 1}, priorities)
}

func TestAPIKeyRepositoryCreate_SingleSmartRouteNormalizesToPlainKey(t *testing.T) {
	repo, client := newAPIKeyRouteRepoSQLite(t)
	ctx := context.Background()
	user := mustCreateAPIKeyRepoUser(t, ctx, client, "route-create-single@test.com")
	g1 := mustCreateRouteGroup(t, ctx, client, "route-single-a")

	key := &service.APIKey{
		UserID:              user.ID,
		Key:                 "sk-route-create-single",
		Name:                "route-create-single",
		Status:              service.StatusActive,
		GroupID:             &g1,
		SmartRoutingEnabled: true,
		RouteGroupIDs:       []int64{g1, g1},
	}
	require.NoError(t, repo.Create(ctx, key))
	require.False(t, key.SmartRoutingEnabled, "a single candidate cannot stay smart-routing")
	require.Empty(t, key.RouteGroupIDs)

	got, err := repo.GetByID(ctx, key.ID)
	require.NoError(t, err)
	require.False(t, got.SmartRoutingEnabled)
	require.Empty(t, got.RouteGroupIDs)
	require.Zero(t, countRouteRows(t, ctx, client, key.ID))
}

func TestAPIKeyRepositoryUpdate_RouteGroupFailureKeepsPreviousState(t *testing.T) {
	repo, client := newAPIKeyRouteRepoSQLite(t)
	ctx := context.Background()
	user := mustCreateAPIKeyRepoUser(t, ctx, client, "route-update-rollback@test.com")
	g1 := mustCreateRouteGroup(t, ctx, client, "route-update-a")
	g2 := mustCreateRouteGroup(t, ctx, client, "route-update-b")

	key := &service.APIKey{
		UserID:              user.ID,
		Key:                 "sk-route-update-rollback",
		Name:                "before",
		Status:              service.StatusActive,
		GroupID:             &g1,
		SmartRoutingEnabled: true,
		RouteGroupIDs:       []int64{g1, g2},
	}
	require.NoError(t, repo.Create(ctx, key))

	updated := *key
	updated.Name = "after"
	updated.RouteGroupIDs = []int64{g1, 999999}
	err := repo.Update(ctx, &updated, service.APIKeyUpdateFields{
		Name: true, GroupID: true, SmartRoutingEnabled: true, RouteGroups: true,
	})
	require.ErrorIs(t, err, service.ErrGroupNotFound)

	got, err := repo.GetByID(ctx, key.ID)
	require.NoError(t, err)
	require.Equal(t, "before", got.Name, "api key update must roll back with the route insert")
	require.Equal(t, []int64{g1, g2}, got.RouteGroupIDs, "previous route rows must survive a failed replace")
	require.True(t, got.SmartRoutingEnabled)
}

func TestAPIKeyRepositoryUpdate_PrimaryGroupFKConflictMapsToGroupNotFound(t *testing.T) {
	repo, client := newAPIKeyRouteRepoSQLite(t)
	ctx := context.Background()
	user := mustCreateAPIKeyRepoUser(t, ctx, client, "route-update-primary-fk@test.com")

	key := mustCreateRouteRepoKey(t, ctx, repo, user.ID, "route-update-primary-fk")

	missing := int64(999999)
	key.Name = "renamed"
	key.GroupID = &missing
	err := repo.Update(ctx, key, service.APIKeyUpdateFields{Name: true, GroupID: true})
	require.ErrorIs(t, err, service.ErrGroupNotFound)

	got, err := repo.GetByID(ctx, key.ID)
	require.NoError(t, err)
	require.Equal(t, "route-update-primary-fk", got.Name, "failed key update must not touch name")
	require.Nil(t, got.GroupID)
}

func TestAPIKeyRepositoryUpdate_MissingKeyDoesNotWriteRouteRows(t *testing.T) {
	repo, client := newAPIKeyRouteRepoSQLite(t)
	ctx := context.Background()
	user := mustCreateAPIKeyRepoUser(t, ctx, client, "route-update-missing@test.com")
	g1 := mustCreateRouteGroup(t, ctx, client, "route-missing-a")

	key := mustCreateRouteRepoKey(t, ctx, repo, user.ID, "route-update-missing")
	require.NoError(t, repo.Delete(ctx, key.ID))

	key.RouteGroupIDs = []int64{g1}
	err := repo.Update(ctx, key, service.APIKeyUpdateFields{RouteGroups: true})
	require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
	require.Zero(t, countRouteRows(t, ctx, client, key.ID), "no route rows for a deleted key")

	missingKey := &service.APIKey{ID: 999999, RouteGroupIDs: []int64{g1}}
	err = repo.Update(ctx, missingKey, service.APIKeyUpdateFields{RouteGroups: true})
	require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
	require.Zero(t, countRouteRows(t, ctx, client, 999999))
}

func TestAPIKeyRepositoryUpdate_DoesNotOverwriteUndeclaredHotPathColumns(t *testing.T) {
	repo, client := newAPIKeyRouteRepoSQLite(t)
	ctx := context.Background()
	user := mustCreateAPIKeyRepoUser(t, ctx, client, "route-update-fields@test.com")

	key := &service.APIKey{
		UserID:      user.ID,
		Key:         "sk-route-update-fields",
		Name:        "before",
		Status:      service.StatusActive,
		Quota:       100,
		RateLimit5h: 50,
	}
	require.NoError(t, repo.Create(ctx, key))

	_, err := repo.IncrementQuotaUsed(ctx, key.ID, 30)
	require.NoError(t, err)
	// IncrementRateLimitUsage 使用 Postgres INTERVAL 语法，SQLite 单测直接写列模拟并发累计。
	_, err = client.APIKey.UpdateOneID(key.ID).SetUsage5h(12).Save(ctx)
	require.NoError(t, err)

	stale := *key
	stale.Name = "after"
	// 模拟旧快照：调用方对象里的用量仍是 0，如果不声明列就整行回写会覆盖计费结果。
	stale.QuotaUsed = 0
	stale.Usage5h = 0
	require.NoError(t, repo.Update(ctx, &stale, service.APIKeyUpdateFields{Name: true}))

	got, err := repo.GetByID(ctx, key.ID)
	require.NoError(t, err)
	require.Equal(t, "after", got.Name)
	require.InDelta(t, 30, got.QuotaUsed, 1e-9, "quota_used must be left to the billing hot path")
	require.InDelta(t, 12, got.Usage5h, 1e-9, "usage_5h must be left to the billing hot path")
	require.False(t, got.SmartRoutingEnabled)
	require.Empty(t, got.RouteGroupIDs)
}

func TestAPIKeyRepositoryUpdate_DisablingSmartRoutingClearsRouteRows(t *testing.T) {
	repo, client := newAPIKeyRouteRepoSQLite(t)
	ctx := context.Background()
	user := mustCreateAPIKeyRepoUser(t, ctx, client, "route-disable@test.com")
	g1 := mustCreateRouteGroup(t, ctx, client, "route-disable-a")
	g2 := mustCreateRouteGroup(t, ctx, client, "route-disable-b")

	key := &service.APIKey{
		UserID:              user.ID,
		Key:                 "sk-route-disable",
		Name:                "route-disable",
		Status:              service.StatusActive,
		GroupID:             &g1,
		SmartRoutingEnabled: true,
		RouteGroupIDs:       []int64{g1, g2},
	}
	require.NoError(t, repo.Create(ctx, key))

	key.SmartRoutingEnabled = false
	key.RouteGroupIDs = nil
	require.NoError(t, repo.Update(ctx, key, service.APIKeyUpdateFields{
		SmartRoutingEnabled: true, RouteGroups: true,
	}))

	got, err := repo.GetByID(ctx, key.ID)
	require.NoError(t, err)
	require.False(t, got.SmartRoutingEnabled)
	require.Empty(t, got.RouteGroupIDs)
	require.Zero(t, countRouteRows(t, ctx, client, key.ID))
}

func TestTranslateAPIKeyWriteError_PostgresCodes(t *testing.T) {
	pqUnique := &pq.Error{Code: "23505", Constraint: "api_key_route_groups_api_key_id_group_id_key"}
	pqGroupFK := &pq.Error{Code: "23503", Constraint: "api_key_route_groups_group_id_fkey", Detail: "Key (group_id)=(9) is not present in table \"groups\"."}
	pqOtherFK := &pq.Error{Code: "23503", Constraint: "api_keys_user_id_fkey", Detail: "Key (user_id)=(9) is not present in table \"users\"."}

	createCases := []struct {
		name       string
		err        error
		groupBound bool
		want       error
	}{
		{"key unique", apiKeyStageError(apiKeyWriteStageKey, pqUnique), false, service.ErrAPIKeyExists},
		{"route unique", apiKeyStageError(apiKeyWriteStageRoutes, pqUnique), true, service.ErrAPIKeyRouteConflict},
		{"group fk on route", apiKeyStageError(apiKeyWriteStageRoutes, pqGroupFK), true, service.ErrGroupNotFound},
		{"group fk on key", apiKeyStageError(apiKeyWriteStageKey, pqGroupFK), true, service.ErrGroupNotFound},
		{"user fk on key", apiKeyStageError(apiKeyWriteStageKey, pqOtherFK), false, nil},
	}
	for _, tc := range createCases {
		t.Run("create/"+tc.name, func(t *testing.T) {
			err := translateAPIKeyCreateError(tc.err, tc.groupBound)
			if tc.want == nil {
				require.NotErrorIs(t, err, service.ErrGroupNotFound)
				require.NotErrorIs(t, err, service.ErrAPIKeyExists)
				return
			}
			require.ErrorIs(t, err, tc.want)
		})
	}

	updateCases := []struct {
		name       string
		err        error
		groupBound bool
		want       error
	}{
		{"key unique", apiKeyStageError(apiKeyWriteStageKey, pqUnique), true, nil},
		{"route unique", apiKeyStageError(apiKeyWriteStageRoutes, pqUnique), true, service.ErrAPIKeyRouteConflict},
		{"group fk on route", apiKeyStageError(apiKeyWriteStageRoutes, pqGroupFK), true, service.ErrGroupNotFound},
		{"group fk on key", apiKeyStageError(apiKeyWriteStageKey, pqGroupFK), true, service.ErrGroupNotFound},
	}
	for _, tc := range updateCases {
		t.Run("update/"+tc.name, func(t *testing.T) {
			err := translateAPIKeyUpdateError(tc.err, tc.groupBound)
			if tc.want == nil {
				require.NotErrorIs(t, err, service.ErrGroupNotFound)
				require.NotErrorIs(t, err, service.ErrAPIKeyRouteConflict)
				return
			}
			require.ErrorIs(t, err, tc.want)
		})
	}
}

func TestIsRetryableAPIKeyRouteTxError(t *testing.T) {
	require.True(t, isRetryableAPIKeyRouteTxError(apiKeyStageError(apiKeyWriteStageRoutes, &pq.Error{Code: "23505"}), true))
	require.False(t, isRetryableAPIKeyRouteTxError(apiKeyStageError(apiKeyWriteStageRoutes, &pq.Error{Code: "23505"}), false))
	require.True(t, isRetryableAPIKeyRouteTxError(&pq.Error{Code: "40001"}, false))
	require.True(t, isRetryableAPIKeyRouteTxError(&pq.Error{Code: "40P01"}, false))
	require.False(t, isRetryableAPIKeyRouteTxError(errors.New("boom"), true))
}

func TestNormalizeAPIKeyRouteGroups(t *testing.T) {
	ids, smart := normalizeAPIKeyRouteGroups(true, []int64{2, 1, 2, 0, -1})
	require.True(t, smart)
	require.Equal(t, []int64{2, 1}, ids)

	ids, smart = normalizeAPIKeyRouteGroups(true, []int64{5, 5})
	require.False(t, smart, "dedup leaves a single candidate")
	require.Nil(t, ids)

	ids, smart = normalizeAPIKeyRouteGroups(false, []int64{1, 2})
	require.False(t, smart)
	require.Nil(t, ids)
}
