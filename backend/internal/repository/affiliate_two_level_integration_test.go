//go:build integration

package repository

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func mustCreateAffiliatePaymentOrder(t *testing.T, ctx context.Context, client *dbent.Client, userID int64, amount float64) int64 {
	t.Helper()
	rows, err := client.QueryContext(ctx, `
INSERT INTO payment_orders (user_id, amount, pay_amount, expires_at, created_at, updated_at)
VALUES ($1, $2, $2, NOW() + INTERVAL '1 hour', NOW(), NOW())
RETURNING id`, userID, amount)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	require.True(t, rows.Next())
	var id int64
	require.NoError(t, rows.Scan(&id))
	require.NoError(t, rows.Err())
	return id
}

func mustCreateAffiliateTestUser(t *testing.T, client *dbent.Client, label string) *service.User {
	t.Helper()
	return mustCreateUser(t, client, &service.User{
		Email:        fmt.Sprintf("affiliate-two-level-%s-%d@example.com", label, time.Now().UnixNano()),
		PasswordHash: "hash",
		Role:         service.RoleUser,
		Status:       service.StatusActive,
		Concurrency:  5,
	})
}

func TestAffiliateRepository_BindInviterRejectsCycle(t *testing.T) {
	ctx := context.Background()
	tx := testEntTx(t)
	txCtx := dbent.NewTxContext(ctx, tx)
	client := tx.Client()
	repo := NewAffiliateRepository(client, integrationDB)

	a := mustCreateAffiliateTestUser(t, client, "a")
	b := mustCreateAffiliateTestUser(t, client, "b")
	c := mustCreateAffiliateTestUser(t, client, "c")

	_, err := repo.EnsureUserAffiliate(txCtx, a.ID)
	require.NoError(t, err)
	_, err = repo.EnsureUserAffiliate(txCtx, b.ID)
	require.NoError(t, err)
	_, err = repo.EnsureUserAffiliate(txCtx, c.ID)
	require.NoError(t, err)

	bound, err := repo.BindInviter(txCtx, b.ID, a.ID)
	require.NoError(t, err)
	require.True(t, bound)
	bound, err = repo.BindInviter(txCtx, c.ID, b.ID)
	require.NoError(t, err)
	require.True(t, bound)

	// A -> C 会形成 A -> C -> B -> A 环。
	_, err = repo.BindInviter(txCtx, a.ID, c.ID)
	require.ErrorIs(t, err, service.ErrAffiliateInviteCycle)

	// 直接互绑也应被拒绝（A 尚未绑定，尝试绑定 B 会形成 B -> A -> B）。
	_, err = repo.BindInviter(txCtx, a.ID, b.ID)
	require.ErrorIs(t, err, service.ErrAffiliateInviteCycle)
}

