package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/apikey"
	"github.com/Wei-Shaw/sub2api/ent/apikeyroutegroup"
	"github.com/Wei-Shaw/sub2api/ent/group"
	"github.com/Wei-Shaw/sub2api/ent/schema/mixins"
	"github.com/Wei-Shaw/sub2api/ent/user"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
)

type apiKeyRepository struct {
	client *dbent.Client
	sql    sqlExecutor
}

func NewAPIKeyRepository(client *dbent.Client, sqlDB *sql.DB) service.APIKeyRepository {
	return newAPIKeyRepositoryWithSQL(client, sqlDB)
}

func newAPIKeyRepositoryWithSQL(client *dbent.Client, sqlq sqlExecutor) *apiKeyRepository {
	return &apiKeyRepository{client: client, sql: sqlq}
}

func (r *apiKeyRepository) activeQuery() *dbent.APIKeyQuery {
	// 默认过滤已软删除记录，避免删除后仍被查询到。
	return r.client.APIKey.Query().Where(apikey.DeletedAtIsNil())
}

const apiKeyRouteTxMaxAttempts = 3

// apiKeyWriteStage marks which statement of an API key write failed so callers
// can translate constraint errors without guessing from the driver message.
type apiKeyWriteStage int

const (
	apiKeyWriteStageKey apiKeyWriteStage = iota
	apiKeyWriteStageRoutes
)

type apiKeyWriteError struct {
	stage apiKeyWriteStage
	err   error
}

func (e *apiKeyWriteError) Error() string { return e.err.Error() }
func (e *apiKeyWriteError) Unwrap() error { return e.err }

func apiKeyStageError(stage apiKeyWriteStage, err error) error {
	if err == nil {
		return nil
	}
	return &apiKeyWriteError{stage: stage, err: err}
}

func apiKeyWriteStageOf(err error) (apiKeyWriteStage, bool) {
	var writeErr *apiKeyWriteError
	if errors.As(err, &writeErr) {
		return writeErr.stage, true
	}
	return 0, false
}

// normalizeAPIKeyRouteGroups deduplicates the ordered route list and enforces
// the persisted invariant: smart routing needs at least two candidates. A
// single candidate is persisted as a plain primary group with no route rows.
func normalizeAPIKeyRouteGroups(smartEnabled bool, ids []int64) ([]int64, bool) {
	if len(ids) > 0 {
		seen := make(map[int64]struct{}, len(ids))
		normalized := make([]int64, 0, len(ids))
		for _, id := range ids {
			if id <= 0 {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			normalized = append(normalized, id)
		}
		ids = normalized
	}
	if !smartEnabled || len(ids) < 2 {
		return nil, false
	}
	return ids, true
}

// Create inserts the API key and its ordered route rows in one transaction, so
// a failed route write never leaves a key without its routing table.
func (r *apiKeyRepository) Create(ctx context.Context, key *service.APIKey) error {
	routeGroupIDs, smartEnabled := normalizeAPIKeyRouteGroups(key.SmartRoutingEnabled, key.RouteGroupIDs)
	// 回填规范化结果，保证调用方拿到的对象与落库状态一致。
	key.RouteGroupIDs = routeGroupIDs
	key.SmartRoutingEnabled = smartEnabled

	var created *dbent.APIKey
	var err error
	if tx := dbent.TxFromContext(ctx); tx != nil {
		created, err = r.createInTx(ctx, tx.Client(), key, routeGroupIDs, smartEnabled)
		err = translateAPIKeyCreateError(err, key.GroupID != nil || len(routeGroupIDs) > 0)
	} else {
		created, err = r.createWithRetry(ctx, key, routeGroupIDs, smartEnabled)
	}
	if err != nil {
		return err
	}

	key.ID = created.ID
	key.LastUsedAt = created.LastUsedAt
	key.CreatedAt = created.CreatedAt
	key.UpdatedAt = created.UpdatedAt
	return nil
}

func (r *apiKeyRepository) createWithRetry(ctx context.Context, key *service.APIKey, routeGroupIDs []int64, smartEnabled bool) (*dbent.APIKey, error) {
	var lastErr error
	for attempt := 0; attempt < apiKeyRouteTxMaxAttempts; attempt++ {
		tx, err := r.client.Tx(ctx)
		if err != nil {
			if errors.Is(err, dbent.ErrTxStarted) {
				// Fall back to the ambient client; the caller owns that transaction.
				created, createErr := r.createInTx(ctx, r.client, key, routeGroupIDs, smartEnabled)
				return created, translateAPIKeyCreateError(createErr, key.GroupID != nil || len(routeGroupIDs) > 0)
			}
			return nil, err
		}

		created, err := r.createInTx(ctx, tx.Client(), key, routeGroupIDs, smartEnabled)
		if err == nil {
			err = tx.Commit()
		} else {
			_ = tx.Rollback()
		}
		if err == nil {
			return created, nil
		}
		lastErr = err
		if !isRetryableAPIKeyRouteTxError(err, false) {
			break
		}
	}
	return nil, translateAPIKeyCreateError(lastErr, key.GroupID != nil || len(routeGroupIDs) > 0)
}

func (r *apiKeyRepository) createInTx(ctx context.Context, client *dbent.Client, key *service.APIKey, routeGroupIDs []int64, smartEnabled bool) (*dbent.APIKey, error) {
	builder := client.APIKey.Create().
		SetUserID(key.UserID).
		SetKey(key.Key).
		SetName(key.Name).
		SetStatus(key.Status).
		SetNillableGroupID(key.GroupID).
		SetNillableLastUsedAt(key.LastUsedAt).
		SetQuota(key.Quota).
		SetQuotaUsed(key.QuotaUsed).
		SetNillableExpiresAt(key.ExpiresAt).
		SetRateLimit5h(key.RateLimit5h).
		SetRateLimit1d(key.RateLimit1d).
		SetRateLimit7d(key.RateLimit7d).
		SetSmartRoutingEnabled(smartEnabled)

	if len(key.IPWhitelist) > 0 {
		builder.SetIPWhitelist(key.IPWhitelist)
	}
	if len(key.IPBlacklist) > 0 {
		builder.SetIPBlacklist(key.IPBlacklist)
	}

	created, err := builder.Save(ctx)
	if err != nil {
		return nil, apiKeyStageError(apiKeyWriteStageKey, err)
	}
	if err := insertRouteGroups(ctx, client, created.ID, routeGroupIDs); err != nil {
		return nil, apiKeyStageError(apiKeyWriteStageRoutes, err)
	}
	return created, nil
}

// translateAPIKeyCreateError keeps create-time constraint mapping local: a key
// collision is a generic "exists" conflict, while a missing group is a 404 and
// must not be reported as an API key conflict.
//
// groupBound says the insert touched a group column or the route table. SQLite
// reports a bare "FOREIGN KEY constraint failed" without the column name, so for
// SQLite the write stage plus a group-bound key is the only available signal;
// Postgres still checks the constraint metadata.
func translateAPIKeyCreateError(err error, groupBound bool) error {
	if err == nil {
		return nil
	}
	stage, ok := apiKeyWriteStageOf(err)
	if !ok {
		return err
	}
	if isGroupForeignKeyViolation(err, stage == apiKeyWriteStageRoutes || groupBound) {
		return service.ErrGroupNotFound.WithCause(err)
	}
	if stage == apiKeyWriteStageKey && isUniqueConstraintViolation(err) {
		return service.ErrAPIKeyExists.WithCause(err)
	}
	if stage == apiKeyWriteStageRoutes && isUniqueConstraintViolation(err) {
		return service.ErrAPIKeyRouteConflict.WithCause(err)
	}
	return err
}

func insertRouteGroups(ctx context.Context, client *dbent.Client, apiKeyID int64, groupIDs []int64) error {
	if len(groupIDs) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(groupIDs))
	priority := 0
	for _, groupID := range groupIDs {
		if groupID <= 0 {
			continue
		}
		if _, ok := seen[groupID]; ok {
			continue
		}
		seen[groupID] = struct{}{}
		if _, err := client.APIKeyRouteGroup.Create().
			SetAPIKeyID(apiKeyID).
			SetGroupID(groupID).
			SetPriority(priority).
			Save(ctx); err != nil {
			return err
		}
		priority++
	}
	return nil
}

