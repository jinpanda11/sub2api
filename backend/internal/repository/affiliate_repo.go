package repository

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/user"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

const (
	affiliateCodeLength      = 12
	affiliateCodeMaxAttempts = 12
	// affiliateBindLockKey 用于串行化邀请绑定防环检查的 PostgreSQL advisory lock 键。
	affiliateBindLockKey int64 = 0x616666696c696174
)

var affiliateCodeCharset = []byte("ABCDEFGHJKLMNPQRSTUVWXYZ23456789")

const affiliateUserOverviewSQL = `
SELECT ua.user_id,
       COALESCE(u.email, ''),
       COALESCE(u.username, ''),
       ua.aff_code,
       COALESCE(ua.aff_rebate_rate_percent, 0)::double precision,
       (ua.aff_rebate_rate_percent IS NOT NULL) AS has_custom_rate,
       ua.aff_count,
       COALESCE(l2.level2_invited_count, 0),
       COALESCE(rebated.rebated_invitee_count, 0),
       GREATEST(net_quota.quota, 0)::double precision,
       GREATEST(-net_quota.quota, 0)::double precision,
       ua.aff_history_quota::double precision,
       ua.aff_clawed_back_quota::double precision
FROM user_affiliates ua
JOIN users u ON u.id = ua.user_id
LEFT JOIN (
    SELECT user_id, COUNT(DISTINCT source_user_id)::integer AS rebated_invitee_count
    FROM (
        SELECT user_id, source_user_id
        FROM user_affiliate_ledger
        WHERE action IN ('accrue', 'clawback') AND source_user_id IS NOT NULL
        GROUP BY user_id, source_user_id
        HAVING SUM(amount) > 0
    ) positive_sources
    GROUP BY user_id
) rebated ON rebated.user_id = ua.user_id
LEFT JOIN (
    SELECT user_id, COALESCE(SUM(amount), 0)::double precision AS matured_frozen_quota
    FROM user_affiliate_ledger
    WHERE action IN ('accrue', 'clawback') AND frozen_until IS NOT NULL AND frozen_until <= NOW()
    GROUP BY user_id
) matured ON matured.user_id = ua.user_id
LEFT JOIN (
    SELECT mid.inviter_id AS user_id, COUNT(*)::integer AS level2_invited_count
    FROM user_affiliates mid
    JOIN user_affiliates c ON c.inviter_id = mid.user_id
    WHERE mid.inviter_id IS NOT NULL AND c.user_id <> mid.inviter_id
    GROUP BY mid.inviter_id
) l2 ON l2.user_id = ua.user_id
CROSS JOIN LATERAL (
    SELECT (ua.aff_quota + COALESCE(matured.matured_frozen_quota, 0)) AS quota
) net_quota
WHERE ua.user_id = $1
LIMIT 1`

type affiliateQueryExecer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

type affiliateRepository struct {
	client *dbent.Client
}

func NewAffiliateRepository(client *dbent.Client, _ *sql.DB) service.AffiliateRepository {
	return &affiliateRepository{client: client}
}

func (r *affiliateRepository) EnsureUserAffiliate(ctx context.Context, userID int64) (*service.AffiliateSummary, error) {
	if userID <= 0 {
		return nil, service.ErrUserNotFound
	}
	client := clientFromContext(ctx, r.client)
	return ensureUserAffiliateWithClient(ctx, client, userID)
}

func (r *affiliateRepository) GetAffiliateByCode(ctx context.Context, code string) (*service.AffiliateSummary, error) {
	client := clientFromContext(ctx, r.client)
	return queryAffiliateByCode(ctx, client, code)
}

func (r *affiliateRepository) BindInviter(ctx context.Context, userID, inviterID int64) (bool, error) {
	if userID <= 0 || inviterID <= 0 || userID == inviterID {
		return false, service.ErrAffiliateInviteCycle
	}
	var bound bool
	err := r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		if _, err := ensureUserAffiliateWithClient(txCtx, txClient, userID); err != nil {
			return err
		}
		if _, err := ensureUserAffiliateWithClient(txCtx, txClient, inviterID); err != nil {
			return err
		}

		// 串行化邀请绑定检查，避免两条并发绑定各自通过祖先检查后组合成长环。
		lockKeyRows, err := txClient.QueryContext(txCtx, `SELECT pg_advisory_xact_lock($1)`, affiliateBindLockKey)
		if err != nil {
			return fmt.Errorf("lock affiliate bind cycle check: %w", err)
		}
		if err := lockKeyRows.Err(); err != nil {
			_ = lockKeyRows.Close()
			return err
		}
		if err := lockKeyRows.Close(); err != nil {
			return err
		}

		// 邀请人必须为 active 且未软删（停用/删除的邀请人不能被新绑定）。
		inviterInactive, err := queryAffiliateBool(txCtx, txClient,
			`SELECT EXISTS(SELECT 1 FROM users WHERE id = $1 AND (deleted_at IS NOT NULL OR status <> 'active'))`,
			inviterID)
		if err != nil {
			return fmt.Errorf("query affiliate inviter status: %w", err)
		}
		if inviterInactive {
			bound = false
			return nil
		}

		// 按 user_id 顺序锁定双方档案，避免并发互绑同时通过防环检查。
		lockRows, err := txClient.QueryContext(txCtx, `
SELECT user_id
FROM user_affiliates
WHERE user_id IN ($1, $2)
ORDER BY user_id
FOR UPDATE`, userID, inviterID)
		if err != nil {
			return fmt.Errorf("lock affiliate bind rows: %w", err)
		}
		for lockRows.Next() {
		}
		if err := lockRows.Err(); err != nil {
			_ = lockRows.Close()
			return err
		}
		if err := lockRows.Close(); err != nil {
			return err
		}

		cycleRows, err := txClient.QueryContext(txCtx, `
WITH RECURSIVE ancestors AS (
    SELECT inviter_id AS ancestor_id
    FROM user_affiliates
    WHERE user_id = $1 AND inviter_id IS NOT NULL
    UNION
    SELECT ua.inviter_id
    FROM user_affiliates ua
    JOIN ancestors a ON ua.user_id = a.ancestor_id
    WHERE ua.inviter_id IS NOT NULL
)
SELECT EXISTS(SELECT 1 FROM ancestors WHERE ancestor_id = $2)`, inviterID, userID)
		if err != nil {
			return fmt.Errorf("check affiliate invite cycle: %w", err)
		}
		var hasCycle bool
		if cycleRows.Next() {
			if err := cycleRows.Scan(&hasCycle); err != nil {
				_ = cycleRows.Close()
				return err
			}
		}
		if err := cycleRows.Err(); err != nil {
			_ = cycleRows.Close()
			return err
		}
		if err := cycleRows.Close(); err != nil {
			return err
		}
		if hasCycle {
			return service.ErrAffiliateInviteCycle
		}

		res, err := txClient.ExecContext(txCtx,
			"UPDATE user_affiliates SET inviter_id = $1, updated_at = NOW() WHERE user_id = $2 AND inviter_id IS NULL",
			inviterID, userID,
		)
		if err != nil {
			return fmt.Errorf("bind inviter: %w", err)
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			bound = false
			return nil
		}

		if _, err = txClient.ExecContext(txCtx,
			"UPDATE user_affiliates SET aff_count = aff_count + 1, updated_at = NOW() WHERE user_id = $1",
			inviterID,
		); err != nil {
			return fmt.Errorf("increment inviter aff_count: %w", err)
		}
		bound = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return bound, nil
}