func TestAffiliateRepository_TwoLevelAccrualAndOrderClawback(t *testing.T) {
	ctx := context.Background()
	tx := testEntTx(t)
	txCtx := dbent.NewTxContext(ctx, tx)
	client := tx.Client()
	repo := NewAffiliateRepository(client, integrationDB)

	grand := mustCreateAffiliateTestUser(t, client, "grand")
	direct := mustCreateAffiliateTestUser(t, client, "direct")
	invitee := mustCreateAffiliateTestUser(t, client, "invitee")

	for _, uid := range []int64{grand.ID, direct.ID, invitee.ID} {
		_, err := repo.EnsureUserAffiliate(txCtx, uid)
		require.NoError(t, err)
	}
	bound, err := repo.BindInviter(txCtx, direct.ID, grand.ID)
	require.NoError(t, err)
	require.True(t, bound)
	bound, err = repo.BindInviter(txCtx, invitee.ID, direct.ID)
	require.NoError(t, err)
	require.True(t, bound)

	orderID := mustCreateAffiliatePaymentOrder(t, txCtx, client, invitee.ID, 100)
	via := direct.ID
	applied, err := repo.AccrueQuotas(txCtx, []service.AffiliateAccrualEntry{
		{
			InviterID:     direct.ID,
			InviteeUserID: invitee.ID,
			Amount:        20,
			SourceOrderID: &orderID,
			SourceType:    service.AffiliateSourcePaymentOrder,
			RebateLevel:   1,
		},
		{
			InviterID:     grand.ID,
			InviteeUserID: invitee.ID,
			Amount:        5,
			SourceOrderID: &orderID,
			SourceType:    service.AffiliateSourcePaymentOrder,
			RebateLevel:   2,
			ViaUserID:     &via,
		},
	}, nil)
	require.NoError(t, err)
	require.Equal(t, []float64{20, 5}, applied)

	// 部分退款 50%：一级扣 10，二级扣 2.5。
	res, err := repo.ClawbackForOrder(txCtx, orderID, 50, 100)
	require.NoError(t, err)
	require.InDelta(t, 10.0, res.Level1, 1e-9)
	require.InDelta(t, 2.5, res.Level2, 1e-9)
	require.InDelta(t, 12.5, res.Total, 1e-9)

	require.InDelta(t, 10.0, querySingleFloat(t, txCtx, client,
		"SELECT aff_quota::double precision FROM user_affiliates WHERE user_id = $1", direct.ID), 1e-9)
	require.InDelta(t, 2.5, querySingleFloat(t, txCtx, client,
		"SELECT aff_quota::double precision FROM user_affiliates WHERE user_id = $1", grand.ID), 1e-9)
	require.InDelta(t, 10.0, querySingleFloat(t, txCtx, client,
		"SELECT aff_clawed_back_quota::double precision FROM user_affiliates WHERE user_id = $1", direct.ID), 1e-9)
	require.InDelta(t, 20.0, querySingleFloat(t, txCtx, client,
		"SELECT aff_history_quota::double precision FROM user_affiliates WHERE user_id = $1", direct.ID), 1e-9)

	// 净额查询必须按 accrue + 负数 clawback 汇总：累计 20 - 已扣回 10 = 净 10。
	netAccrued, err := repo.GetAccruedRebateFromInvitee(txCtx, direct.ID, invitee.ID)
	require.NoError(t, err)
	require.InDelta(t, 10.0, netAccrued, 1e-9)
	inviteRecords, invTotal, err := repo.ListAffiliateInviteRecords(txCtx, service.AffiliateRecordFilter{
		Search: invitee.Email, Page: 1, PageSize: 10,
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, invTotal)
	require.Len(t, inviteRecords, 1)
	require.InDelta(t, 20.0, inviteRecords[0].GrossRebate, 1e-9)
	require.InDelta(t, 10.0, inviteRecords[0].ClawedBackRebate, 1e-9)
	require.InDelta(t, 10.0, inviteRecords[0].TotalRebate, 1e-9)

	// 重复同一退款比例必须幂等，不再扣减。
	res, err = repo.ClawbackForOrder(txCtx, orderID, 50, 100)
	require.NoError(t, err)
	require.Zero(t, res.Total)
	require.InDelta(t, 10.0, querySingleFloat(t, txCtx, client,
		"SELECT aff_quota::double precision FROM user_affiliates WHERE user_id = $1", direct.ID), 1e-9)

	// 累计退款 100%（第二次再退 50%）：扣完剩余返利。refundAmount 为累计已退款金额。
	res, err = repo.ClawbackForOrder(txCtx, orderID, 100, 100)
	require.NoError(t, err)
	require.InDelta(t, 10.0, res.Level1, 1e-9)
	require.InDelta(t, 2.5, res.Level2, 1e-9)
	require.InDelta(t, 0.0, querySingleFloat(t, txCtx, client,
		"SELECT aff_quota::double precision FROM user_affiliates WHERE user_id = $1", direct.ID), 1e-9)
	require.InDelta(t, 0.0, querySingleFloat(t, txCtx, client,
		"SELECT aff_quota::double precision FROM user_affiliates WHERE user_id = $1", grand.ID), 1e-9)

	// 完全扣回后净额为 0，不再计入“已产生返利的邀请人数”，且上限额度释放。
	netAccrued, err = repo.GetAccruedRebateFromInvitee(txCtx, direct.ID, invitee.ID)
	require.NoError(t, err)
	require.InDelta(t, 0.0, netAccrued, 1e-9)
	overview, err := repo.GetAffiliateUserOverview(txCtx, direct.ID)
	require.NoError(t, err)
	require.Equal(t, 0, overview.RebatedInviteeCount)
	require.InDelta(t, 20.0, overview.ClawedBackQuota, 1e-9)
	capApplied, err := repo.AccrueQuotas(txCtx, []service.AffiliateAccrualEntry{{
		InviterID:     direct.ID,
		InviteeUserID: invitee.ID,
		Amount:        20,
		SourceType:    service.AffiliateSourceLegacy,
		RebateLevel:   1,
		PerInviteeCap: 15,
	}}, nil)
	require.NoError(t, err)
	require.Equal(t, []float64{15}, capApplied, "cap must be enforced against net accrued inside tx")

	// 二级邀请名单：grand 的二级名单是 invitee，累计 5 / 已扣回 5 / 净额 0。
	level2Invitees, err := repo.ListLevel2Invitees(txCtx, grand.ID, 100)
	require.NoError(t, err)
	require.Len(t, level2Invitees, 1)
	require.Equal(t, invitee.ID, level2Invitees[0].UserID)
	require.InDelta(t, 5.0, level2Invitees[0].GrossRebate, 1e-9)
	require.InDelta(t, 5.0, level2Invitees[0].ClawedBackRebate, 1e-9)
	require.InDelta(t, 0.0, level2Invitees[0].TotalRebate, 1e-9)
	count, err := repo.CountLevel2Invitees(txCtx, grand.ID)
	require.NoError(t, err)
	require.Equal(t, 1, count)
}

func TestAffiliateRepository_OrderClawback_DebtAndFrozen(t *testing.T) {
	ctx := context.Background()
	tx := testEntTx(t)
	txCtx := dbent.NewTxContext(ctx, tx)
	client := tx.Client()
	repo := NewAffiliateRepository(client, integrationDB)

	inviter := mustCreateAffiliateTestUser(t, client, "debt-inviter")
	invitee := mustCreateAffiliateTestUser(t, client, "debt-invitee")
	_, err := repo.EnsureUserAffiliate(txCtx, inviter.ID)
	require.NoError(t, err)
	_, err = repo.EnsureUserAffiliate(txCtx, invitee.ID)
	require.NoError(t, err)

	// 1) 冻结期返利：退款先冲减冻结额度，之后解冻不能再解冻出已扣回金额。
	frozenOrderID := mustCreateAffiliatePaymentOrder(t, txCtx, client, invitee.ID, 100)
	applied, err := repo.AccrueQuotas(txCtx, []service.AffiliateAccrualEntry{{
		InviterID:     inviter.ID,
		InviteeUserID: invitee.ID,
		Amount:        20,
		FreezeHours:   24,
		SourceOrderID: &frozenOrderID,
		SourceType:    service.AffiliateSourcePaymentOrder,
		RebateLevel:   1,
	}}, nil)
	require.NoError(t, err)
	require.Equal(t, []float64{20}, applied)
	require.InDelta(t, 20.0, querySingleFloat(t, txCtx, client,
		"SELECT aff_frozen_quota::double precision FROM user_affiliates WHERE user_id = $1", inviter.ID), 1e-9)

	res, err := repo.ClawbackForOrder(txCtx, frozenOrderID, 100, 100)
	require.NoError(t, err)
	require.InDelta(t, 20.0, res.Total, 1e-9)
	require.InDelta(t, 0.0, querySingleFloat(t, txCtx, client,
		"SELECT aff_frozen_quota::double precision FROM user_affiliates WHERE user_id = $1", inviter.ID), 1e-9)
	require.InDelta(t, 0.0, querySingleFloat(t, txCtx, client,
		"SELECT aff_quota::double precision FROM user_affiliates WHERE user_id = $1", inviter.ID), 1e-9)

	// 模拟时间到达后解冻：已扣回的冻结返利不应再变成可用额度。
	_, err = client.ExecContext(txCtx, `
UPDATE user_affiliate_ledger
SET frozen_until = NOW() - INTERVAL '1 hour'
WHERE user_id = $1 AND action IN ('accrue', 'clawback') AND frozen_until IS NOT NULL`, inviter.ID)
	require.NoError(t, err)
	thawed, err := repo.ThawFrozenQuota(txCtx, inviter.ID)
	require.NoError(t, err)
	require.InDelta(t, 0.0, thawed, 1e-9)
	require.InDelta(t, 0.0, querySingleFloat(t, txCtx, client,
		"SELECT aff_quota::double precision FROM user_affiliates WHERE user_id = $1", inviter.ID), 1e-9)

	// 2) 返利已转走（aff_quota 为 0）后退款：只扣返利额度，形成负额度欠款，不动主余额。
	_, err = client.ExecContext(txCtx, `UPDATE users SET balance = 77 WHERE id = $1`, inviter.ID)
	require.NoError(t, err)
	debtOrderID := mustCreateAffiliatePaymentOrder(t, txCtx, client, invitee.ID, 100)
	applied, err = repo.AccrueQuotas(txCtx, []service.AffiliateAccrualEntry{{
		InviterID:     inviter.ID,
		InviteeUserID: invitee.ID,
		Amount:        20,
		SourceOrderID: &debtOrderID,
		SourceType:    service.AffiliateSourcePaymentOrder,
		RebateLevel:   1,
	}}, nil)
	require.NoError(t, err)
	require.Equal(t, []float64{20}, applied)
	// 模拟用户把返利转走：可用额度清零，主余额保持 77。
	_, err = client.ExecContext(txCtx, `UPDATE user_affiliates SET aff_quota = 0 WHERE user_id = $1`, inviter.ID)
	require.NoError(t, err)

	res, err = repo.ClawbackForOrder(txCtx, debtOrderID, 100, 100)
	require.NoError(t, err)
	require.InDelta(t, 20.0, res.Total, 1e-9)
	require.InDelta(t, -20.0, querySingleFloat(t, txCtx, client,
		"SELECT aff_quota::double precision FROM user_affiliates WHERE user_id = $1", inviter.ID), 1e-9)
	require.InDelta(t, 77.0, querySingleFloat(t, txCtx, client,
		"SELECT balance::double precision FROM users WHERE id = $1", inviter.ID), 1e-9)
}

func TestAffiliateRepository_OrderClawback_SkipsLegacyAccrual(t *testing.T) {
	ctx := context.Background()
	tx := testEntTx(t)
	txCtx := dbent.NewTxContext(ctx, tx)
	client := tx.Client()
	repo := NewAffiliateRepository(client, integrationDB)

	inviter := mustCreateAffiliateTestUser(t, client, "legacy-inviter")
	invitee := mustCreateAffiliateTestUser(t, client, "legacy-invitee")
	_, err := repo.EnsureUserAffiliate(txCtx, inviter.ID)
	require.NoError(t, err)
	_, err = repo.EnsureUserAffiliate(txCtx, invitee.ID)
	require.NoError(t, err)

	orderID := mustCreateAffiliatePaymentOrder(t, txCtx, client, invitee.ID, 100)
	// 升级前的历史流水：默认 rebate_level=1、source_type='legacy'。
	_, err = client.ExecContext(txCtx, `
INSERT INTO user_affiliate_ledger (user_id, action, amount, source_user_id, source_order_id, created_at, updated_at)
VALUES ($1, 'accrue', 20, $2, $3, NOW(), NOW())`, inviter.ID, invitee.ID, orderID)
	require.NoError(t, err)
	_, err = client.ExecContext(txCtx, `
UPDATE user_affiliates
SET aff_quota = 20, aff_history_quota = 20
WHERE user_id = $1`, inviter.ID)
	require.NoError(t, err)

	res, err := repo.ClawbackForOrder(txCtx, orderID, 100, 100)
	require.NoError(t, err)
	require.Zero(t, res.Total)
	require.InDelta(t, 20.0, querySingleFloat(t, txCtx, client,
		"SELECT aff_quota::double precision FROM user_affiliates WHERE user_id = $1", inviter.ID), 1e-9)
}

func TestAffiliateRepository_AdminDeductionClawbackFIFO(t *testing.T) {
	ctx := context.Background()
	tx := testEntTx(t)
	txCtx := dbent.NewTxContext(ctx, tx)
	client := tx.Client()
	repo := NewAffiliateRepository(client, integrationDB)

	grand := mustCreateAffiliateTestUser(t, client, "admin-grand")
	direct := mustCreateAffiliateTestUser(t, client, "admin-direct")
	user := mustCreateAffiliateTestUser(t, client, "admin-user")
	for _, uid := range []int64{grand.ID, direct.ID, user.ID} {
		_, err := repo.EnsureUserAffiliate(txCtx, uid)
		require.NoError(t, err)
	}
	bound, err := repo.BindInviter(txCtx, direct.ID, grand.ID)
	require.NoError(t, err)
	require.True(t, bound)
	bound, err = repo.BindInviter(txCtx, user.ID, direct.ID)
	require.NoError(t, err)
	require.True(t, bound)

	via := direct.ID
	accrueAdminLot := func(adjustmentID int64) {
		ref := adjustmentID
		applied, err := repo.AccrueQuotas(txCtx, []service.AffiliateAccrualEntry{
			{
				InviterID:     direct.ID,
				InviteeUserID: user.ID,
				Amount:        20,
				SourceType:    service.AffiliateSourceAdminBalance,
				SourceRefID:   &ref,
				RebateLevel:   1,
			},
			{
				InviterID:     grand.ID,
				InviteeUserID: user.ID,
				Amount:        5,
				SourceType:    service.AffiliateSourceAdminBalance,
				SourceRefID:   &ref,
				RebateLevel:   2,
				ViaUserID:     &via,
			},
		}, &service.AffiliateAdminRechargeLot{UserID: user.ID, AdjustmentID: adjustmentID, Amount: 100})
		require.NoError(t, err)
		require.Equal(t, []float64{20, 5}, applied)
	}
	accrueAdminLot(101)
	accrueAdminLot(102)

	// 管理员扣减 150：先冲完 101 批次（20 + 5），再冲 102 批次的一半（10 + 2.5）。
	res, err := repo.ClawbackForAdminDeduction(txCtx, user.ID, 150, 201)
	require.NoError(t, err)
	require.InDelta(t, 30.0, res.Level1, 1e-9)
	require.InDelta(t, 7.5, res.Level2, 1e-9)
	require.InDelta(t, 37.5, res.Total, 1e-9)
	require.InDelta(t, 10.0, querySingleFloat(t, txCtx, client,
		"SELECT aff_quota::double precision FROM user_affiliates WHERE user_id = $1", direct.ID), 1e-9)
	require.InDelta(t, 2.5, querySingleFloat(t, txCtx, client,
		"SELECT aff_quota::double precision FROM user_affiliates WHERE user_id = $1", grand.ID), 1e-9)
	require.InDelta(t, 50.0, querySingleFloat(t, txCtx, client,
		"SELECT remaining_amount::double precision FROM user_affiliate_admin_recharge_lots WHERE adjustment_id = 102"), 1e-9)

	// 同一扣减记录重复调用必须幂等。
	res, err = repo.ClawbackForAdminDeduction(txCtx, user.ID, 150, 201)
	require.NoError(t, err)
	require.Zero(t, res.Total)
	require.InDelta(t, 10.0, querySingleFloat(t, txCtx, client,
		"SELECT aff_quota::double precision FROM user_affiliates WHERE user_id = $1", direct.ID), 1e-9)

	// 再扣 50：冲完 102 批次剩余一半。
	res, err = repo.ClawbackForAdminDeduction(txCtx, user.ID, 50, 202)
	require.NoError(t, err)
	require.InDelta(t, 10.0, res.Level1, 1e-9)
	require.InDelta(t, 2.5, res.Level2, 1e-9)
	require.InDelta(t, 0.0, querySingleFloat(t, txCtx, client,
		"SELECT aff_quota::double precision FROM user_affiliates WHERE user_id = $1", direct.ID), 1e-9)
	require.InDelta(t, 0.0, querySingleFloat(t, txCtx, client,
		"SELECT aff_quota::double precision FROM user_affiliates WHERE user_id = $1", grand.ID), 1e-9)
}

// TestAffiliateRepository_ApplyClawbackEventKeyIdempotent verifies that a
// repeated clawback for the same event_key does not deduct quota twice and
// returns 0 on the second call (no ledger row, no quota change).
func TestAffiliateRepository_ApplyClawbackEventKeyIdempotent(t *testing.T) {
	ctx := context.Background()
	tx := testEntTx(t)
	txCtx := dbent.NewTxContext(ctx, tx)
	client := tx.Client()
	repo := NewAffiliateRepository(client, integrationDB).(*affiliateRepository)

	user := mustCreateAffiliateTestUser(t, client, "clawback-idem")
	if _, err := repo.EnsureUserAffiliate(txCtx, user.ID); err != nil {
		t.Fatalf("ensure affiliate: %v", err)
	}
	if _, err := client.ExecContext(txCtx, `
INSERT INTO user_affiliate_ledger (user_id, action, amount, source_user_id, rebate_level, source_type, created_at, updated_at)
VALUES ($1, 'accrue', 20, $1, 1, 'payment_order', NOW(), NOW())`, user.ID); err != nil {
		t.Fatalf("seed accrue: %v", err)
	}
	if _, err := client.ExecContext(txCtx, `UPDATE user_affiliates SET aff_quota = 20, aff_history_quota = 20 WHERE user_id = $1`, user.ID); err != nil {
		t.Fatalf("seed quota: %v", err)
	}

	// ledger.source_order_id 有外键约束：必须建真实支付订单而非虚构 ID。
	sourceOrderID := mustCreateAffiliatePaymentOrder(t, ctx, client, user.ID, 100)
	source := affiliateClawbackSource{
		SourceType:    service.AffiliateSourcePaymentOrder,
		SourceOrderID: &sourceOrderID,
		SourceUserID:  &user.ID,
		RebateLevel:   1,
	}
	first, err := repo.applyClawback(txCtx, client, user.ID, 10, false, sql.NullTime{}, source, "idem-test:1:1:10.00000000")
	require.NoError(t, err)
	require.InDelta(t, 10.0, first, 1e-9)
	require.InDelta(t, 10.0, querySingleFloat(t, txCtx, client, "SELECT aff_quota::double precision FROM user_affiliates WHERE user_id = $1", user.ID), 1e-9)

	second, err := repo.applyClawback(txCtx, client, user.ID, 10, false, sql.NullTime{}, source, "idem-test:1:1:10.00000000")
	require.NoError(t, err)
	require.Zero(t, second, "repeated event_key must not claw back again")
	require.InDelta(t, 10.0, querySingleFloat(t, txCtx, client, "SELECT aff_quota::double precision FROM user_affiliates WHERE user_id = $1", user.ID), 1e-9,
		"quota must not change on repeated event_key")
	require.InDelta(t, 10.0, querySingleFloat(t, txCtx, client, "SELECT aff_clawed_back_quota::double precision FROM user_affiliates WHERE user_id = $1", user.ID), 1e-9)
}