func (r *apiKeyRepository) replaceRouteGroups(ctx context.Context, client *dbent.Client, key *service.APIKey) error {
	if _, err := client.APIKeyRouteGroup.Delete().Where(apikeyroutegroup.APIKeyIDEQ(key.ID)).Exec(ctx); err != nil {
		return err
	}
	// 关联表只服务智能路由（至少两个候选）；不足两个候选时不落行，
	// 保持「单分组 Key 没有 route 行」的持久化不变量。
	normalized, smart := normalizeAPIKeyRouteGroups(true, key.RouteGroupIDs)
	if !smart {
		return nil
	}
	return insertRouteGroups(ctx, client, key.ID, normalized)
}

func isForeignKeyViolation(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pq.Error
	if errors.As(err, &pgErr) {
		return pgErr.Code == "23503"
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "foreign key constraint")
}

func isGroupForeignKeyViolation(err error, groupBound bool) bool {
	if !isForeignKeyViolation(err) {
		return false
	}
	var pgErr *pq.Error
	if errors.As(err, &pgErr) {
		// Postgres 能给出约束名与目标表。只认指向 groups 的引用，避免把
		// api_key_route_groups -> api_keys 的外键误判为分组缺失。
		constraint := strings.ToLower(pgErr.Constraint)
		detail := strings.ToLower(pgErr.Detail)
		return strings.Contains(detail, `table "groups"`) ||
			strings.Contains(constraint, "_group_id_fkey") ||
			strings.Contains(constraint, "_groups_")
	}
	// SQLite 只报 "FOREIGN KEY constraint failed"：退回"本次写入是否涉及分组"。
	return groupBound
}

// isRetryableAPIKeyRouteTxError covers transaction aborts that a fresh attempt
// can resolve. Deadlocks and serialization failures are always worth a retry;
// retryRouteConflicts additionally accepts route-table unique conflicts because
// Update deletes then reinserts rows, and a concurrent writer's rows may only
// become visible after this transaction's DELETE snapshot was taken. Create
// never re-inserts an existing key id, so those conflicts are final there.
func isRetryableAPIKeyRouteTxError(err error, retryRouteConflicts bool) bool {
	if err == nil {
		return false
	}
	var pgErr *pq.Error
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "40001", "40P01":
			return true
		}
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "deadlock detected") ||
		strings.Contains(msg, "could not serialize access") ||
		strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "database table is locked") {
		return true
	}
	if retryRouteConflicts {
		if stage, ok := apiKeyWriteStageOf(err); ok && stage == apiKeyWriteStageRoutes {
			return isUniqueConstraintViolation(err)
		}
	}
	return false
}

func (r *apiKeyRepository) GetByID(ctx context.Context, id int64) (*service.APIKey, error) {
	m, err := r.activeQuery().
		Where(apikey.IDEQ(id)).
		WithUser().
		WithGroup().
		WithRouteGroups().
		Only(ctx)
	if err != nil {
		if dbent.IsNotFound(err) {
			return nil, service.ErrAPIKeyNotFound
		}
		return nil, err
	}
	return apiKeyEntityToService(m), nil
}

// GetKeyAndOwnerID 根据 API Key ID 获取其 key 与所有者（用户）ID。
// 相比 GetByID，此方法性能更优，因为：
//   - 使用 Select() 只查询必要字段，减少数据传输量
//   - 不加载完整的 API Key 实体及其关联数据（User、Group 等）
//   - 适用于删除等只需 key 与用户 ID 的场景
func (r *apiKeyRepository) GetKeyAndOwnerID(ctx context.Context, id int64) (string, int64, error) {
	m, err := r.activeQuery().
		Where(apikey.IDEQ(id)).
		Select(apikey.FieldKey, apikey.FieldUserID).
		Only(ctx)
	if err != nil {
		if dbent.IsNotFound(err) {
			return "", 0, service.ErrAPIKeyNotFound
		}
		return "", 0, err
	}
	return m.Key, m.UserID, nil
}

func (r *apiKeyRepository) GetByKey(ctx context.Context, key string) (*service.APIKey, error) {
	m, err := r.activeQuery().
		Where(apikey.KeyEQ(key)).
		WithUser(func(q *dbent.UserQuery) {
			q.WithAllowedGroups(func(gq *dbent.GroupQuery) {
				gq.Select(group.FieldID)
			})
		}).
		WithGroup().
		WithRouteGroups().
		Only(ctx)
	if err != nil {
		if dbent.IsNotFound(err) {
			return nil, service.ErrAPIKeyNotFound
		}
		return nil, err
	}
	return apiKeyEntityToService(m), nil
}