func (r *affiliateRepository) AccrueQuotas(ctx context.Context, entries []service.AffiliateAccrualEntry, adminLot *service.AffiliateAdminRechargeLot) ([]float64, error) {
	applied := make([]float64, len(entries))
	if len(entries) == 0 {
		return applied, nil
	}

	err := r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		if adminLot != nil && adminLot.AdjustmentID > 0 {
			// 同一 adjustmentID 的并发入账用 advisory lock 串行化，再检查批次是否已存在，
			// 避免两个事务同时通过 EXISTS 检查后双发返利。
			lockRows, err := txClient.QueryContext(txCtx, `SELECT pg_advisory_xact_lock($1)`, adminLot.AdjustmentID)
			if err != nil {
				return fmt.Errorf("lock affiliate admin lot: %w", err)
			}
			if err := lockRows.Err(); err != nil {
				_ = lockRows.Close()
				return err
			}
			if err := lockRows.Close(); err != nil {
				return err
			}
			exists, err := queryAffiliateBool(txCtx, txClient,
				`SELECT EXISTS(SELECT 1 FROM user_affiliate_admin_recharge_lots WHERE adjustment_id = $1)`,
				adminLot.AdjustmentID)
			if err != nil {
				return fmt.Errorf("check affiliate admin lot: %w", err)
			}
			if exists {
				return nil
			}
		}

		// 按 user_id 顺序锁定受益人的返利档案，保证单人上限检查与入账在同一事务内原子完成。
		inviterIDs := make([]int64, 0, len(entries))
		seen := make(map[int64]struct{}, len(entries))
		for _, entry := range entries {
			if entry.InviterID <= 0 {
				continue
			}
			if _, ok := seen[entry.InviterID]; ok {
				continue
			}
			seen[entry.InviterID] = struct{}{}
			inviterIDs = append(inviterIDs, entry.InviterID)
		}
		sort.Slice(inviterIDs, func(i, j int) bool { return inviterIDs[i] < inviterIDs[j] })
		if len(inviterIDs) > 0 {
			lockRows, err := txClient.QueryContext(txCtx, `
SELECT user_id
FROM user_affiliates
WHERE user_id = ANY($1)
ORDER BY user_id
FOR UPDATE`, pq.Array(inviterIDs))
			if err != nil {
				return fmt.Errorf("lock affiliate accrual beneficiaries: %w", err)
			}
			if err := lockRows.Err(); err != nil {
				_ = lockRows.Close()
				return err
			}
			if err := lockRows.Close(); err != nil {
				return err
			}
		}

		anyApplied := false
		for i, entry := range entries {
			if entry.Amount <= 0 || entry.InviterID <= 0 || entry.InviteeUserID <= 0 {
				continue
			}
			amount := entry.Amount
			if entry.PerInviteeCap > 0 {
				existing, err := queryAffiliateFloat(txCtx, txClient, `
SELECT COALESCE(SUM(amount), 0)::double precision
FROM user_affiliate_ledger
WHERE user_id = $1
  AND source_user_id = $2
  AND action IN ('accrue', 'clawback')`, entry.InviterID, entry.InviteeUserID)
				if err != nil {
					return fmt.Errorf("query affiliate net accrued for cap: %w", err)
				}
				if existing >= entry.PerInviteeCap {
					continue
				}
				if remaining := entry.PerInviteeCap - existing; amount > remaining {
					amount = affiliateRoundTo(remaining, 8)
				}
				if amount <= 0 {
					continue
				}
			}

			level := entry.RebateLevel
			if level != 2 {
				level = 1
			}
			sourceType := entry.SourceType
			if sourceType == "" {
				sourceType = service.AffiliateSourceLegacy
			}

			// 与追回侧对称：软删除或已停用（status<>'active'）的受益人不再入账
			// （否则账本净额与追回/绑定策略不一致）。
			inactive, err := queryAffiliateBool(txCtx, txClient,
				`SELECT EXISTS(SELECT 1 FROM users WHERE id = $1 AND (deleted_at IS NOT NULL OR status <> 'active'))`,
				entry.InviterID)
			if err != nil {
				return fmt.Errorf("query affiliate accrual beneficiary: %w", err)
			}
			if inactive {
				continue
			}

			// freezeHours > 0: add to frozen quota; == 0: add to available quota directly
			var updateSQL string
			if entry.FreezeHours > 0 {
				updateSQL = "UPDATE user_affiliates SET aff_frozen_quota = aff_frozen_quota + $1, aff_history_quota = aff_history_quota + $1, updated_at = NOW() WHERE user_id = $2"
			} else {
				updateSQL = "UPDATE user_affiliates SET aff_quota = aff_quota + $1, aff_history_quota = aff_history_quota + $1, updated_at = NOW() WHERE user_id = $2"
			}
			res, err := txClient.ExecContext(txCtx, updateSQL, amount, entry.InviterID)
			if err != nil {
				return err
			}
			affected, _ := res.RowsAffected()
			if affected == 0 {
				continue
			}

			if _, err := txClient.ExecContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id, action, amount, source_user_id, source_order_id,
    rebate_level, via_user_id, source_type, source_ref_id,
    frozen_until, created_at, updated_at
)
VALUES (
    $1, 'accrue', $2, $3, $4,
    $5, $6, $7, $8,
    CASE WHEN $9::int > 0 THEN NOW() + make_interval(hours => $9::int) ELSE NULL END,
    NOW(), NOW()
)`,
				entry.InviterID,
				amount,
				entry.InviteeUserID,
				nullableInt64Arg(entry.SourceOrderID),
				level,
				nullableInt64Arg(entry.ViaUserID),
				sourceType,
				nullableInt64Arg(entry.SourceRefID),
				entry.FreezeHours,
			); err != nil {
				return fmt.Errorf("insert affiliate accrue ledger: %w", err)
			}

			applied[i] = affiliateRoundTo(amount, 8)
			anyApplied = true
		}

		if adminLot != nil && anyApplied && adminLot.AdjustmentID > 0 && adminLot.Amount > 0 && adminLot.UserID > 0 {
			if _, err := txClient.ExecContext(txCtx, `
INSERT INTO user_affiliate_admin_recharge_lots (
    user_id, adjustment_id, amount, remaining_amount, created_at, updated_at
)
VALUES ($1, $2, $3, $3, NOW(), NOW())
ON CONFLICT (adjustment_id) DO NOTHING`,
				adminLot.UserID, adminLot.AdjustmentID, adminLot.Amount,
			); err != nil {
				return fmt.Errorf("insert affiliate admin recharge lot: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return applied, nil
}

func (r *affiliateRepository) GetAccruedRebateFromInvitee(ctx context.Context, inviterID, inviteeUserID int64) (float64, error) {
	client := clientFromContext(ctx, r.client)
	rows, err := client.QueryContext(ctx,
		`SELECT COALESCE(SUM(amount), 0)::double precision
		 FROM user_affiliate_ledger
		 WHERE user_id = $1 AND source_user_id = $2 AND action IN ('accrue', 'clawback')`,
		inviterID, inviteeUserID)
	if err != nil {
		return 0, fmt.Errorf("query accrued rebate from invitee: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var total float64
	if rows.Next() {
		if err := rows.Scan(&total); err != nil {
			return 0, err
		}
	}
	return total, rows.Close()
}

type affiliateClawbackSource struct {
	SourceType    string
	SourceOrderID *int64
	SourceRefID   *int64
	SourceUserID  *int64
	RebateLevel   int
	ViaUserID     *int64
}

func affiliateRoundTo(v float64, scale int) float64 {
	factor := math.Pow10(scale)
	return math.Round(v*factor) / factor
}

// applyClawback 在既有事务内对单个受益人执行一次返利追回：
// 先扣冻结返利，再扣可用返利（aff_quota 允许为负表示待抵扣欠款），不修改主余额。
// 返回实际扣回的金额；受益人不存在/已软删除时返回 0。
func (r *affiliateRepository) applyClawback(
	ctx context.Context,
	client *dbent.Client,
	beneficiaryID int64,
	amount float64,
	frozenEligible bool,
	frozenUntil sql.NullTime,
	source affiliateClawbackSource,
	eventKeyPrefix string,
) (float64, error) {
	if amount <= 0 || beneficiaryID <= 0 {
		return 0, nil
	}
	rows, err := client.QueryContext(ctx, `
SELECT aff_quota::double precision,
       aff_frozen_quota::double precision,
       aff_history_quota::double precision,
       aff_clawed_back_quota::double precision
FROM user_affiliates
WHERE user_id = $1
FOR UPDATE`, beneficiaryID)
	if err != nil {
		return 0, fmt.Errorf("lock beneficiary affiliate: %w", err)
	}
	var quota, frozenQuota, historyQuota, clawedBackQuota float64
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return 0, err
		}
		_ = rows.Close()
		return 0, nil
	}
	if err := rows.Scan(&quota, &frozenQuota, &historyQuota, &clawedBackQuota); err != nil {
		_ = rows.Close()
		return 0, err
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}

	// 跳过已软删/已停用的受益人（与入账侧 AccrueQuotas 的对称控制一致）。
	userRows, err := client.QueryContext(ctx, `SELECT deleted_at, balance::double precision, status FROM users WHERE id = $1`, beneficiaryID)
	if err != nil {
		return 0, fmt.Errorf("query beneficiary user: %w", err)
	}
	var deletedAt sql.NullTime
	var balance float64
	var userStatus sql.NullString
	if !userRows.Next() {
		if err := userRows.Err(); err != nil {
			_ = userRows.Close()
			return 0, err
		}
		_ = userRows.Close()
		return 0, nil
	}
	if err := userRows.Scan(&deletedAt, &balance, &userStatus); err != nil {
		_ = userRows.Close()
		return 0, err
	}
	if err := userRows.Err(); err != nil {
		_ = userRows.Close()
		return 0, err
	}
	if err := userRows.Close(); err != nil {
		return 0, err
	}
	if deletedAt.Valid || (userStatus.Valid && userStatus.String != "" && userStatus.String != "active") {
		return 0, nil
	}

	// 幂等：先按 event_key 预检（frozen/available 两段）只对首次出现的部分扣减。
	// 不再依赖「先扣额度再插流水」的顺序，避免重复调用时额度被重复扣减却无流水。
	partExists := func(suffix string) (bool, error) {
		return queryAffiliateBool(ctx, client,
			`SELECT EXISTS(SELECT 1 FROM user_affiliate_ledger WHERE event_key = $1 AND action = 'clawback')`,
			eventKeyPrefix+":"+suffix)
	}

	frozenDeduct := 0.0
	if frozenEligible {
		frozenDeduct = math.Min(amount, math.Max(frozenQuota, 0))
	}
	availableDeduct := amount - frozenDeduct

	if frozenDeduct > 0 {
		done, err := partExists("frozen")
		if err != nil {
			return 0, fmt.Errorf("check affiliate clawback event key: %w", err)
		}
		if done {
			// 冻结部分已记账：不再从冻结额度重复扣减，剩余部分按可用额度处理。
			availableDeduct = amount
			frozenDeduct = 0
		}
	}
	if availableDeduct > 0 {
		done, err := partExists("available")
		if err != nil {
			return 0, fmt.Errorf("check affiliate clawback event key: %w", err)
		}
		if done {
			availableDeduct = 0
		}
	}
	if frozenDeduct <= 0 && availableDeduct <= 0 {
		return 0, nil
	}
	if frozenDeduct > 0 && availableDeduct <= 0 {
		// 已确认冻结部分可扣。
	} else if frozenDeduct > 0 {
		// 冻结部分已确认未处理，可用部分未处理。
	}

	newFrozen := frozenQuota - frozenDeduct
	if newFrozen < 0 {
		newFrozen = 0
	}
	newQuota := quota - availableDeduct
	newClawedBack := clawedBackQuota + frozenDeduct + availableDeduct

	if _, err := client.ExecContext(ctx, `
UPDATE user_affiliates
SET aff_quota = $1,
    aff_frozen_quota = $2,
    aff_clawed_back_quota = $3,
    updated_at = NOW()
WHERE user_id = $4`,
		newQuota, newFrozen, newClawedBack, beneficiaryID,
	); err != nil {
		return 0, fmt.Errorf("update beneficiary quota after clawback: %w", err)
	}

	insertRow := func(partAmount float64, frozenValue any, suffix string) error {
		if partAmount <= 0 {
			return nil
		}
		eventKey := eventKeyPrefix + ":" + suffix
		_, err := client.ExecContext(ctx, `
INSERT INTO user_affiliate_ledger (
    user_id, action, amount, source_user_id, source_order_id,
    rebate_level, via_user_id, source_type, source_ref_id, event_key,
    frozen_until, balance_after, aff_quota_after, aff_frozen_quota_after,
    aff_history_quota_after, created_at, updated_at
)
VALUES (
    $1, 'clawback', $2, $3, $4,
    $5, $6, $7, $8, $9,
    $10, $11, $12, $13,
    $14, NOW(), NOW()
)`, beneficiaryID,
			-affiliateRoundTo(partAmount, 8),
			nullableInt64Arg(source.SourceUserID),
			nullableInt64Arg(source.SourceOrderID),
			source.RebateLevel,
			nullableInt64Arg(source.ViaUserID),
			source.SourceType,
			nullableInt64Arg(source.SourceRefID),
			eventKey,
			frozenValue,
			balance,
			newQuota,
			newFrozen,
			historyQuota,
		)
		if err != nil {
			// 唯一索引冲突（并发重复 event_key）：视为已处理，不报错。
			if isAffiliateUniqueViolation(err) {
				return nil
			}
			return fmt.Errorf("insert affiliate clawback ledger: %w", err)
		}
		return nil
	}

	if frozenDeduct > 0 {
		if err := insertRow(frozenDeduct, frozenUntil.Time, "frozen"); err != nil {
			return 0, err
		}
	}
	if availableDeduct > 0 {
		if err := insertRow(availableDeduct, nil, "available"); err != nil {
			return 0, err
		}
	}
	return affiliateRoundTo(frozenDeduct+availableDeduct, 8), nil
}


// ClawbackForOrder 按订单实际入账流水追回返利，refundAmount 是「累计已退款金额」：
// 目标追回额 = 入账额 * refundAmount / orderAmount，与已追回额取差值再扣（部分退款
// 累计、重复调用幂等）。只处理升级后 source_type='payment_order' 的流水，历史 legacy 流水不追溯。
//
// 注意：当前 PrepareRefund 只允许 COMPLETED/REFUND_REQUESTED/REFUND_FAILED 状态的订单发起
// 退款（不含 PARTIALLY_REFUNDED），所以 count>1 的累计路径在管理端流程中尚不可达（一次性
// 全额退款即为终态）；此处语义按累计设计，便于后续放开部分退款时直接复用。
func (r *affiliateRepository) ClawbackForOrder(ctx context.Context, orderID int64, refundAmount, orderAmount float64) (*service.AffiliateClawbackResult, error) {
	result := &service.AffiliateClawbackResult{}
	if orderID <= 0 || refundAmount <= 0 || orderAmount <= 0 {
		return result, nil
	}

	type accrualRow struct {
		id          int64
		userID      int64
		level       int
		viaUserID   sql.NullInt64
		sourceUser  sql.NullInt64
		amount      float64
		frozenUntil sql.NullTime
	}

	err := r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		rows, err := txClient.QueryContext(txCtx, `
SELECT id,
       user_id,
       rebate_level,
       via_user_id,
       source_user_id,
       amount::double precision,
       frozen_until
FROM user_affiliate_ledger
WHERE source_order_id = $1
  AND action = 'accrue'
  AND source_type = 'payment_order'
ORDER BY id
FOR UPDATE`, orderID)
		if err != nil {
			return fmt.Errorf("query order affiliate accruals: %w", err)
		}
		var accruals []accrualRow
		for rows.Next() {
			var item accrualRow
			if err := rows.Scan(&item.id, &item.userID, &item.level, &item.viaUserID, &item.sourceUser, &item.amount, &item.frozenUntil); err != nil {
				_ = rows.Close()
				return err
			}
			accruals = append(accruals, item)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}

		for _, row := range accruals {
			alreadyClawed, err := queryAffiliateFloat(txCtx, txClient, `
SELECT COALESCE(SUM(-amount), 0)::double precision
FROM user_affiliate_ledger
WHERE action = 'clawback'
  AND source_type = 'payment_order'
  AND source_order_id = $1
  AND user_id = $2
  AND rebate_level = $3`, orderID, row.userID, row.level)
			if err != nil {
				return fmt.Errorf("query order clawback total: %w", err)
			}
			target := affiliateRoundTo(row.amount*refundAmount/orderAmount, 8)
			if target > row.amount {
				target = row.amount
			}
			delta := affiliateRoundTo(target-alreadyClawed, 8)
			if delta <= 0 {
				continue
			}

			sourceUserID := nullableInt64Ptr(row.sourceUser)
			source := affiliateClawbackSource{
				SourceType:    service.AffiliateSourcePaymentOrder,
				SourceOrderID: &orderID,
				SourceUserID:  sourceUserID,
				RebateLevel:   row.level,
				ViaUserID:     nullableInt64Ptr(row.viaUserID),
			}
			frozenEligible := row.frozenUntil.Valid && row.frozenUntil.Time.After(time.Now())
			// 事件键包含本次累计应扣目标，使同一订单的多次部分退款（累计目标递增）各自记账，
			// 同时同一退款金额的重试仍受唯一约束保护。
			eventPrefix := fmt.Sprintf("payment_refund:%d:%d:%d:%.8f", orderID, row.id, row.level, target)
			applied, err := r.applyClawback(txCtx, txClient, row.userID, delta, frozenEligible, row.frozenUntil, source, eventPrefix)
			if err != nil {
				return err
			}
			if applied <= 0 {
				continue
			}
			if row.level == 2 {
				result.Level2 += applied
			} else {
				result.Level1 += applied
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	result.Level1 = affiliateRoundTo(result.Level1, 8)
	result.Level2 = affiliateRoundTo(result.Level2, 8)
	result.Total = affiliateRoundTo(result.Level1+result.Level2, 8)
	return result, nil
}

// ClawbackForAdminDeduction 按 FIFO 冲回管理员升级后充值产生、尚未追回的返利批次。
// 旧版（legacy）管理员充值返利不参与追回。
// --- 管理员余额调整后的返利补偿任务队列 ---

// ListAdminAffiliateCompensations returns due pending compensation tasks.
func (r *affiliateRepository) ListAdminAffiliateCompensations(ctx context.Context, limit int) ([]service.AdminAffiliateCompensationRow, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := r.client.QueryContext(ctx, `
SELECT id, user_id, adjustment_id, kind, amount::double precision, attempts
FROM admin_affiliate_adjustment_compensations
WHERE status = 'pending' AND next_retry_at <= NOW()
ORDER BY next_retry_at, id
LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]service.AdminAffiliateCompensationRow, 0)
	for rows.Next() {
		var row service.AdminAffiliateCompensationRow
		if scanErr := rows.Scan(&row.ID, &row.UserID, &row.AdjustmentID, &row.Kind, &row.Amount, &row.Attempts); scanErr != nil {
			return nil, scanErr
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// FinishAdminAffiliateCompensation marks a task done.
func (r *affiliateRepository) FinishAdminAffiliateCompensation(ctx context.Context, id int64, status, lastError string) error {
	_, err := r.client.ExecContext(ctx, `
UPDATE admin_affiliate_adjustment_compensations
SET status = $2, last_error = $3, updated_at = NOW()
WHERE id = $1`, id, status, lastError)
	return err
}

// FailAdminAffiliateCompensation records a failed attempt; after maxAttempts
// the task becomes 'failed' (terminal), otherwise it is rescheduled after the
// given backoff.
func (r *affiliateRepository) FailAdminAffiliateCompensation(ctx context.Context, id int64, lastError string, backoff time.Duration, maxAttempts int) error {
	_, err := r.client.ExecContext(ctx, `
UPDATE admin_affiliate_adjustment_compensations
SET attempts = attempts + 1,
    last_error = $2,
    status = CASE WHEN attempts + 1 >= $3 THEN 'failed' ELSE 'pending' END,
    next_retry_at = NOW() + make_interval(secs => $4),
    updated_at = NOW()
WHERE id = $1`, id, lastError, maxAttempts, backoff.Seconds())
	return err
}

func (r *affiliateRepository) ClawbackForAdminDeduction(ctx context.Context, userID int64, deductAmount float64, adjustmentID int64) (*service.AffiliateClawbackResult, error) {
	result := &service.AffiliateClawbackResult{}
	if userID <= 0 || deductAmount <= 0 || adjustmentID <= 0 {
		return result, nil
	}

	type lotRow struct {
		id           int64
		adjustmentID int64
		amount       float64
		remaining    float64
	}
	type adminAccrualRow struct {
		id          int64
		userID      int64
		level       int
		viaUserID   sql.NullInt64
		amount      float64
		frozenUntil sql.NullTime
	}

	err := r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		// 同一 adjustmentID 的并发追回串行化（advisory lock 在查询幂等状态与 lot 锁之前），
		// 避免两个事务同时通过「是否已处理」检查后重复扣减/重复消费批次。
		lockRows, err := txClient.QueryContext(txCtx, `SELECT pg_advisory_xact_lock($1)`, adjustmentID)
		if err != nil {
			return fmt.Errorf("lock admin deduction clawback: %w", err)
		}
		if err := lockRows.Err(); err != nil {
			_ = lockRows.Close()
			return err
		}
		if err := lockRows.Close(); err != nil {
			return err
		}
		alreadyHandled, err := queryAffiliateBool(txCtx, txClient, `
SELECT EXISTS(
    SELECT 1
    FROM user_affiliate_ledger
    WHERE action = 'clawback'
      AND event_key LIKE $1
)`, fmt.Sprintf("admin_deduct:%d:%%", adjustmentID))
		if err != nil {
			return fmt.Errorf("check admin deduction clawback idempotency: %w", err)
		}
		if alreadyHandled {
			return nil
		}

		rows, err := txClient.QueryContext(txCtx, `
SELECT id,
       adjustment_id,
       amount::double precision,
       remaining_amount::double precision
FROM user_affiliate_admin_recharge_lots
WHERE user_id = $1
  AND remaining_amount > 0
ORDER BY created_at, id
FOR UPDATE`, userID)
		if err != nil {
			return fmt.Errorf("lock affiliate admin recharge lots: %w", err)
		}
		var lots []lotRow
		for rows.Next() {
			var item lotRow
			if err := rows.Scan(&item.id, &item.adjustmentID, &item.amount, &item.remaining); err != nil {
				_ = rows.Close()
				return err
			}
			lots = append(lots, item)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}

		remainingDeduct := deductAmount
		for _, lot := range lots {
			if remainingDeduct <= 0 {
				break
			}
			if lot.remaining <= 0 {
				continue
			}
			consume := math.Min(remainingDeduct, lot.remaining)
			if consume <= 0 {
				continue
			}
			fullLot := consume >= lot.remaining
			fraction := consume / lot.remaining

			accrualRows, err := txClient.QueryContext(txCtx, `
SELECT id,
       user_id,
       rebate_level,
       via_user_id,
       amount::double precision,
       frozen_until
FROM user_affiliate_ledger
WHERE action = 'accrue'
  AND source_type = 'admin_balance'
  AND source_ref_id = $1
  AND source_user_id = $2
ORDER BY id
FOR UPDATE`, lot.adjustmentID, userID)
			if err != nil {
				return fmt.Errorf("query admin recharge accruals: %w", err)
			}
			var accruals []adminAccrualRow
			for accrualRows.Next() {
				var item adminAccrualRow
				if err := accrualRows.Scan(&item.id, &item.userID, &item.level, &item.viaUserID, &item.amount, &item.frozenUntil); err != nil {
					_ = accrualRows.Close()
					return err
				}
				accruals = append(accruals, item)
			}
			if err := accrualRows.Err(); err != nil {
				_ = accrualRows.Close()
				return err
			}
			if err := accrualRows.Close(); err != nil {
				return err
			}

			for _, row := range accruals {
				alreadyClawed, err := queryAffiliateFloat(txCtx, txClient, `
SELECT COALESCE(SUM(-amount), 0)::double precision
FROM user_affiliate_ledger
WHERE action = 'clawback'
  AND source_type = 'admin_balance'
  AND source_ref_id = $1
  AND source_user_id = $2
  AND user_id = $3
  AND rebate_level = $4`, lot.adjustmentID, userID, row.userID, row.level)
				if err != nil {
					return fmt.Errorf("query admin clawback total: %w", err)
				}
				remainingRebate := row.amount - alreadyClawed
				if remainingRebate <= 0 {
					continue
				}
				claw := remainingRebate
				if !fullLot {
					claw = affiliateRoundTo(remainingRebate*fraction, 8)
				}
				if claw > remainingRebate {
					claw = remainingRebate
				}
				if claw <= 0 {
					continue
				}

				sourceUserID := userID
				lotAdjustmentID := lot.adjustmentID
				source := affiliateClawbackSource{
					SourceType:   service.AffiliateSourceAdminBalance,
					SourceRefID:  &lotAdjustmentID,
					SourceUserID: &sourceUserID,
					RebateLevel:  row.level,
					ViaUserID:    nullableInt64Ptr(row.viaUserID),
				}
				frozenEligible := row.frozenUntil.Valid && row.frozenUntil.Time.After(time.Now())
				eventPrefix := fmt.Sprintf("admin_deduct:%d:%d:%d", adjustmentID, lot.adjustmentID, row.id)
				applied, err := r.applyClawback(txCtx, txClient, row.userID, claw, frozenEligible, row.frozenUntil, source, eventPrefix)
				if err != nil {
					return err
				}
				if applied <= 0 {
					continue
				}
				if row.level == 2 {
					result.Level2 += applied
				} else {
					result.Level1 += applied
				}
			}

			if _, err := txClient.ExecContext(txCtx, `
UPDATE user_affiliate_admin_recharge_lots
SET remaining_amount = remaining_amount - $1,
    updated_at = NOW()
WHERE id = $2`, consume, lot.id); err != nil {
				return fmt.Errorf("update admin recharge lot remaining: %w", err)
			}
			remainingDeduct -= consume
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	result.Level1 = affiliateRoundTo(result.Level1, 8)
	result.Level2 = affiliateRoundTo(result.Level2, 8)
	result.Total = affiliateRoundTo(result.Level1+result.Level2, 8)
	return result, nil
}

func queryAffiliateBool(ctx context.Context, client affiliateQueryExecer, query string, args ...any) (bool, error) {
	rows, err := client.QueryContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return false, rows.Err()
	}
	var v bool
	if err := rows.Scan(&v); err != nil {
		return false, err
	}
	return v, rows.Err()
}

func queryAffiliateFloat(ctx context.Context, client affiliateQueryExecer, query string, args ...any) (float64, error) {
	rows, err := client.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return 0, rows.Err()
	}
	var v float64
	if err := rows.Scan(&v); err != nil {
		return 0, err
	}
	return v, rows.Err()
}

func (r *affiliateRepository) ThawFrozenQuota(ctx context.Context, userID int64) (float64, error) {
	var thawed float64
	err := r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		var err error
		thawed, err = thawFrozenQuotaTx(txCtx, txClient, userID)
		return err
	})
	return thawed, err
}