func (r *apiKeyRepository) GetByKeyForAuth(ctx context.Context, key string) (*service.APIKey, error) {
	m, err := r.activeQuery().
		Where(apikey.KeyEQ(key)).
		Select(
			apikey.FieldID,
			apikey.FieldUserID,
			apikey.FieldGroupID,
			apikey.FieldSmartRoutingEnabled,
			apikey.FieldName,
			apikey.FieldStatus,
			apikey.FieldIPWhitelist,
			apikey.FieldIPBlacklist,
			apikey.FieldQuota,
			apikey.FieldQuotaUsed,
			apikey.FieldExpiresAt,
			apikey.FieldRateLimit5h,
			apikey.FieldRateLimit1d,
			apikey.FieldRateLimit7d,
		).
		WithUser(func(q *dbent.UserQuery) {
			q.Select(
				user.FieldID,
				user.FieldEmail,
				user.FieldUsername,
				user.FieldStatus,
				user.FieldRole,
				user.FieldBalance,
				user.FieldConcurrency,
				user.FieldBalanceNotifyEnabled,
				user.FieldRestrictPublicGroups,
				user.FieldBalanceNotifyThresholdType,
				user.FieldBalanceNotifyThreshold,
				user.FieldBalanceNotifyExtraEmails,
				user.FieldTotalRecharged,
				user.FieldSignupSource,
				user.FieldLastLoginAt,
				user.FieldLastActiveAt,
				user.FieldRpmLimit,
			)
			q.WithAllowedGroups(func(gq *dbent.GroupQuery) {
				gq.Select(group.FieldID)
			})
		}).
		WithGroup(func(q *dbent.GroupQuery) {
			q.Select(
				group.FieldID,
				group.FieldName,
				group.FieldPlatform,
				group.FieldIsExclusive,
				group.FieldStatus,
				group.FieldSubscriptionType,
				group.FieldRateMultiplier,
				group.FieldDailyLimitUsd,
				group.FieldWeeklyLimitUsd,
				group.FieldMonthlyLimitUsd,
				group.FieldAllowImageGeneration,
				group.FieldAllowBatchImageGeneration,
				group.FieldImageCountBilling,
				group.FieldImageRateIndependent,
				group.FieldImageRateMultiplier,
				group.FieldImagePrice1k,
				group.FieldImagePrice2k,
				group.FieldImagePrice4k,
				group.FieldImagePrice8k,
				group.FieldVideoRateIndependent,
				group.FieldVideoRateMultiplier,
				group.FieldVideoPrice480p,
				group.FieldVideoPrice720p,
				group.FieldVideoPrice1080p,
				group.FieldVideoModelPrices,
				group.FieldWebSearchPricePerCall,
				group.FieldSearchPricePer1k,
				group.FieldAudioRealtimePricePerMin,
				group.FieldAudioTtsPricePerMillionChars,
				group.FieldAudioSttPricePerHour,
				group.FieldLongContextPricingEnabled,
				group.FieldModelPricing,
				group.FieldClaudeCodeOnly,
				group.FieldFallbackGroupID,
				group.FieldFallbackGroupIDOnInvalidRequest,
				group.FieldModelRoutingEnabled,
				group.FieldModelRouting,
				group.FieldMcpXMLInject,
				group.FieldSupportedModelScopes,
				group.FieldAllowMessagesDispatch,
				group.FieldAllowLive,
				group.FieldForceOpenaiFast,
				group.FieldForceOpenaiUltrafast,
				group.FieldFreeOpenaiFast,
				group.FieldDefaultMappedModel,
				group.FieldMessagesDispatchModelConfig,
				group.FieldModelAllowlist,
				group.FieldCodexModelsManifestConfig,
				group.FieldRpmLimit,
				group.FieldMaxReasoningEffort,
				group.FieldMaxReasoningEffortOverLimit,
				group.FieldReasoningEffortMappings,
				group.FieldPeakRateEnabled,
				group.FieldPeakStart,
				group.FieldPeakEnd,
				group.FieldPeakRateMultiplier,
				// 分组利润控制：认证快照是调度门 enable 判定的直接来源，
				// 漏选会让门静默失效；新增快照分组字段时必须同步本投影，
				// 集成测试对账兜底。
				group.FieldProfitControlEnabled,
				group.FieldProfitMinMargin,
				group.FieldProfitSafetyBuffer,
				// OpenAI 选号从 ctx 分组读取隐私门，漏选会放行未设置隐私的账号。
				group.FieldRequirePrivacySet,
			)
		}).
		WithRouteGroups().
		Only(ctx)
	if err != nil {
		if dbent.IsNotFound(err) {
			return nil, service.ErrAPIKeyNotFound
		}
		return nil, err
	}
	return apiKeyEntityToService(m), nil
}

func (r *apiKeyRepository) Update(ctx context.Context, key *service.APIKey, fields service.APIKeyUpdateFields) error {
	// 空掩码代表调用方不改任何列，直接返回，避免产生一次无意义的整行写。
	if fields.IsEmpty() {
		return nil
	}

	var routeGroupIDs []int64
	if fields.RouteGroups {
		var smartEnabled bool
		routeGroupIDs, smartEnabled = normalizeAPIKeyRouteGroups(key.SmartRoutingEnabled, key.RouteGroupIDs)
		key.RouteGroupIDs = routeGroupIDs
		// 单组/空列表无法支撑智能路由：落库时关闭开关，避免脏状态。
		if key.SmartRoutingEnabled != smartEnabled {
			key.SmartRoutingEnabled = smartEnabled
			fields.SmartRoutingEnabled = true
		}
	}

	now := time.Now()
	// groupBound 表示这次写入可能命中 groups 外键（主分组或路由行）。
	groupBound := (fields.GroupID && key.GroupID != nil) || len(routeGroupIDs) > 0
	if tx := dbent.TxFromContext(ctx); tx != nil {
		// 调用方已开启事务：沿用同一 client，由调用方负责提交/回滚。
		if err := r.updateInTx(ctx, tx.Client(), key, fields, routeGroupIDs, now); err != nil {
			return translateAPIKeyUpdateError(err, groupBound)
		}
		key.UpdatedAt = now
		return nil
	}

	var lastErr error
	for attempt := 0; attempt < apiKeyRouteTxMaxAttempts; attempt++ {
		tx, err := r.client.Tx(ctx)
		if err != nil {
			if errors.Is(err, dbent.ErrTxStarted) {
				if err := r.updateInTx(ctx, r.client, key, fields, routeGroupIDs, now); err != nil {
					return translateAPIKeyUpdateError(err, groupBound)
				}
				key.UpdatedAt = now
				return nil
			}
			return err
		}

		err = r.updateInTx(ctx, tx.Client(), key, fields, routeGroupIDs, now)
		if err == nil {
			err = tx.Commit()
		} else {
			_ = tx.Rollback()
		}
		if err == nil {
			key.UpdatedAt = now
			return nil
		}
		lastErr = err
		if !isRetryableAPIKeyRouteTxError(err, true) {
			break
		}
	}
	return translateAPIKeyUpdateError(lastErr, groupBound)
}

func (r *apiKeyRepository) updateInTx(ctx context.Context, client *dbent.Client, key *service.APIKey, fields service.APIKeyUpdateFields, routeGroupIDs []int64, now time.Time) error {
	// 使用原子操作：将软删除检查与更新合并到同一语句，避免竞态条件。
	// 之前的实现先检查 Exist 再 UpdateOneID，若在两步之间发生软删除，
	// 则会更新已删除的记录。
	// 这里选择 Update().Where()，确保只有未软删除记录能被更新。
	// 同时显式设置 updated_at，避免二次查询带来的并发可见性问题。
	builder := client.APIKey.Update().
		Where(apikey.IDEQ(key.ID), apikey.DeletedAtIsNil()).
		SetUpdatedAt(now)
	if fields.Name {
		builder.SetName(key.Name)
	}
	if fields.Status {
		builder.SetStatus(key.Status)
	}
	if fields.Quota {
		builder.SetQuota(key.Quota)
	}
	if fields.QuotaUsed {
		builder.SetQuotaUsed(key.QuotaUsed)
	}
	if fields.RateLimits {
		builder.
			SetRateLimit5h(key.RateLimit5h).
			SetRateLimit1d(key.RateLimit1d).
			SetRateLimit7d(key.RateLimit7d)
	}
	if fields.RateLimitUsage {
		builder.
			SetUsage5h(key.Usage5h).
			SetUsage1d(key.Usage1d).
			SetUsage7d(key.Usage7d)

		// Rate limit window start times
		if key.Window5hStart != nil {
			builder.SetWindow5hStart(*key.Window5hStart)
		} else {
			builder.ClearWindow5hStart()
		}
		if key.Window1dStart != nil {
			builder.SetWindow1dStart(*key.Window1dStart)
		} else {
			builder.ClearWindow1dStart()
		}
		if key.Window7dStart != nil {
			builder.SetWindow7dStart(*key.Window7dStart)
		} else {
			builder.ClearWindow7dStart()
		}
	}
	if fields.GroupID {
		if key.GroupID != nil {
			builder.SetGroupID(*key.GroupID)
		} else {
			builder.ClearGroupID()
		}
	}
	if fields.SmartRoutingEnabled {
		builder.SetSmartRoutingEnabled(key.SmartRoutingEnabled)
	}

	// Expiration time
	if fields.ExpiresAt {
		if key.ExpiresAt != nil {
			builder.SetExpiresAt(*key.ExpiresAt)
		} else {
			builder.ClearExpiresAt()
		}
	}

	// IP 限制字段
	if fields.IPRules {
		if len(key.IPWhitelist) > 0 {
			builder.SetIPWhitelist(key.IPWhitelist)
		} else {
			builder.ClearIPWhitelist()
		}
		if len(key.IPBlacklist) > 0 {
			builder.SetIPBlacklist(key.IPBlacklist)
		} else {
			builder.ClearIPBlacklist()
		}
	}

	affected, err := builder.Save(ctx)
	if err != nil {
		return apiKeyStageError(apiKeyWriteStageKey, err)
	}
	if affected == 0 {
		// 更新影响行数为 0，说明记录不存在或已被软删除。
		return service.ErrAPIKeyNotFound
	}

	if fields.RouteGroups {
		if err := r.replaceRouteGroups(ctx, client, &service.APIKey{ID: key.ID, RouteGroupIDs: routeGroupIDs}); err != nil {
			return apiKeyStageError(apiKeyWriteStageRoutes, err)
		}
	}
	return nil
}

// translateAPIKeyUpdateError distinguishes a missing group (foreign key on
// group_id or on route rows) from an internal write conflict, so the API can
// return 404/409 instead of a generic 500.
func translateAPIKeyUpdateError(err error, groupBound bool) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, service.ErrAPIKeyNotFound) {
		return err
	}
	stage, ok := apiKeyWriteStageOf(err)
	if !ok {
		return err
	}
	if isGroupForeignKeyViolation(err, stage == apiKeyWriteStageRoutes || groupBound) {
		return service.ErrGroupNotFound.WithCause(err)
	}
	if stage == apiKeyWriteStageRoutes && isUniqueConstraintViolation(err) {
		return service.ErrAPIKeyRouteConflict.WithCause(err)
	}
	return err
}

func (r *apiKeyRepository) Delete(ctx context.Context, id int64) error {
	// 存在唯一键约束 生成tombstone key 用来释放原key，长度远小于 128，满足 schema 限制
	tombstoneKey := fmt.Sprintf("__deleted__%d__%d", id, time.Now().UnixNano())
	// 显式软删除：避免依赖 Hook 行为，确保 deleted_at 一定被设置。
	affected, err := r.client.APIKey.Update().
		Where(apikey.IDEQ(id), apikey.DeletedAtIsNil()).
		SetKey(tombstoneKey).
		SetDeletedAt(time.Now()).
		Save(ctx)
	if err != nil {
		if dbent.IsNotFound(err) {
			return service.ErrAPIKeyNotFound
		}
		return err
	}
	if affected == 0 {
		exists, err := r.client.APIKey.Query().
			Where(apikey.IDEQ(id)).
			Exist(mixins.SkipSoftDelete(ctx))
		if err != nil {
			return err
		}
		if exists {
			return nil
		}
		return service.ErrAPIKeyNotFound
	}
	return nil
}

// DeleteWithAudit keeps the legacy method name for rolling-upgrade compatibility.
// It atomically tombstones and soft-deletes the key without retaining credential
// material. Tombstoning releases the unique key value for safe reuse.
func (r *apiKeyRepository) DeleteWithAudit(ctx context.Context, id int64) error {
	tombstoneKey := fmt.Sprintf("__deleted__%d__%d", id, time.Now().UnixNano())

	if existingTx := dbent.TxFromContext(ctx); existingTx != nil {
		return r.deleteWithTombstone(ctx, existingTx.Client(), id, tombstoneKey)
	}

	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return err
	}
	exec := r.client
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		exec = tx.Client()
	}

	if err := r.deleteWithTombstone(ctx, exec, id, tombstoneKey); err != nil {
		return err
	}

	if tx != nil {
		return tx.Commit()
	}
	return nil
}

func (r *apiKeyRepository) deleteWithTombstone(ctx context.Context, exec *dbent.Client, id int64, tombstoneKey string) error {
	res, err := exec.ExecContext(ctx, `
		UPDATE api_keys
		SET key = $1, deleted_at = NOW(), updated_at = NOW()
		WHERE id = $2 AND deleted_at IS NULL`, tombstoneKey, id)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		// 并发/重复删除:记录已存在(已软删)则幂等返回 nil(defer 回滚空事务),否则 NotFound。
		exists, existErr := r.client.APIKey.Query().
			Where(apikey.IDEQ(id)).
			Exist(mixins.SkipSoftDelete(ctx))
		if existErr != nil {
			return existErr
		}
		if exists {
			return nil
		}
		return service.ErrAPIKeyNotFound
	}
	return nil
}

func (r *apiKeyRepository) apiKeyListByUserIDQuery(userID int64, filters service.APIKeyListFilters) *dbent.APIKeyQuery {
	q := r.activeQuery().Where(apikey.UserIDEQ(userID))

	if filters.Search != "" {
		q = q.Where(apikey.Or(
			apikey.NameContainsFold(filters.Search),
			apikey.KeyContainsFold(filters.Search),
		))
	}
	if filters.Status != "" {
		q = q.Where(apikey.StatusEQ(filters.Status))
	}
	if filters.GroupID != nil {
		if *filters.GroupID == 0 {
			q = q.Where(apikey.GroupIDIsNil())
		} else {
			q = q.Where(apikey.GroupIDEQ(*filters.GroupID))
		}
	}

	return q
}

func (r *apiKeyRepository) ListByUserID(ctx context.Context, userID int64, params pagination.PaginationParams, filters service.APIKeyListFilters) ([]service.APIKey, *pagination.PaginationResult, error) {
	q := r.apiKeyListByUserIDQuery(userID, filters)

	total, err := q.Count(ctx)
	if err != nil {
		return nil, nil, err
	}

	keysQuery := q.
		WithGroup().
		WithRouteGroups().
		Offset(params.Offset()).
		Limit(params.Limit())
	for _, order := range apiKeyListOrder(params) {
		keysQuery = keysQuery.Order(order)
	}

	keys, err := keysQuery.All(ctx)
	if err != nil {
		return nil, nil, err
	}

	outKeys := make([]service.APIKey, 0, len(keys))
	for i := range keys {
		outKeys = append(outKeys, *apiKeyEntityToService(keys[i]))
	}
	if err := r.attachLastUsedIPs(ctx, outKeys); err != nil {
		return nil, nil, err
	}

	return outKeys, paginationResultFromTotal(int64(total), params), nil
}

func (r *apiKeyRepository) ListAllByUserID(ctx context.Context, userID int64, filters service.APIKeyListFilters) ([]service.APIKey, error) {
	keys, err := r.apiKeyListByUserIDQuery(userID, filters).
		WithGroup().
		WithRouteGroups().
		Order(dbent.Asc(apikey.FieldID)).
		All(ctx)
	if err != nil {
		return nil, err
	}

	outKeys := make([]service.APIKey, 0, len(keys))
	for i := range keys {
		outKeys = append(outKeys, *apiKeyEntityToService(keys[i]))
	}
	if err := r.attachLastUsedIPs(ctx, outKeys); err != nil {
		return nil, err
	}
	return outKeys, nil
}