// thawFrozenQuotaTx moves matured frozen quota to available quota within an existing tx.
func thawFrozenQuotaTx(txCtx context.Context, txClient *dbent.Client, userID int64) (float64, error) {
	rows, err := txClient.QueryContext(txCtx, `
WITH matured AS (
    UPDATE user_affiliate_ledger
    SET frozen_until = NULL, updated_at = NOW()
    WHERE user_id = $1
      AND action IN ('accrue', 'clawback')
      AND frozen_until IS NOT NULL
      AND frozen_until <= NOW()
    RETURNING amount
)
SELECT COALESCE(SUM(amount), 0) FROM matured`, userID)
	if err != nil {
		return 0, fmt.Errorf("thaw frozen quota: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var thawed float64
	if rows.Next() {
		if err := rows.Scan(&thawed); err != nil {
			return 0, err
		}
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if thawed <= 0 {
		return 0, nil
	}

	_, err = txClient.ExecContext(txCtx, `
UPDATE user_affiliates
SET aff_quota = aff_quota + $1,
    aff_frozen_quota = GREATEST(aff_frozen_quota - $1, 0),
    updated_at = NOW()
WHERE user_id = $2`, thawed, userID)
	if err != nil {
		return 0, fmt.Errorf("move thawed quota: %w", err)
	}
	return thawed, nil
}

func (r *affiliateRepository) TransferQuotaToBalance(ctx context.Context, userID int64) (float64, float64, error) {
	var transferred float64
	var newBalance float64

	err := r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		if _, err := ensureUserAffiliateWithClient(txCtx, txClient, userID); err != nil {
			return err
		}

		// Thaw any matured frozen quota before transfer.
		if _, err := thawFrozenQuotaTx(txCtx, txClient, userID); err != nil {
			return fmt.Errorf("thaw before transfer: %w", err)
		}

		rows, err := txClient.QueryContext(txCtx, `
WITH claimed AS (
	SELECT aff_quota::double precision AS amount
	FROM user_affiliates
	WHERE user_id = $1
	  AND aff_quota > 0
	FOR UPDATE
),
cleared AS (
	UPDATE user_affiliates ua
	SET aff_quota = 0,
	    updated_at = NOW()
	FROM claimed c
	WHERE ua.user_id = $1
	RETURNING c.amount
)
SELECT amount
FROM cleared`, userID)
		if err != nil {
			return fmt.Errorf("claim affiliate quota: %w", err)
		}

		if !rows.Next() {
			_ = rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			return service.ErrAffiliateQuotaEmpty
		}
		if err := rows.Scan(&transferred); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if transferred <= 0 {
			return service.ErrAffiliateQuotaEmpty
		}

		affected, err := txClient.User.Update().
			Where(user.IDEQ(userID)).
			AddBalance(transferred).
			AddTotalRecharged(transferred).
			Save(txCtx)
		if err != nil {
			return fmt.Errorf("credit user balance by affiliate quota: %w", err)
		}
		if affected == 0 {
			return service.ErrUserNotFound
		}

		newBalance, err = queryUserBalance(txCtx, txClient, userID)
		if err != nil {
			return err
		}

		snapshot, err := queryAffiliateTransferSnapshot(txCtx, txClient, userID)
		if err != nil {
			return err
		}

		if _, err = txClient.ExecContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id,
    action,
    amount,
    source_user_id,
    balance_after,
    aff_quota_after,
    aff_frozen_quota_after,
    aff_history_quota_after,
    created_at,
    updated_at
)
VALUES ($1, 'transfer', $2, NULL, $3, $4, $5, $6, NOW(), NOW())`,
			userID,
			transferred,
			snapshot.BalanceAfter,
			snapshot.AvailableQuotaAfter,
			snapshot.FrozenQuotaAfter,
			snapshot.HistoryQuotaAfter,
		); err != nil {
			return fmt.Errorf("insert affiliate transfer ledger: %w", err)
		}

		return nil
	})
	if err != nil {
		return 0, 0, err
	}

	return transferred, newBalance, nil
}

// WithdrawQuota 登记一笔线下提现。operationID 标识一次登记：同一事务内先以
// operation_id 唯一约束写入占位流水，同标识的流水已存在时不重复扣减，用户与金额
// 一致则返回该流水记录的结果（Replayed=true），不一致返回
// ErrIdempotencyKeyConflict。占位成功后先解冻已到期的冻结额度，再以
// aff_quota >= amount 为条件原子扣减并补写额度快照。可提取额度不足或用户没有
// 返利档案时返回 ErrAffiliateQuotaInsufficient，占位随事务回滚，不占用该标识。
func (r *affiliateRepository) WithdrawQuota(ctx context.Context, userID int64, amount float64, operationID string) (*service.AffiliateWithdrawResult, error) {
	if userID <= 0 {
		return nil, service.ErrUserNotFound
	}
	if amount <= 0 {
		return nil, service.ErrAffiliateWithdrawAmountInvalid
	}
	if operationID == "" {
		return nil, service.ErrIdempotencyKeyRequired
	}

	var result *service.AffiliateWithdrawResult
	err := r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		ledgerID, claimed, err := claimAffiliateWithdrawLedger(txCtx, txClient, userID, amount, operationID)
		if err != nil {
			return err
		}
		if !claimed {
			result, err = findAffiliateWithdrawByOperation(txCtx, txClient, userID, amount, operationID)
			return err
		}

		if _, err := thawFrozenQuotaTx(txCtx, txClient, userID); err != nil {
			return fmt.Errorf("thaw before withdraw: %w", err)
		}

		res, err := txClient.ExecContext(txCtx, `
UPDATE user_affiliates
SET aff_quota = aff_quota - $1,
    updated_at = NOW()
WHERE user_id = $2
  AND aff_quota >= $1`, amount, userID)
		if err != nil {
			return fmt.Errorf("deduct affiliate quota: %w", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("deduct affiliate quota: %w", err)
		}
		if affected == 0 {
			return service.ErrAffiliateQuotaInsufficient
		}

		snapshot, err := queryAffiliateTransferSnapshot(txCtx, txClient, userID)
		if err != nil {
			return err
		}

		if _, err := txClient.ExecContext(txCtx, `
UPDATE user_affiliate_ledger
SET balance_after = $1,
    aff_quota_after = $2,
    aff_frozen_quota_after = $3,
    aff_history_quota_after = $4,
    updated_at = NOW()
WHERE id = $5`,
			snapshot.BalanceAfter,
			snapshot.AvailableQuotaAfter,
			snapshot.FrozenQuotaAfter,
			snapshot.HistoryQuotaAfter,
			ledgerID,
		); err != nil {
			return fmt.Errorf("record affiliate withdraw snapshot: %w", err)
		}

		result = &service.AffiliateWithdrawResult{
			LedgerID:            ledgerID,
			UserID:              userID,
			Amount:              amount,
			AvailableQuotaAfter: snapshot.AvailableQuotaAfter,
			FrozenQuotaAfter:    snapshot.FrozenQuotaAfter,
			HistoryQuotaAfter:   snapshot.HistoryQuotaAfter,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// claimAffiliateWithdrawLedger 为有返利档案的用户写入一条带 operation_id 的
// withdraw 占位流水。同标识的流水已存在或用户没有返利档案时 claimed 为 false。
// 同标识的并发事务在唯一索引上等待先写入者结束：先写入者提交后返回 claimed=false，
// 回滚后本事务继续写入。
func claimAffiliateWithdrawLedger(ctx context.Context, client affiliateQueryExecer, userID int64, amount float64, operationID string) (int64, bool, error) {
	rows, err := client.QueryContext(ctx, `
INSERT INTO user_affiliate_ledger (user_id, action, amount, operation_id, created_at, updated_at)
SELECT ua.user_id, 'withdraw', $2, $3, NOW(), NOW()
FROM user_affiliates ua
WHERE ua.user_id = $1
ON CONFLICT (operation_id) WHERE operation_id IS NOT NULL DO NOTHING
RETURNING id`, userID, amount, operationID)
	if err != nil {
		return 0, false, fmt.Errorf("claim affiliate withdraw ledger: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, false, fmt.Errorf("claim affiliate withdraw ledger: %w", err)
		}
		return 0, false, nil
	}
	var ledgerID int64
	if err := rows.Scan(&ledgerID); err != nil {
		return 0, false, err
	}
	return ledgerID, true, rows.Close()
}

// findAffiliateWithdrawByOperation 读取 operation_id 已对应的线下提现流水，
// 用户与金额一致时返回该流水记录的登记结果（Replayed=true），不一致返回
// ErrIdempotencyKeyConflict；没有对应流水说明用户没有返利档案，返回
// ErrAffiliateQuotaInsufficient。
func findAffiliateWithdrawByOperation(ctx context.Context, client affiliateQueryExecer, userID int64, amount float64, operationID string) (*service.AffiliateWithdrawResult, error) {
	rows, err := client.QueryContext(ctx, `
SELECT id,
       user_id = $2 AND action = 'withdraw' AND amount = CAST($3 AS DECIMAL(20,8)),
       user_id,
       amount::double precision,
       COALESCE(aff_quota_after, 0)::double precision,
       COALESCE(aff_frozen_quota_after, 0)::double precision,
       COALESCE(aff_history_quota_after, 0)::double precision
FROM user_affiliate_ledger
WHERE operation_id = $1`, operationID, userID, amount)
	if err != nil {
		return nil, fmt.Errorf("query affiliate withdraw by operation: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("query affiliate withdraw by operation: %w", err)
		}
		return nil, service.ErrAffiliateQuotaInsufficient
	}
	var sameRequest bool
	result := &service.AffiliateWithdrawResult{Replayed: true}
	if err := rows.Scan(
		&result.LedgerID,
		&sameRequest,
		&result.UserID,
		&result.Amount,
		&result.AvailableQuotaAfter,
		&result.FrozenQuotaAfter,
		&result.HistoryQuotaAfter,
	); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if !sameRequest {
		return nil, service.ErrIdempotencyKeyConflict
	}
	return result, nil
}

func (r *affiliateRepository) ListInvitees(ctx context.Context, inviterID int64, limit int) ([]service.AffiliateInvitee, error) {
	if limit <= 0 {
		limit = 100
	}
	client := clientFromContext(ctx, r.client)
	rows, err := client.QueryContext(ctx, `
SELECT ua.user_id,
       COALESCE(u.email, ''),
       COALESCE(u.username, ''),
       ua.created_at,
       COALESCE(SUM(CASE WHEN ual.action = 'accrue' THEN ual.amount ELSE 0 END), 0)::double precision AS gross_rebate,
       COALESCE(SUM(CASE WHEN ual.action = 'clawback' THEN -ual.amount ELSE 0 END), 0)::double precision AS clawed_back_rebate
FROM user_affiliates ua
LEFT JOIN users u ON u.id = ua.user_id
LEFT JOIN user_affiliate_ledger ual
       ON ual.user_id = $1
      AND ual.source_user_id = ua.user_id
      AND ual.action IN ('accrue', 'clawback')
WHERE ua.inviter_id = $1
GROUP BY ua.user_id, u.email, u.username, ua.created_at
ORDER BY ua.created_at DESC
LIMIT $2`, inviterID, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	invitees := make([]service.AffiliateInvitee, 0)
	for rows.Next() {
		var item service.AffiliateInvitee
		var createdAt time.Time
		if err := rows.Scan(&item.UserID, &item.Email, &item.Username, &createdAt, &item.GrossRebate, &item.ClawedBackRebate); err != nil {
			return nil, err
		}
		item.CreatedAt = &createdAt
		item.TotalRebate = affiliateRoundTo(item.GrossRebate-item.ClawedBackRebate, 8)
		invitees = append(invitees, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return invitees, nil
}

func (r *affiliateRepository) ListLevel2Invitees(ctx context.Context, inviterID int64, limit int) ([]service.AffiliateInvitee, error) {
	if limit <= 0 {
		limit = 100
	}
	client := clientFromContext(ctx, r.client)
	rows, err := client.QueryContext(ctx, `
SELECT c.user_id,
       COALESCE(u.email, ''),
       COALESCE(u.username, ''),
       c.created_at,
       COALESCE(SUM(CASE WHEN ual.action = 'accrue' THEN ual.amount ELSE 0 END), 0)::double precision AS gross_rebate,
       COALESCE(SUM(CASE WHEN ual.action = 'clawback' THEN -ual.amount ELSE 0 END), 0)::double precision AS clawed_back_rebate
FROM user_affiliates mid
JOIN user_affiliates c ON c.inviter_id = mid.user_id
LEFT JOIN users u ON u.id = c.user_id
LEFT JOIN user_affiliate_ledger ual
       ON ual.user_id = $1
      AND ual.source_user_id = c.user_id
      AND ual.rebate_level = 2
      AND ual.action IN ('accrue', 'clawback')
WHERE mid.inviter_id = $1
  AND c.user_id <> $1
GROUP BY c.user_id, u.email, u.username, c.created_at
ORDER BY c.created_at DESC
LIMIT $2`, inviterID, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	invitees := make([]service.AffiliateInvitee, 0)
	for rows.Next() {
		var item service.AffiliateInvitee
		var createdAt time.Time
		if err := rows.Scan(&item.UserID, &item.Email, &item.Username, &createdAt, &item.GrossRebate, &item.ClawedBackRebate); err != nil {
			return nil, err
		}
		item.CreatedAt = &createdAt
		item.TotalRebate = affiliateRoundTo(item.GrossRebate-item.ClawedBackRebate, 8)
		invitees = append(invitees, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return invitees, nil
}

func (r *affiliateRepository) CountLevel2Invitees(ctx context.Context, inviterID int64) (int, error) {
	client := clientFromContext(ctx, r.client)
	rows, err := client.QueryContext(ctx, `
SELECT COUNT(*)::integer
FROM user_affiliates mid
JOIN user_affiliates c ON c.inviter_id = mid.user_id
WHERE mid.inviter_id = $1
  AND c.user_id <> $1`, inviterID)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return 0, rows.Err()
	}
	var count int
	if err := rows.Scan(&count); err != nil {
		return 0, err
	}
	return count, rows.Err()
}

func (r *affiliateRepository) ListAffiliateInviteRecords(ctx context.Context, filter service.AffiliateRecordFilter) ([]service.AffiliateInviteRecord, int64, error) {
	client := clientFromContext(ctx, r.client)
	where, args := buildAffiliateRecordWhere(filter, "ua.created_at", []string{
		"inviter.email", "inviter.username", "invitee.email", "invitee.username",
		"ua.inviter_id::text", "ua.user_id::text", "inviter_aff.aff_code",
	})

	total, err := queryAffiliateRecordCount(ctx, client, `
SELECT COUNT(*)
FROM user_affiliates ua
JOIN users invitee ON invitee.id = ua.user_id
JOIN users inviter ON inviter.id = ua.inviter_id
JOIN user_affiliates inviter_aff ON inviter_aff.user_id = ua.inviter_id
`+where, args...)
	if err != nil {
		return nil, 0, err
	}

	orderBy := buildAffiliateRecordOrderBy(filter, map[string]string{
		"inviter":      "inviter.email",
		"invitee":      "invitee.email",
		"aff_code":     "inviter_aff.aff_code",
		"total_rebate": "net_rebate",
		"gross_rebate": "gross_rebate",
		"clawed_back":  "clawed_back_rebate",
		"created_at":   "ua.created_at",
	}, "ua.created_at")
	args = append(args, filter.PageSize, (filter.Page-1)*filter.PageSize)
	rows, err := client.QueryContext(ctx, `
SELECT ua.inviter_id,
       COALESCE(inviter.email, ''),
       COALESCE(inviter.username, ''),
       ua.user_id,
       COALESCE(invitee.email, ''),
       COALESCE(invitee.username, ''),
       COALESCE(inviter_aff.aff_code, ''),
       COALESCE(SUM(CASE WHEN ual.action = 'accrue' THEN ual.amount ELSE 0 END), 0)::double precision AS gross_rebate,
       COALESCE(SUM(CASE WHEN ual.action = 'clawback' THEN -ual.amount ELSE 0 END), 0)::double precision AS clawed_back_rebate,
       COALESCE(SUM(ual.amount), 0)::double precision AS net_rebate,
       ua.created_at
FROM user_affiliates ua
JOIN users invitee ON invitee.id = ua.user_id
JOIN users inviter ON inviter.id = ua.inviter_id
JOIN user_affiliates inviter_aff ON inviter_aff.user_id = ua.inviter_id
LEFT JOIN user_affiliate_ledger ual
       ON ual.user_id = ua.inviter_id
      AND ual.source_user_id = ua.user_id
      AND ual.action IN ('accrue', 'clawback')
`+where+`
GROUP BY ua.inviter_id, inviter.email, inviter.username, ua.user_id, invitee.email, invitee.username, inviter_aff.aff_code, ua.created_at
`+orderBy+`
LIMIT $`+fmt.Sprint(len(args)-1)+` OFFSET $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()

	items := make([]service.AffiliateInviteRecord, 0)
	for rows.Next() {
		var item service.AffiliateInviteRecord
		var netRebate float64
		if err := rows.Scan(
			&item.InviterID,
			&item.InviterEmail,
			&item.InviterUsername,
			&item.InviteeID,
			&item.InviteeEmail,
			&item.InviteeUsername,
			&item.AffCode,
			&item.GrossRebate,
			&item.ClawedBackRebate,
			&netRebate,
			&item.CreatedAt,
		); err != nil {
			return nil, 0, err
		}
		item.TotalRebate = affiliateRoundTo(netRebate, 8)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (r *affiliateRepository) ListAffiliateRebateRecords(ctx context.Context, filter service.AffiliateRecordFilter) ([]service.AffiliateRebateRecord, int64, error) {
	client := clientFromContext(ctx, r.client)
	where, args := buildAffiliateRecordWhere(filter, "ual.created_at", []string{
		"inviter.email", "inviter.username", "invitee.email", "invitee.username",
		"via.email", "via.username",
		"po.id::text", "po.out_trade_no", "po.payment_type", "po.status",
	})
	// 返利记录列出全部 accrue/clawback 流水：非订单来源的流水没有订单，
	// 被邀请人账号删除后 source_user_id 为 NULL，这两类行都保留。
	baseJoin := `
FROM user_affiliate_ledger ual
JOIN users inviter ON inviter.id = ual.user_id
LEFT JOIN users invitee ON invitee.id = ual.source_user_id
LEFT JOIN users via ON via.id = ual.via_user_id
LEFT JOIN payment_orders po ON po.id = ual.source_order_id
WHERE ual.action IN ('accrue', 'clawback')`
	if where != "" {
		where = strings.Replace(where, "WHERE ", " AND ", 1)
	}

	total, err := queryAffiliateRecordCount(ctx, client, "SELECT COUNT(*) "+baseJoin+where, args...)
	if err != nil {
		return nil, 0, err
	}

	orderBy := buildAffiliateRecordOrderBy(filter, map[string]string{
		"order":         "po.id",
		"action":        "ual.action",
		"rebate_level":  "ual.rebate_level",
		"via":           "via.email",
		"inviter":       "inviter.email",
		"invitee":       "invitee.email",
		"order_amount":  "po.amount",
		"pay_amount":    "po.pay_amount",
		"rebate_amount": "ual.amount",
		"payment_type":  "po.payment_type",
		"order_status":  "po.status",
		"created_at":    "ual.created_at",
	}, "ual.created_at")
	args = append(args, filter.PageSize, (filter.Page-1)*filter.PageSize)
	rows, err := client.QueryContext(ctx, `
SELECT po.id,
       COALESCE(po.out_trade_no, ''),
       ual.action,
       ual.rebate_level,
       ual.via_user_id,
       COALESCE(via.email, ''),
       COALESCE(via.username, ''),
       ual.user_id,
       COALESCE(inviter.email, ''),
       COALESCE(inviter.username, ''),
       ual.source_user_id,
       COALESCE(invitee.email, ''),
       COALESCE(invitee.username, ''),
       po.amount::double precision,
       po.pay_amount::double precision,
       ual.amount::double precision,
       COALESCE(po.payment_type, ''),
       COALESCE(po.status, ''),
       ual.created_at
`+baseJoin+where+`
`+orderBy+`
LIMIT $`+fmt.Sprint(len(args)-1)+` OFFSET $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()

	items := make([]service.AffiliateRebateRecord, 0)
	for rows.Next() {
		var item service.AffiliateRebateRecord
		var orderID sql.NullInt64
		var viaUserID sql.NullInt64
		var inviteeID sql.NullInt64
		var orderAmount sql.NullFloat64
		var payAmount sql.NullFloat64
		if err := rows.Scan(
			&orderID,
			&item.OutTradeNo,
			&item.Action,
			&item.RebateLevel,
			&viaUserID,
			&item.ViaEmail,
			&item.ViaUsername,
			&item.InviterID,
			&item.InviterEmail,
			&item.InviterUsername,
			&inviteeID,
			&item.InviteeEmail,
			&item.InviteeUsername,
			&orderAmount,
			&payAmount,
			&item.RebateAmount,
			&item.PaymentType,
			&item.OrderStatus,
			&item.CreatedAt,
		); err != nil {
			return nil, 0, err
		}
		item.OrderID = nullableInt64Ptr(orderID)
		item.ViaUserID = nullableInt64Ptr(viaUserID)
		item.InviteeID = nullableInt64Ptr(inviteeID)
		item.OrderAmount = nullableFloat64Ptr(orderAmount)
		item.PayAmount = nullableFloat64Ptr(payAmount)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (r *affiliateRepository) ListAffiliateTransferRecords(ctx context.Context, filter service.AffiliateRecordFilter) ([]service.AffiliateTransferRecord, int64, error) {
	client := clientFromContext(ctx, r.client)
	where, args := buildAffiliateRecordWhere(filter, "ual.created_at", []string{
		"u.email", "u.username", "u.id::text",
	})
	baseJoin := `
FROM user_affiliate_ledger ual
JOIN users u ON u.id = ual.user_id
WHERE ual.action IN ('transfer', 'withdraw')`
	if where != "" {
		where = strings.Replace(where, "WHERE ", " AND ", 1)
	}

	total, err := queryAffiliateRecordCount(ctx, client, "SELECT COUNT(*) "+baseJoin+where, args...)
	if err != nil {
		return nil, 0, err
	}

	orderBy := buildAffiliateRecordOrderBy(filter, map[string]string{
		"user":                  "u.email",
		"action":                "ual.action",
		"amount":                "ual.amount",
		"balance_after":         "ual.balance_after",
		"available_quota_after": "ual.aff_quota_after",
		"frozen_quota_after":    "ual.aff_frozen_quota_after",
		"history_quota_after":   "ual.aff_history_quota_after",
		"created_at":            "ual.created_at",
	}, "ual.created_at")
	args = append(args, filter.PageSize, (filter.Page-1)*filter.PageSize)
	rows, err := client.QueryContext(ctx, `
SELECT ual.id,
       ual.action,
       ual.user_id,
       COALESCE(u.email, ''),
       COALESCE(u.username, ''),
       ual.amount::double precision,
       ual.balance_after::double precision,
       ual.aff_quota_after::double precision,
       ual.aff_frozen_quota_after::double precision,
       ual.aff_history_quota_after::double precision,
       ual.created_at
`+baseJoin+where+`
`+orderBy+`
LIMIT $`+fmt.Sprint(len(args)-1)+` OFFSET $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()

	items := make([]service.AffiliateTransferRecord, 0)
	for rows.Next() {
		var item service.AffiliateTransferRecord
		var balanceAfter sql.NullFloat64
		var availableQuotaAfter sql.NullFloat64
		var frozenQuotaAfter sql.NullFloat64
		var historyQuotaAfter sql.NullFloat64
		if err := rows.Scan(
			&item.LedgerID,
			&item.Action,
			&item.UserID,
			&item.UserEmail,
			&item.Username,
			&item.Amount,
			&balanceAfter,
			&availableQuotaAfter,
			&frozenQuotaAfter,
			&historyQuotaAfter,
			&item.CreatedAt,
		); err != nil {
			return nil, 0, err
		}
		item.BalanceAfter = nullableFloat64Ptr(balanceAfter)
		item.AvailableQuotaAfter = nullableFloat64Ptr(availableQuotaAfter)
		item.FrozenQuotaAfter = nullableFloat64Ptr(frozenQuotaAfter)
		item.HistoryQuotaAfter = nullableFloat64Ptr(historyQuotaAfter)
		item.SnapshotAvailable = balanceAfter.Valid &&
			availableQuotaAfter.Valid &&
			frozenQuotaAfter.Valid &&
			historyQuotaAfter.Valid
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (r *affiliateRepository) GetAffiliateUserOverview(ctx context.Context, userID int64) (*service.AffiliateUserOverview, error) {
	if userID <= 0 {
		return nil, service.ErrUserNotFound
	}
	client := clientFromContext(ctx, r.client)
	rows, err := client.QueryContext(ctx, affiliateUserOverviewSQL, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, service.ErrUserNotFound
	}

	var overview service.AffiliateUserOverview
	var customRate float64
	var hasCustomRate bool
	if err := rows.Scan(
		&overview.UserID,
		&overview.Email,
		&overview.Username,
		&overview.AffCode,
		&customRate,
		&hasCustomRate,
		&overview.InvitedCount,
		&overview.Level2InvitedCount,
		&overview.RebatedInviteeCount,
		&overview.AvailableQuota,
		&overview.DebtQuota,
		&overview.HistoryQuota,
		&overview.ClawedBackQuota,
	); err != nil {
		return nil, err
	}
	if hasCustomRate {
		overview.RebateRatePercent = customRate
		overview.RebateRateCustom = true
	}
	return &overview, rows.Err()
}

func buildAffiliateRecordWhere(filter service.AffiliateRecordFilter, timeColumn string, searchColumns []string) (string, []any) {
	clauses := make([]string, 0, 3)
	args := make([]any, 0, 3)
	if filter.StartAt != nil {
		args = append(args, *filter.StartAt)
		clauses = append(clauses, fmt.Sprintf("%s >= $%d", timeColumn, len(args)))
	}
	if filter.EndAt != nil {
		args = append(args, *filter.EndAt)
		clauses = append(clauses, fmt.Sprintf("%s <= $%d", timeColumn, len(args)))
	}
	search := strings.TrimSpace(filter.Search)
	if search != "" && len(searchColumns) > 0 {
		args = append(args, "%"+strings.ToLower(search)+"%")
		parts := make([]string, 0, len(searchColumns))
		for _, col := range searchColumns {
			parts = append(parts, fmt.Sprintf("LOWER(%s) LIKE $%d", col, len(args)))
		}
		clauses = append(clauses, "("+strings.Join(parts, " OR ")+")")
	}
	if len(clauses) == 0 {
		return "", args
	}
	return "WHERE " + strings.Join(clauses, " AND "), args
}

func buildAffiliateRecordOrderBy(filter service.AffiliateRecordFilter, sortColumns map[string]string, fallbackColumn string) string {
	column := sortColumns[filter.SortBy]
	if column == "" {
		column = fallbackColumn
	}
	direction := "DESC"
	if !filter.SortDesc {
		direction = "ASC"
	}
	return "ORDER BY " + column + " " + direction + " NULLS LAST"
}

func queryAffiliateRecordCount(ctx context.Context, client affiliateQueryExecer, query string, args ...any) (int64, error) {
	rows, err := client.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return 0, rows.Err()
	}
	var total int64
	if err := rows.Scan(&total); err != nil {
		return 0, err
	}
	return total, rows.Err()
}

func (r *affiliateRepository) withTx(ctx context.Context, fn func(txCtx context.Context, txClient *dbent.Client) error) error {
	if tx := dbent.TxFromContext(ctx); tx != nil {
		return fn(ctx, tx.Client())
	}

	tx, err := r.client.Tx(ctx)
	if err != nil {
		return fmt.Errorf("begin affiliate transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	txCtx := dbent.NewTxContext(ctx, tx)
	if err := fn(txCtx, tx.Client()); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit affiliate transaction: %w", err)
	}
	return nil
}

func ensureUserAffiliateWithClient(ctx context.Context, client affiliateQueryExecer, userID int64) (*service.AffiliateSummary, error) {
	summary, err := queryAffiliateByUserID(ctx, client, userID)
	if err == nil {
		return summary, nil
	}
	if !errors.Is(err, service.ErrAffiliateProfileNotFound) {
		return nil, err
	}

	for i := 0; i < affiliateCodeMaxAttempts; i++ {
		code, codeErr := generateAffiliateCode()
		if codeErr != nil {
			return nil, codeErr
		}
		_, insertErr := client.ExecContext(ctx, `
INSERT INTO user_affiliates (user_id, aff_code, created_at, updated_at)
VALUES ($1, $2, NOW(), NOW())
ON CONFLICT (user_id) DO NOTHING`, userID, code)
		if insertErr == nil {
			break
		}
		if isAffiliateUniqueViolation(insertErr) {
			continue
		}
		return nil, insertErr
	}

	return queryAffiliateByUserID(ctx, client, userID)
}

func queryAffiliateByUserID(ctx context.Context, client affiliateQueryExecer, userID int64) (*service.AffiliateSummary, error) {
	rows, err := client.QueryContext(ctx, `
SELECT user_id,
       aff_code,
       aff_code_custom,
       aff_rebate_rate_percent,
       inviter_id,
       aff_count,
       aff_quota::double precision,
       aff_frozen_quota::double precision,
       aff_history_quota::double precision,
       aff_clawed_back_quota::double precision,
       created_at,
       updated_at
FROM user_affiliates
WHERE user_id = $1`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, service.ErrAffiliateProfileNotFound
	}

	var out service.AffiliateSummary
	var inviterID sql.NullInt64
	var rebateRate sql.NullFloat64
	if err := rows.Scan(
		&out.UserID,
		&out.AffCode,
		&out.AffCodeCustom,
		&rebateRate,
		&inviterID,
		&out.AffCount,
		&out.AffQuota,
		&out.AffFrozenQuota,
		&out.AffHistoryQuota,
		&out.AffClawedBackQuota,
		&out.CreatedAt,
		&out.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if inviterID.Valid {
		out.InviterID = &inviterID.Int64
	}
	if rebateRate.Valid {
		v := rebateRate.Float64
		out.AffRebateRatePercent = &v
	}
	return &out, nil
}

func queryAffiliateByCode(ctx context.Context, client affiliateQueryExecer, code string) (*service.AffiliateSummary, error) {
	rows, err := client.QueryContext(ctx, `
SELECT user_id,
       aff_code,
       aff_code_custom,
       aff_rebate_rate_percent,
       inviter_id,
       aff_count,
       aff_quota::double precision,
       aff_frozen_quota::double precision,
       aff_history_quota::double precision,
       aff_clawed_back_quota::double precision,
       created_at,
       updated_at
FROM user_affiliates
WHERE aff_code = $1
LIMIT 1`, strings.ToUpper(strings.TrimSpace(code)))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, service.ErrAffiliateProfileNotFound
	}

	var out service.AffiliateSummary
	var inviterID sql.NullInt64
	var rebateRate sql.NullFloat64
	if err := rows.Scan(
		&out.UserID,
		&out.AffCode,
		&out.AffCodeCustom,
		&rebateRate,
		&inviterID,
		&out.AffCount,
		&out.AffQuota,
		&out.AffFrozenQuota,
		&out.AffHistoryQuota,
		&out.AffClawedBackQuota,
		&out.CreatedAt,
		&out.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if inviterID.Valid {
		out.InviterID = &inviterID.Int64
	}
	if rebateRate.Valid {
		v := rebateRate.Float64
		out.AffRebateRatePercent = &v
	}
	return &out, nil
}

func queryUserBalance(ctx context.Context, client affiliateQueryExecer, userID int64) (float64, error) {
	rows, err := client.QueryContext(ctx,
		"SELECT balance::double precision FROM users WHERE id = $1 LIMIT 1",
		userID,
	)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, err
		}
		return 0, service.ErrUserNotFound
	}
	var balance float64
	if err := rows.Scan(&balance); err != nil {
		return 0, err
	}
	return balance, nil
}

type affiliateTransferSnapshot struct {
	BalanceAfter        float64
	AvailableQuotaAfter float64
	FrozenQuotaAfter    float64
	HistoryQuotaAfter   float64
}

func queryAffiliateTransferSnapshot(ctx context.Context, client affiliateQueryExecer, userID int64) (*affiliateTransferSnapshot, error) {
	rows, err := client.QueryContext(ctx, `
SELECT u.balance::double precision,
       ua.aff_quota::double precision,
       ua.aff_frozen_quota::double precision,
       ua.aff_history_quota::double precision
FROM users u
JOIN user_affiliates ua ON ua.user_id = u.id
WHERE u.id = $1
LIMIT 1`, userID)
	if err != nil {
		return nil, fmt.Errorf("query affiliate transfer snapshot: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, service.ErrUserNotFound
	}

	var snapshot affiliateTransferSnapshot
	if err := rows.Scan(
		&snapshot.BalanceAfter,
		&snapshot.AvailableQuotaAfter,
		&snapshot.FrozenQuotaAfter,
		&snapshot.HistoryQuotaAfter,
	); err != nil {
		return nil, err
	}
	return &snapshot, rows.Err()
}

func nullableFloat64Ptr(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	return &v.Float64
}

func nullableInt64Ptr(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	return &v.Int64
}

func generateAffiliateCode() (string, error) {
	buf := make([]byte, affiliateCodeLength)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate affiliate code: %w", err)
	}
	for i := range buf {
		buf[i] = affiliateCodeCharset[int(buf[i])%len(affiliateCodeCharset)]
	}
	return string(buf), nil
}

func isAffiliateUniqueViolation(err error) bool {
	var pqErr *pq.Error
	if errors.As(err, &pqErr) {
		return string(pqErr.Code) == "23505"
	}
	return false
}

// UpdateUserAffCode 改写用户的邀请码（自定义专属邀请码）。
// 唯一性冲突返回 ErrAffiliateCodeTaken。
func (r *affiliateRepository) UpdateUserAffCode(ctx context.Context, userID int64, newCode string) error {
	if userID <= 0 {
		return service.ErrUserNotFound
	}
	code := strings.ToUpper(strings.TrimSpace(newCode))
	if code == "" {
		return service.ErrAffiliateCodeInvalid
	}

	return r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		if _, err := ensureUserAffiliateWithClient(txCtx, txClient, userID); err != nil {
			return err
		}
		res, err := txClient.ExecContext(txCtx, `
UPDATE user_affiliates
SET aff_code = $1,
    aff_code_custom = true,
    updated_at = NOW()
WHERE user_id = $2`, code, userID)
		if err != nil {
			if isAffiliateUniqueViolation(err) {
				return service.ErrAffiliateCodeTaken
			}
			return fmt.Errorf("update aff_code: %w", err)
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			return service.ErrUserNotFound
		}
		return nil
	})
}

// ResetUserAffCode 把 aff_code 还原为系统随机码，并清除 aff_code_custom 标记。
func (r *affiliateRepository) ResetUserAffCode(ctx context.Context, userID int64) (string, error) {
	if userID <= 0 {
		return "", service.ErrUserNotFound
	}
	var newCode string
	err := r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		if _, err := ensureUserAffiliateWithClient(txCtx, txClient, userID); err != nil {
			return err
		}
		for i := 0; i < affiliateCodeMaxAttempts; i++ {
			candidate, codeErr := generateAffiliateCode()
			if codeErr != nil {
				return codeErr
			}
			res, err := txClient.ExecContext(txCtx, `
UPDATE user_affiliates
SET aff_code = $1,
    aff_code_custom = false,
    updated_at = NOW()
WHERE user_id = $2`, candidate, userID)
			if err != nil {
				if isAffiliateUniqueViolation(err) {
					continue
				}
				return fmt.Errorf("reset aff_code: %w", err)
			}
			affected, _ := res.RowsAffected()
			if affected == 0 {
				return service.ErrUserNotFound
			}
			newCode = candidate
			return nil
		}
		return fmt.Errorf("reset aff_code: exhausted attempts")
	})
	if err != nil {
		return "", err
	}
	return newCode, nil
}

// SetUserRebateRate 设置或清除用户专属返利比例。ratePercent==nil 表示清除（沿用全局）。
func (r *affiliateRepository) SetUserRebateRate(ctx context.Context, userID int64, ratePercent *float64) error {
	if userID <= 0 {
		return service.ErrUserNotFound
	}
	return r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		if _, err := ensureUserAffiliateWithClient(txCtx, txClient, userID); err != nil {
			return err
		}
		// nullableArg lets us use a single UPDATE for both "set value" and
		// "clear" cases — database/sql converts nil interface{} to SQL NULL.
		res, err := txClient.ExecContext(txCtx, `
UPDATE user_affiliates
SET aff_rebate_rate_percent = $1,
    updated_at = NOW()
WHERE user_id = $2`, nullableArg(ratePercent), userID)
		if err != nil {
			return fmt.Errorf("set aff_rebate_rate_percent: %w", err)
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			return service.ErrUserNotFound
		}
		return nil
	})
}