func (r *apiKeyRepository) attachLastUsedIPs(ctx context.Context, keys []service.APIKey) error {
	if len(keys) == 0 || r.sql == nil {
		return nil
	}

	apiKeyIDs := make([]int64, 0, len(keys))
	for i := range keys {
		apiKeyIDs = append(apiKeyIDs, keys[i].ID)
	}

	lastUsedIPs, err := r.latestUsageLogIPs(ctx, apiKeyIDs)
	if err != nil {
		return err
	}
	for i := range keys {
		if ip, ok := lastUsedIPs[keys[i].ID]; ok {
			keys[i].LastUsedIP = &ip
		}
	}
	return nil
}

func (r *apiKeyRepository) latestUsageLogIPs(ctx context.Context, apiKeyIDs []int64) (result map[int64]string, err error) {
	if len(apiKeyIDs) == 0 || r.sql == nil {
		return map[int64]string{}, nil
	}

	query, args := latestUsageLogIPsQuery(apiKeyIDs, r.client.Driver().Dialect())
	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	}()

	out := make(map[int64]string, len(apiKeyIDs))
	for rows.Next() {
		var apiKeyID int64
		var ipAddress string
		if err := rows.Scan(&apiKeyID, &ipAddress); err != nil {
			return nil, err
		}
		out[apiKeyID] = ipAddress
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func latestUsageLogIPsQuery(apiKeyIDs []int64, dialectName string) (string, []any) {
	if dialectName == dialect.Postgres {
		// Keep each key lookup bounded to one ordered index probe instead of ranking its full history.
		return `
		SELECT requested.api_key_id, latest.ip_address
		FROM unnest($1::bigint[]) AS requested(api_key_id)
		CROSS JOIN LATERAL (
			SELECT ul.ip_address
			FROM usage_logs AS ul
			WHERE ul.api_key_id = requested.api_key_id
				AND ul.ip_address IS NOT NULL
				AND ul.ip_address <> ''
			ORDER BY ul.created_at DESC, ul.id DESC
			LIMIT 1
		) AS latest`, []any{pq.Array(apiKeyIDs)}
	}

	placeholders := make([]string, len(apiKeyIDs))
	args := make([]any, len(apiKeyIDs))
	for i, id := range apiKeyIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	return fmt.Sprintf(`
		SELECT api_key_id, ip_address
		FROM (
			SELECT api_key_id, ip_address,
				ROW_NUMBER() OVER (PARTITION BY api_key_id ORDER BY created_at DESC, id DESC) AS rn
			FROM usage_logs
			WHERE api_key_id IN (%s)
				AND ip_address IS NOT NULL
				AND ip_address <> ''
		) ranked
		WHERE rn = 1`, strings.Join(placeholders, ", ")), args
}

func (r *apiKeyRepository) VerifyOwnership(ctx context.Context, userID int64, apiKeyIDs []int64) ([]int64, error) {
	if len(apiKeyIDs) == 0 {
		return []int64{}, nil
	}

	ids, err := r.client.APIKey.Query().
		Where(apikey.UserIDEQ(userID), apikey.IDIn(apiKeyIDs...), apikey.DeletedAtIsNil()).
		IDs(ctx)
	if err != nil {
		return nil, err
	}
	return ids, nil
}

func (r *apiKeyRepository) CountByUserID(ctx context.Context, userID int64) (int64, error) {
	count, err := r.activeQuery().Where(apikey.UserIDEQ(userID)).Count(ctx)
	return int64(count), err
}

func (r *apiKeyRepository) ExistsByKey(ctx context.Context, key string) (bool, error) {
	count, err := r.activeQuery().Where(apikey.KeyEQ(key)).Count(ctx)
	return count > 0, err
}

func (r *apiKeyRepository) ListByGroupID(ctx context.Context, groupID int64, params pagination.PaginationParams) ([]service.APIKey, *pagination.PaginationResult, error) {
	q := r.activeQuery().Where(apikey.GroupIDEQ(groupID))

	total, err := q.Count(ctx)
	if err != nil {
		return nil, nil, err
	}

	keysQuery := q.
		WithUser().
		WithRouteGroups().
		Offset(params.Offset()).
		Limit(params.Limit())
	for _, order := range apiKeyListOrder(params) {
		keysQuery = keysQuery.Order(order)
	}

	keys, err := keysQuery.All(ctx)
	if err != nil {
		return nil, nil, err
	}

	outKeys := make([]service.APIKey, 0, len(keys))
	for i := range keys {
		outKeys = append(outKeys, *apiKeyEntityToService(keys[i]))
	}

	return outKeys, paginationResultFromTotal(int64(total), params), nil
}

func apiKeyListOrder(params pagination.PaginationParams) []func(*entsql.Selector) {
	sortBy := strings.ToLower(strings.TrimSpace(params.SortBy))
	sortOrder := params.NormalizedSortOrder(pagination.SortOrderDesc)

	if sortBy == "group" {
		// Sort before pagination, keeping ungrouped keys last in either direction.
		opts := []entsql.OrderTermOption{entsql.OrderNullsLast()}
		tieOrder := dbent.Asc(apikey.FieldID)
		if sortOrder == pagination.SortOrderDesc {
			opts = append(opts, entsql.OrderDesc())
			tieOrder = dbent.Desc(apikey.FieldID)
		}
		return []func(*entsql.Selector){apikey.ByGroupField(group.FieldName, opts...), tieOrder}
	}

	var field string
	switch sortBy {
	case "name":
		field = apikey.FieldName
	case "status":
		field = apikey.FieldStatus
	case "expires_at":
		field = apikey.FieldExpiresAt
	case "last_used_at":
		field = apikey.FieldLastUsedAt
	case "created_at":
		field = apikey.FieldCreatedAt
	case "id":
		field = apikey.FieldID
	default:
		field = apikey.FieldID
	}

	if sortOrder == pagination.SortOrderAsc {
		orders := []func(*entsql.Selector){dbent.Asc(field)}
		if field != apikey.FieldID {
			orders = append(orders, dbent.Asc(apikey.FieldID))
		}
		return orders
	}
	orders := []func(*entsql.Selector){dbent.Desc(field)}
	if field != apikey.FieldID {
		orders = append(orders, dbent.Desc(apikey.FieldID))
	}
	return orders
}

// SearchAPIKeys searches API keys by user ID and/or keyword (name)
func (r *apiKeyRepository) SearchAPIKeys(ctx context.Context, userID int64, keyword string, limit int) ([]service.APIKey, error) {
	q := r.activeQuery()
	if userID > 0 {
		q = q.Where(apikey.UserIDEQ(userID))
	}

	if keyword != "" {
		q = q.Where(apikey.NameContainsFold(keyword))
	}

	keys, err := q.WithRouteGroups().Limit(limit).Order(dbent.Desc(apikey.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}

	outKeys := make([]service.APIKey, 0, len(keys))
	for i := range keys {
		outKeys = append(outKeys, *apiKeyEntityToService(keys[i]))
	}
	return outKeys, nil
}

// ListAPIKeyIDsByGroupID returns IDs of active keys that reference groupID as
// their primary group or as a smart-routing candidate.
func (r *apiKeyRepository) ListAPIKeyIDsByGroupID(ctx context.Context, groupID int64) ([]int64, error) {
	if groupID <= 0 {
		return nil, nil
	}
	return r.client.APIKey.Query().
		Where(
			apikey.DeletedAtIsNil(),
			apikey.Or(
				apikey.GroupIDEQ(groupID),
				apikey.HasRouteGroupsWith(apikeyroutegroup.GroupIDEQ(groupID)),
			),
		).
		IDs(ctx)
}

// ClearGroupIDByGroupID removes groupID from API keys and their smart-routing
// route lists. When a smart-routing key loses its primary group, the next
// remaining route is promoted; when at most one route remains, smart routing is
// disabled and the key keeps the remaining primary group.
func (r *apiKeyRepository) ClearGroupIDByGroupID(ctx context.Context, groupID int64) (int64, error) {
	client := clientFromContext(ctx, r.client)
	keys, err := client.APIKey.Query().
		Where(
			apikey.DeletedAtIsNil(),
			apikey.Or(
				apikey.GroupIDEQ(groupID),
				apikey.HasRouteGroupsWith(apikeyroutegroup.GroupIDEQ(groupID)),
			),
		).
		WithRouteGroups().
		All(ctx)
	if err != nil {
		return 0, err
	}
	var cleared int64
	for _, entity := range keys {
		rows := make([]*dbent.APIKeyRouteGroup, 0, len(entity.Edges.RouteGroups))
		for _, row := range entity.Edges.RouteGroups {
			if row != nil {
				rows = append(rows, row)
			}
		}
		sort.SliceStable(rows, func(i, j int) bool {
			if rows[i].Priority == rows[j].Priority {
				return rows[i].GroupID < rows[j].GroupID
			}
			return rows[i].Priority < rows[j].Priority
		})
		seen := make(map[int64]struct{}, len(rows))
		remaining := make([]int64, 0, len(rows))
		routeChanged := false
		for _, row := range rows {
			gid := row.GroupID
			if gid == groupID {
				routeChanged = true
				continue
			}
			if _, ok := seen[gid]; ok {
				routeChanged = true
				continue
			}
			seen[gid] = struct{}{}
			remaining = append(remaining, gid)
		}
		originalPrimary := entity.GroupID
		var primary *int64
		if originalPrimary != nil {
			v := *originalPrimary
			primary = &v
		}
		if primary != nil && *primary == groupID {
			primary = nil
			if len(remaining) > 0 {
				v := remaining[0]
				primary = &v
			}
		}
		smart := entity.SmartRoutingEnabled && len(remaining) > 1
		if !smart && primary == nil && len(remaining) > 0 {
			v := remaining[0]
			primary = &v
		}
		var persistRoutes []int64
		if smart {
			persistRoutes = remaining
		}
		builder := client.APIKey.UpdateOneID(entity.ID).SetSmartRoutingEnabled(smart)
		if primary != nil {
			builder.SetGroupID(*primary)
		} else {
			builder.ClearGroupID()
		}
		if err := builder.Exec(ctx); err != nil {
			return cleared, err
		}
		if routeChanged || len(entity.Edges.RouteGroups) > 0 {
			if err := r.replaceRouteGroups(ctx, client, &service.APIKey{ID: entity.ID, RouteGroupIDs: persistRoutes}); err != nil {
				return cleared, err
			}
		}
		if originalPrimary != nil && *originalPrimary == groupID && primary == nil {
			cleared++
		}
	}
	return cleared, nil
}

// UpdateGroupIDByUserAndGroup 将用户下绑定 oldGroupID 的所有 Key 迁移到 newGroupID，
// 并同步智能路由候选表中的 oldGroupID（去重、保持原有优先级顺序）。
func (r *apiKeyRepository) UpdateGroupIDByUserAndGroup(ctx context.Context, userID, oldGroupID, newGroupID int64) (int64, error) {
	client := clientFromContext(ctx, r.client)
	n, err := client.APIKey.Update().
		Where(apikey.UserIDEQ(userID), apikey.GroupIDEQ(oldGroupID), apikey.DeletedAtIsNil()).
		SetGroupID(newGroupID).
		Save(ctx)
	if err != nil {
		return int64(n), err
	}
	if oldGroupID == newGroupID {
		return int64(n), nil
	}
	keys, err := client.APIKey.Query().
		Where(
			apikey.UserIDEQ(userID),
			apikey.DeletedAtIsNil(),
			apikey.HasRouteGroupsWith(apikeyroutegroup.GroupIDEQ(oldGroupID)),
		).
		WithRouteGroups().
		All(ctx)
	if err != nil {
		return int64(n), err
	}
	for _, entity := range keys {
		rows := make([]*dbent.APIKeyRouteGroup, 0, len(entity.Edges.RouteGroups))
		for _, row := range entity.Edges.RouteGroups {
			if row != nil {
				rows = append(rows, row)
			}
		}
		sort.SliceStable(rows, func(i, j int) bool {
			if rows[i].Priority == rows[j].Priority {
				return rows[i].GroupID < rows[j].GroupID
			}
			return rows[i].Priority < rows[j].Priority
		})
		seen := make(map[int64]struct{}, len(rows))
		routeIDs := make([]int64, 0, len(rows))
		for _, row := range rows {
			gid := row.GroupID
			if gid == oldGroupID {
				gid = newGroupID
			}
			if _, ok := seen[gid]; ok {
				continue
			}
			seen[gid] = struct{}{}
			routeIDs = append(routeIDs, gid)
		}
		update := client.APIKey.UpdateOneID(entity.ID)
		needsUpdate := false
		// 候选分组不足两个时智能路由已无意义，关闭开关，与 ClearGroupIDByGroupID 一致。
		if len(routeIDs) <= 1 && entity.SmartRoutingEnabled {
			update.SetSmartRoutingEnabled(false)
			needsUpdate = true
		}
		// 主分组需与候选列表首项一致；列表为空时保留批量更新后的 group_id。
		if len(routeIDs) > 0 && (entity.GroupID == nil || *entity.GroupID != routeIDs[0]) {
			update.SetGroupID(routeIDs[0])
			needsUpdate = true
		}
		if needsUpdate {
			if err := update.Exec(ctx); err != nil {
				return int64(n), err
			}
		}
		if err := r.replaceRouteGroups(ctx, client, &service.APIKey{ID: entity.ID, RouteGroupIDs: routeIDs}); err != nil {
			return int64(n), err
		}
	}
	return int64(n), nil
}

// CountByGroupID 获取分组的 API Key 数量
func (r *apiKeyRepository) CountByGroupID(ctx context.Context, groupID int64) (int64, error) {
	count, err := r.activeQuery().Where(apikey.GroupIDEQ(groupID)).Count(ctx)
	return int64(count), err
}

func (r *apiKeyRepository) ListKeysByUserID(ctx context.Context, userID int64) ([]string, error) {
	keys, err := r.activeQuery().
		Where(apikey.UserIDEQ(userID)).
		Select(apikey.FieldKey).
		Strings(ctx)
	if err != nil {
		return nil, err
	}
	return keys, nil
}

func (r *apiKeyRepository) ListKeysByGroupID(ctx context.Context, groupID int64) ([]string, error) {
	keys, err := r.activeQuery().
		Where(apikey.Or(
			apikey.GroupIDEQ(groupID),
			apikey.HasRouteGroupsWith(apikeyroutegroup.GroupIDEQ(groupID)),
		)).
		Select(apikey.FieldKey).
		Strings(ctx)
	if err != nil {
		return nil, err
	}
	return keys, nil
}

// IncrementQuotaUsed 使用 Ent 原子递增 quota_used 字段并返回新值
func (r *apiKeyRepository) IncrementQuotaUsed(ctx context.Context, id int64, amount float64) (float64, error) {
	updated, err := r.client.APIKey.UpdateOneID(id).
		Where(apikey.DeletedAtIsNil()).
		AddQuotaUsed(amount).
		Save(ctx)
	if err != nil {
		if dbent.IsNotFound(err) {
			return 0, service.ErrAPIKeyNotFound
		}
		return 0, err
	}
	return updated.QuotaUsed, nil
}

// IncrementQuotaUsedAndGetState atomically increments quota_used, conditionally marks the key
// as quota_exhausted, and returns the latest quota state in one round trip.
func (r *apiKeyRepository) IncrementQuotaUsedAndGetState(ctx context.Context, id int64, amount float64) (*service.APIKeyQuotaUsageState, error) {
	query := `
		UPDATE api_keys
		SET
			quota_used = quota_used + $1,
			status = CASE
				WHEN quota > 0 AND quota_used + $1 >= quota THEN $2
				ELSE status
			END,
			updated_at = NOW()
		WHERE id = $3 AND deleted_at IS NULL
		RETURNING quota_used, quota, key, status
	`

	state := &service.APIKeyQuotaUsageState{}
	if err := scanSingleRow(ctx, r.sql, query, []any{amount, service.StatusAPIKeyQuotaExhausted, id}, &state.QuotaUsed, &state.Quota, &state.Key, &state.Status); err != nil {
		if err == sql.ErrNoRows {
			return nil, service.ErrAPIKeyNotFound
		}
		return nil, err
	}
	return state, nil
}

func (r *apiKeyRepository) UpdateLastUsed(ctx context.Context, id int64, usedAt time.Time) error {
	affected, err := r.client.APIKey.Update().
		Where(apikey.IDEQ(id), apikey.DeletedAtIsNil()).
		SetLastUsedAt(usedAt).
		SetUpdatedAt(usedAt).
		Save(ctx)
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrAPIKeyNotFound
	}
	return nil
}

// IncrementRateLimitUsage atomically increments all rate limit usage counters and initializes
// window start times via COALESCE if not already set.
func (r *apiKeyRepository) IncrementRateLimitUsage(ctx context.Context, id int64, cost float64) error {
	_, err := r.sql.ExecContext(ctx, `
		UPDATE api_keys SET
			usage_5h = CASE WHEN window_5h_start IS NOT NULL AND window_5h_start + INTERVAL '5 hours' <= NOW() THEN $1 ELSE usage_5h + $1 END,
			usage_1d = CASE WHEN window_1d_start IS NOT NULL AND window_1d_start + INTERVAL '24 hours' <= NOW() THEN $1 ELSE usage_1d + $1 END,
			usage_7d = CASE WHEN window_7d_start IS NOT NULL AND window_7d_start + INTERVAL '7 days' <= NOW() THEN $1 ELSE usage_7d + $1 END,
			window_5h_start = CASE WHEN window_5h_start IS NULL OR window_5h_start + INTERVAL '5 hours' <= NOW() THEN NOW() ELSE window_5h_start END,
			window_1d_start = CASE WHEN window_1d_start IS NULL OR window_1d_start + INTERVAL '24 hours' <= NOW() THEN date_trunc('day', NOW()) ELSE window_1d_start END,
			window_7d_start = CASE WHEN window_7d_start IS NULL OR window_7d_start + INTERVAL '7 days' <= NOW() THEN date_trunc('day', NOW()) ELSE window_7d_start END,
			updated_at = NOW()
		WHERE id = $2 AND deleted_at IS NULL`,
		cost, id)
	return err
}

// ResetRateLimitWindows resets expired rate limit windows atomically.
func (r *apiKeyRepository) ResetRateLimitWindows(ctx context.Context, id int64) error {
	_, err := r.sql.ExecContext(ctx, `
		UPDATE api_keys SET
			usage_5h = CASE WHEN window_5h_start IS NOT NULL AND window_5h_start + INTERVAL '5 hours' <= NOW() THEN 0 ELSE usage_5h END,
			window_5h_start = CASE WHEN window_5h_start IS NOT NULL AND window_5h_start + INTERVAL '5 hours' <= NOW() THEN NOW() ELSE window_5h_start END,
			usage_1d = CASE WHEN window_1d_start IS NOT NULL AND window_1d_start + INTERVAL '24 hours' <= NOW() THEN 0 ELSE usage_1d END,
			window_1d_start = CASE WHEN window_1d_start IS NOT NULL AND window_1d_start + INTERVAL '24 hours' <= NOW() THEN date_trunc('day', NOW()) ELSE window_1d_start END,
			usage_7d = CASE WHEN window_7d_start IS NOT NULL AND window_7d_start + INTERVAL '7 days' <= NOW() THEN 0 ELSE usage_7d END,
			window_7d_start = CASE WHEN window_7d_start IS NOT NULL AND window_7d_start + INTERVAL '7 days' <= NOW() THEN date_trunc('day', NOW()) ELSE window_7d_start END,
			updated_at = NOW()
		WHERE id = $1 AND deleted_at IS NULL`,
		id)
	return err
}

// GetRateLimitData returns the current rate limit usage and window start times for an API key.
func (r *apiKeyRepository) GetRateLimitData(ctx context.Context, id int64) (result *service.APIKeyRateLimitData, err error) {
	rows, err := r.sql.QueryContext(ctx, `
		SELECT quota_used, usage_5h, usage_1d, usage_7d, window_5h_start, window_1d_start, window_7d_start
		FROM api_keys
		WHERE id = $1 AND deleted_at IS NULL`,
		id)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	}()
	if !rows.Next() {
		return nil, service.ErrAPIKeyNotFound
	}
	data := &service.APIKeyRateLimitData{}
	if err := rows.Scan(&data.QuotaUsed, &data.Usage5h, &data.Usage1d, &data.Usage7d, &data.Window5hStart, &data.Window1dStart, &data.Window7dStart); err != nil {
		return nil, err
	}
	return data, rows.Err()
}

func apiKeyEntityToService(m *dbent.APIKey) *service.APIKey {
	if m == nil {
		return nil
	}
	out := &service.APIKey{
		ID:                  m.ID,
		UserID:              m.UserID,
		Key:                 m.Key,
		Name:                m.Name,
		Status:              m.Status,
		IPWhitelist:         m.IPWhitelist,
		IPBlacklist:         m.IPBlacklist,
		LastUsedAt:          m.LastUsedAt,
		CreatedAt:           m.CreatedAt,
		UpdatedAt:           m.UpdatedAt,
		GroupID:             m.GroupID,
		SmartRoutingEnabled: m.SmartRoutingEnabled,
		Quota:               m.Quota,
		QuotaUsed:           m.QuotaUsed,
		ExpiresAt:           m.ExpiresAt,
		RateLimit5h:         m.RateLimit5h,
		RateLimit1d:         m.RateLimit1d,
		RateLimit7d:         m.RateLimit7d,
		Usage5h:             m.Usage5h,
		Usage1d:             m.Usage1d,
		Usage7d:             m.Usage7d,
		Window5hStart:       m.Window5hStart,
		Window1dStart:       m.Window1dStart,
		Window7dStart:       m.Window7dStart,
	}
	if m.Edges.User != nil {
		out.User = userEntityToService(m.Edges.User)
		if allowed := m.Edges.User.Edges.AllowedGroups; len(allowed) > 0 {
			out.User.AllowedGroups = make([]int64, 0, len(allowed))
			for _, g := range allowed {
				if g != nil {
					out.User.AllowedGroups = append(out.User.AllowedGroups, g.ID)
				}
			}
		}
	}
	if len(m.Edges.RouteGroups) > 0 {
		routeGroups := append([]*dbent.APIKeyRouteGroup(nil), m.Edges.RouteGroups...)
		sort.SliceStable(routeGroups, func(i, j int) bool {
			if routeGroups[i].Priority == routeGroups[j].Priority {
				return routeGroups[i].GroupID < routeGroups[j].GroupID
			}
			return routeGroups[i].Priority < routeGroups[j].Priority
		})
		out.RouteGroupIDs = make([]int64, 0, len(routeGroups))
		for _, routeGroup := range routeGroups {
			if routeGroup != nil {
				out.RouteGroupIDs = append(out.RouteGroupIDs, routeGroup.GroupID)
			}
		}
	}
	if m.Edges.Group != nil {
		out.Group = groupEntityToService(m.Edges.Group)
	}
	return out
}