// BatchSetUserRebateRate 批量为多个用户设置专属比例（nil 清除）。
func (r *affiliateRepository) BatchSetUserRebateRate(ctx context.Context, userIDs []int64, ratePercent *float64) error {
	if len(userIDs) == 0 {
		return nil
	}
	return r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		for _, uid := range userIDs {
			if uid <= 0 {
				continue
			}
			if _, err := ensureUserAffiliateWithClient(txCtx, txClient, uid); err != nil {
				return err
			}
		}
		_, err := txClient.ExecContext(txCtx, `
UPDATE user_affiliates
SET aff_rebate_rate_percent = $1,
    updated_at = NOW()
WHERE user_id = ANY($2)`, nullableArg(ratePercent), pq.Array(userIDs))
		if err != nil {
			return fmt.Errorf("batch set aff_rebate_rate_percent: %w", err)
		}
		return nil
	})
}

// nullableArg unwraps a *float64 into an interface{} suitable for SQL parameter
// binding: nil pointer → SQL NULL, non-nil → the float value.
func nullableArg(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}

func nullableInt64Arg(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

// ListUsersWithCustomSettings 列出有专属配置（自定义码或专属比例）的用户。
//
// 单一查询同时处理"无搜索"与"按邮箱/用户名模糊搜索"：
// 空 search 时拼接出的 LIKE 模式为 "%%"，匹配所有行；非空时按 ILIKE 子串匹配。
// 这避免了为两种情况维护两份 SQL 模板。
func (r *affiliateRepository) ListUsersWithCustomSettings(ctx context.Context, filter service.AffiliateAdminFilter) ([]service.AffiliateAdminEntry, int64, error) {
	page := filter.Page
	if page < 1 {
		page = 1
	}
	pageSize := filter.PageSize
	if pageSize <= 0 || pageSize > 200 {
		pageSize = 20
	}
	offset := (page - 1) * pageSize
	likePattern := "%" + strings.TrimSpace(filter.Search) + "%"

	const baseFrom = `
FROM user_affiliates ua
JOIN users u ON u.id = ua.user_id
WHERE (ua.aff_code_custom = true OR ua.aff_rebate_rate_percent IS NOT NULL)
  AND (u.email ILIKE $1 OR u.username ILIKE $1)`

	client := clientFromContext(ctx, r.client)

	total, err := scanInt64(ctx, client, "SELECT COUNT(*)"+baseFrom, likePattern)
	if err != nil {
		return nil, 0, fmt.Errorf("count affiliate admin entries: %w", err)
	}

	listQuery := `
SELECT ua.user_id,
       COALESCE(u.email, ''),
       COALESCE(u.username, ''),
       ua.aff_code,
       ua.aff_code_custom,
       ua.aff_rebate_rate_percent,
       ua.aff_count` + baseFrom + `
ORDER BY ua.updated_at DESC
LIMIT $2 OFFSET $3`

	rows, err := client.QueryContext(ctx, listQuery, likePattern, pageSize, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list affiliate admin entries: %w", err)
	}
	defer func() { _ = rows.Close() }()

	entries := make([]service.AffiliateAdminEntry, 0)
	for rows.Next() {
		var e service.AffiliateAdminEntry
		var rebate sql.NullFloat64
		if err := rows.Scan(&e.UserID, &e.Email, &e.Username, &e.AffCode,
			&e.AffCodeCustom, &rebate, &e.AffCount); err != nil {
			return nil, 0, err
		}
		if rebate.Valid {
			v := rebate.Float64
			e.AffRebateRatePercent = &v
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return entries, total, nil
}

// scanInt64 runs a query expected to return a single int64 column (e.g. COUNT).
func scanInt64(ctx context.Context, client affiliateQueryExecer, query string, args ...any) (int64, error) {
	rows, err := client.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, err
		}
		return 0, nil
	}
	var v int64
	if err := rows.Scan(&v); err != nil {
		return 0, err
	}
	return v, nil
}