func userEntityToService(u *dbent.User) *service.User {
	if u == nil {
		return nil
	}
	out := &service.User{
		ID:                         u.ID,
		Email:                      u.Email,
		Username:                   u.Username,
		Notes:                      u.Notes,
		PasswordHash:               u.PasswordHash,
		Role:                       u.Role,
		Balance:                    u.Balance,
		FrozenBalance:              u.FrozenBalance,
		Concurrency:                u.Concurrency,
		Status:                     u.Status,
		SignupSource:               u.SignupSource,
		LastLoginAt:                u.LastLoginAt,
		LastActiveAt:               u.LastActiveAt,
		TotpSecretEncrypted:        u.TotpSecretEncrypted,
		TotpEnabled:                u.TotpEnabled,
		TotpEnabledAt:              u.TotpEnabledAt,
		BalanceNotifyEnabled:       u.BalanceNotifyEnabled,
		RestrictPublicGroups:       u.RestrictPublicGroups,
		BalanceNotifyThresholdType: u.BalanceNotifyThresholdType,
		BalanceNotifyThreshold:     u.BalanceNotifyThreshold,
		TotalRecharged:             u.TotalRecharged,
		RPMLimit:                   u.RpmLimit,
		CreatedAt:                  u.CreatedAt,
		UpdatedAt:                  u.UpdatedAt,
		DeletedAt:                  u.DeletedAt,
	}
	// Parse extra emails JSON (supports both old []string and new []NotifyEmailEntry format)
	if u.BalanceNotifyExtraEmails != "" && u.BalanceNotifyExtraEmails != "[]" {
		out.BalanceNotifyExtraEmails = service.ParseNotifyEmails(u.BalanceNotifyExtraEmails)
	}
	return out
}

func groupEntityToService(g *dbent.Group) *service.Group {
	if g == nil {
		return nil
	}
	var modelPricing []service.ChannelModelPricing
	if len(g.ModelPricing) > 0 {
		if err := json.Unmarshal(g.ModelPricing, &modelPricing); err != nil {
			slog.Warn("group model_pricing unmarshal failed; falling back to channel/builtin pricing",
				"group_id", g.ID, "error", err)
			modelPricing = nil
		}
	}
	return &service.Group{
		ID:                              g.ID,
		Name:                            g.Name,
		Description:                     derefString(g.Description),
		I18n:                            g.I18n,
		Platform:                        g.Platform,
		RateMultiplier:                  g.RateMultiplier,
		IsExclusive:                     g.IsExclusive,
		Status:                          g.Status,
		Hydrated:                        true,
		DuplicateOperationID:            derefString(g.DuplicateOperationID),
		SubscriptionType:                g.SubscriptionType,
		DailyLimitUSD:                   g.DailyLimitUsd,
		WeeklyLimitUSD:                  g.WeeklyLimitUsd,
		MonthlyLimitUSD:                 g.MonthlyLimitUsd,
		AllowImageGeneration:            g.AllowImageGeneration,
		AllowBatchImageGeneration:       g.AllowBatchImageGeneration,
		ImageCountBilling:               g.ImageCountBilling,
		ImageRateIndependent:            g.ImageRateIndependent,
		ImageRateMultiplier:             g.ImageRateMultiplier,
		ImagePrice1K:                    g.ImagePrice1k,
		ImagePrice2K:                    g.ImagePrice2k,
		ImagePrice4K:                    g.ImagePrice4k,
		ImagePrice8K:                    g.ImagePrice8k,
		BatchImageDiscountMultiplier:    g.BatchImageDiscountMultiplier,
		BatchImageHoldMultiplier:        g.BatchImageHoldMultiplier,
		VideoRateIndependent:            g.VideoRateIndependent,
		VideoRateMultiplier:             g.VideoRateMultiplier,
		VideoPrice480P:                  g.VideoPrice480p,
		VideoPrice720P:                  g.VideoPrice720p,
		VideoPrice1080P:                 g.VideoPrice1080p,
		VideoModelPrices:                service.NormalizeVideoModelPrices(g.VideoModelPrices),
		WebSearchPricePerCall:           g.WebSearchPricePerCall,
		SearchPricePer1k:                g.SearchPricePer1k,
		AudioRealtimePricePerMin:        g.AudioRealtimePricePerMin,
		AudioTTSPricePerMillionChars:    g.AudioTtsPricePerMillionChars,
		AudioSTTPricePerHour:            g.AudioSttPricePerHour,
		LongContextPricingEnabled:       g.LongContextPricingEnabled,
		ModelPricing:                    modelPricing,
		DefaultValidityDays:             g.DefaultValidityDays,
		ClaudeCodeOnly:                  g.ClaudeCodeOnly,
		FallbackGroupID:                 g.FallbackGroupID,
		FallbackGroupIDOnInvalidRequest: g.FallbackGroupIDOnInvalidRequest,
		ModelRouting:                    g.ModelRouting,
		ModelRoutingEnabled:             g.ModelRoutingEnabled,
		MCPXMLInject:                    g.McpXMLInject,
		SupportedModelScopes:            g.SupportedModelScopes,
		SortOrder:                       g.SortOrder,
		AllowMessagesDispatch:           g.AllowMessagesDispatch,
		AllowLive:                       g.AllowLive,
		ForceOpenAIFast:                 g.ForceOpenaiFast,
		ForceOpenAIUltrafast:            g.ForceOpenaiUltrafast,
		FreeOpenAIFast:                  g.FreeOpenaiFast,
		RequireOAuthOnly:                g.RequireOauthOnly,
		RequirePrivacySet:               g.RequirePrivacySet,
		DefaultMappedModel:              g.DefaultMappedModel,
		MessagesDispatchModelConfig:     g.MessagesDispatchModelConfig,
		ModelAllowlist:                  service.GroupModelAllowlistFromDomain(g.ModelAllowlist),
		CodexModelsManifestConfig:       g.CodexModelsManifestConfig,
		RPMLimit:                        g.RpmLimit,
		MaxReasoningEffort:              g.MaxReasoningEffort,
		MaxReasoningEffortOverLimit:     g.MaxReasoningEffortOverLimit,
		ReasoningEffortMappings:         g.ReasoningEffortMappings,
		PeakRateEnabled:                 g.PeakRateEnabled,
		PeakStart:                       g.PeakStart,
		PeakEnd:                         g.PeakEnd,
		PeakRateMultiplier:              g.PeakRateMultiplier,
		ProfitControlEnabled:            g.ProfitControlEnabled,
		ProfitMinMargin:                 g.ProfitMinMargin,
		ProfitSafetyBuffer:              g.ProfitSafetyBuffer,
		CreatedAt:                       g.CreatedAt,
		UpdatedAt:                       g.UpdatedAt,
	}
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
