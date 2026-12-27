//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type affiliateTwoLevelRepoStub struct {
	AffiliateRepository
	summaries        map[int64]*AffiliateSummary
	codeOwners       map[string]int64
	bindErr          error
	bindBound        bool
	entries          []AffiliateAccrualEntry
	adminLots        []*AffiliateAdminRechargeLot
	accruedByPair    map[[2]int64]float64
	invitees         []AffiliateInvitee
	level2Invitees   []AffiliateInvitee
	level2Count      int
	clawbackOrderRes *AffiliateClawbackResult
	clawbackAdminRes *AffiliateClawbackResult
	clawbackOrder    []struct {
		orderID      int64
		refundAmount float64
		orderAmount  float64
	}
	clawbackAdmin []struct {
		userID       int64
		deductAmount float64
		adjustmentID int64
	}
}

func (r *affiliateTwoLevelRepoStub) EnsureUserAffiliate(_ context.Context, userID int64) (*AffiliateSummary, error) {
	if s, ok := r.summaries[userID]; ok {
		cp := *s
		return &cp, nil
	}
	return &AffiliateSummary{UserID: userID, AffCode: "AFF", CreatedAt: time.Now()}, nil
}

func (r *affiliateTwoLevelRepoStub) GetAffiliateByCode(_ context.Context, code string) (*AffiliateSummary, error) {
	userID, ok := r.codeOwners[code]
	if !ok {
		return nil, ErrAffiliateProfileNotFound
	}
	if s, ok := r.summaries[userID]; ok {
		cp := *s
		return &cp, nil
	}
	return &AffiliateSummary{UserID: userID, AffCode: code}, nil
}

func (r *affiliateTwoLevelRepoStub) BindInviter(context.Context, int64, int64) (bool, error) {
	return r.bindBound, r.bindErr
}

func (r *affiliateTwoLevelRepoStub) AccrueQuotas(_ context.Context, entries []AffiliateAccrualEntry, adminLot *AffiliateAdminRechargeLot) ([]float64, error) {
	// 模拟仓储在同一事务内按净累计返利截断单人上限（生产实现见 affiliate_repo.go）。
	applied := make([]float64, len(entries))
	for i, entry := range entries {
		amount := entry.Amount
		if entry.PerInviteeCap > 0 {
			existing := r.accruedByPair[[2]int64{entry.InviterID, entry.InviteeUserID}]
			if existing >= entry.PerInviteeCap {
				amount = 0
			} else if remaining := entry.PerInviteeCap - existing; amount > remaining {
				amount = remaining
			}
		}
		if amount <= 0 {
			continue
		}
		entryCopy := entry
		entryCopy.Amount = amount
		r.entries = append(r.entries, entryCopy)
		r.recordAccrued(entry, amount)
		applied[i] = amount
	}
	if adminLot != nil && len(r.entries) > 0 {
		cp := *adminLot
		r.adminLots = append(r.adminLots, &cp)
	}
	return applied, nil
}

func (r *affiliateTwoLevelRepoStub) GetAccruedRebateFromInvitee(_ context.Context, inviterID, inviteeUserID int64) (float64, error) {
	return r.accruedByPair[[2]int64{inviterID, inviteeUserID}], nil
}

// recordAccrued maintains the stub's running per-pair net accrual so the cap
// truncation in AccrueQuotas sees previous entries (mirrors the ledger SUM).
func (r *affiliateTwoLevelRepoStub) recordAccrued(entry AffiliateAccrualEntry, amount float64) {
	if r.accruedByPair == nil {
		r.accruedByPair = map[[2]int64]float64{}
	}
	r.accruedByPair[[2]int64{entry.InviterID, entry.InviteeUserID}] += amount
}

func (r *affiliateTwoLevelRepoStub) ClawbackForOrder(_ context.Context, orderID int64, refundAmount, orderAmount float64) (*AffiliateClawbackResult, error) {
	r.clawbackOrder = append(r.clawbackOrder, struct {
		orderID      int64
		refundAmount float64
		orderAmount  float64
	}{orderID: orderID, refundAmount: refundAmount, orderAmount: orderAmount})
	if r.clawbackOrderRes != nil {
		cp := *r.clawbackOrderRes
		return &cp, nil
	}
	return &AffiliateClawbackResult{}, nil
}

func (r *affiliateTwoLevelRepoStub) ClawbackForAdminDeduction(_ context.Context, userID int64, deductAmount float64, adjustmentID int64) (*AffiliateClawbackResult, error) {
	r.clawbackAdmin = append(r.clawbackAdmin, struct {
		userID       int64
		deductAmount float64
		adjustmentID int64
	}{userID: userID, deductAmount: deductAmount, adjustmentID: adjustmentID})
	if r.clawbackAdminRes != nil {
		cp := *r.clawbackAdminRes
		return &cp, nil
	}
	return &AffiliateClawbackResult{}, nil
}

func (r *affiliateTwoLevelRepoStub) ThawFrozenQuota(context.Context, int64) (float64, error) {
	return 0, nil
}

func (r *affiliateTwoLevelRepoStub) ListInvitees(context.Context, int64, int) ([]AffiliateInvitee, error) {
	return r.invitees, nil
}

func (r *affiliateTwoLevelRepoStub) ListLevel2Invitees(context.Context, int64, int) ([]AffiliateInvitee, error) {
	return r.level2Invitees, nil
}

func (r *affiliateTwoLevelRepoStub) CountLevel2Invitees(context.Context, int64) (int, error) {
	return r.level2Count, nil
}

func (r *affiliateTwoLevelRepoStub) TransferQuotaToBalance(context.Context, int64) (float64, float64, error) {
	panic("unexpected TransferQuotaToBalance call")
}

func (r *affiliateTwoLevelRepoStub) WithdrawQuota(context.Context, int64, float64, string) (*AffiliateWithdrawResult, error) {
	panic("unexpected WithdrawQuota call")
}

func (r *affiliateTwoLevelRepoStub) UpdateUserAffCode(context.Context, int64, string) error {
	panic("unexpected UpdateUserAffCode call")
}

func (r *affiliateTwoLevelRepoStub) ResetUserAffCode(context.Context, int64) (string, error) {
	panic("unexpected ResetUserAffCode call")
}

func (r *affiliateTwoLevelRepoStub) SetUserRebateRate(context.Context, int64, *float64) error {
	panic("unexpected SetUserRebateRate call")
}

func (r *affiliateTwoLevelRepoStub) BatchSetUserRebateRate(context.Context, []int64, *float64) error {
	panic("unexpected BatchSetUserRebateRate call")
}

func (r *affiliateTwoLevelRepoStub) ListUsersWithCustomSettings(context.Context, AffiliateAdminFilter) ([]AffiliateAdminEntry, int64, error) {
	panic("unexpected ListUsersWithCustomSettings call")
}

func (r *affiliateTwoLevelRepoStub) ListAffiliateInviteRecords(context.Context, AffiliateRecordFilter) ([]AffiliateInviteRecord, int64, error) {
	panic("unexpected ListAffiliateInviteRecords call")
}

func (r *affiliateTwoLevelRepoStub) ListAffiliateRebateRecords(context.Context, AffiliateRecordFilter) ([]AffiliateRebateRecord, int64, error) {
	panic("unexpected ListAffiliateRebateRecords call")
}

func (r *affiliateTwoLevelRepoStub) ListAffiliateTransferRecords(context.Context, AffiliateRecordFilter) ([]AffiliateTransferRecord, int64, error) {
	panic("unexpected ListAffiliateTransferRecords call")
}

func (r *affiliateTwoLevelRepoStub) GetAffiliateUserOverview(context.Context, int64) (*AffiliateUserOverview, error) {
	panic("unexpected GetAffiliateUserOverview call")
}

func affiliateTestSettingService(values map[string]string) *SettingService {
	return NewSettingService(&settingRepoStub{values: values}, nil)
}

func newTwoLevelFixture(t *testing.T) (*AffiliateService, *affiliateTwoLevelRepoStub) {
	t.Helper()
	now := time.Now()
	repo := &affiliateTwoLevelRepoStub{
		summaries: map[int64]*AffiliateSummary{
			1: {UserID: 1, AffCode: "GRAND", CreatedAt: now.Add(-2 * time.Hour)},
			2: {UserID: 2, AffCode: "DIRECT", InviterID: affiliatePtrInt64(1), CreatedAt: now.Add(-time.Hour)},
			3: {UserID: 3, AffCode: "USER", InviterID: affiliatePtrInt64(2), CreatedAt: now.Add(-30 * time.Minute)},
		},
		accruedByPair: map[[2]int64]float64{},
	}
	settings := affiliateTestSettingService(map[string]string{
		SettingKeyAffiliateEnabled:              "true",
		SettingKeyAffiliateRebateRate:           "20",
		SettingKeyAffiliateRebateRateLevel2:     "5",
		SettingKeyAffiliateRebateFreezeHours:    "0",
		SettingKeyAffiliateRebateDurationDays:   "0",
		SettingKeyAffiliateRebatePerInviteeCap:  "0",
		SettingKeyAffiliateAdminRechargeEnabled: "true",
	})
	return NewAffiliateService(repo, settings, nil, nil), repo
}

func affiliatePtrInt64(v int64) *int64 { return &v }

func TestAccrueInviteRebateForOrder_TwoLevel(t *testing.T) {
	t.Parallel()
	svc, repo := newTwoLevelFixture(t)
	orderID := int64(99)

	res, err := svc.AccrueInviteRebateForOrder(context.Background(), 3, 100, &orderID)
	require.NoError(t, err)
	require.InDelta(t, 20.0, res.Level1, 1e-9)
	require.InDelta(t, 5.0, res.Level2, 1e-9)
	require.InDelta(t, 25.0, res.Total, 1e-9)

	require.Len(t, repo.entries, 2)
	l1 := repo.entries[0]
	require.Equal(t, int64(2), l1.InviterID)
	require.Equal(t, int64(3), l1.InviteeUserID)
	require.InDelta(t, 20.0, l1.Amount, 1e-9)
	require.Equal(t, 1, l1.RebateLevel)
	require.Nil(t, l1.ViaUserID)
	require.Equal(t, AffiliateSourcePaymentOrder, l1.SourceType)
	require.NotNil(t, l1.SourceOrderID)
	require.Equal(t, orderID, *l1.SourceOrderID)

	l2 := repo.entries[1]
	require.Equal(t, int64(1), l2.InviterID)
	require.Equal(t, int64(3), l2.InviteeUserID)
	require.InDelta(t, 5.0, l2.Amount, 1e-9)
	require.Equal(t, 2, l2.RebateLevel)
	require.NotNil(t, l2.ViaUserID)
	require.Equal(t, int64(2), *l2.ViaUserID)
	require.Equal(t, AffiliateSourcePaymentOrder, l2.SourceType)
}

func TestAccrueInviteRebateForOrder_Level2DisabledByDefault(t *testing.T) {
	t.Parallel()
	svc, repo := newTwoLevelFixture(t)
	svc.settingService = affiliateTestSettingService(map[string]string{
		SettingKeyAffiliateEnabled:    "true",
		SettingKeyAffiliateRebateRate: "20",
	})
	orderID := int64(99)

	res, err := svc.AccrueInviteRebateForOrder(context.Background(), 3, 100, &orderID)
	require.NoError(t, err)
	require.InDelta(t, 20.0, res.Level1, 1e-9)
	require.Zero(t, res.Level2)
	require.Len(t, repo.entries, 1)
}

func TestAccrueInviteRebateForOrder_SkipsSelfReferralCycle(t *testing.T) {
	t.Parallel()
	now := time.Now()
	repo := &affiliateTwoLevelRepoStub{
		summaries: map[int64]*AffiliateSummary{
			1: {UserID: 1, AffCode: "A", InviterID: affiliatePtrInt64(2), CreatedAt: now},
			2: {UserID: 2, AffCode: "B", InviterID: affiliatePtrInt64(1), CreatedAt: now},
		},
		accruedByPair: map[[2]int64]float64{},
	}
	svc := NewAffiliateService(repo, affiliateTestSettingService(map[string]string{
		SettingKeyAffiliateEnabled:          "true",
		SettingKeyAffiliateRebateRate:       "20",
		SettingKeyAffiliateRebateRateLevel2: "5",
	}), nil, nil)

	// 用户 2 的邀请人 1 的邀请人又是 2（历史成环），二级受益人 G == X，应跳过二级。
	res, err := svc.AccrueInviteRebateForOrder(context.Background(), 2, 100, nil)
	require.NoError(t, err)
	require.InDelta(t, 20.0, res.Level1, 1e-9)
	require.Zero(t, res.Level2)
	require.Len(t, repo.entries, 1)
	require.Equal(t, 1, repo.entries[0].RebateLevel)
}

func TestAccrueInviteRebateForOrder_TruncatesByNetCap(t *testing.T) {
	t.Parallel()
	svc, repo := newTwoLevelFixture(t)
	svc.settingService = affiliateTestSettingService(map[string]string{
		SettingKeyAffiliateEnabled:             "true",
		SettingKeyAffiliateRebateRate:          "20",
		SettingKeyAffiliateRebateRateLevel2:    "5",
		SettingKeyAffiliateRebatePerInviteeCap: "12",
	})
	// 一级 (2,3) 已累计 10，剩余上限 2；二级 (1,3) 未累计，上限 12 截断为 5。
	repo.accruedByPair[[2]int64{2, 3}] = 10

	res, err := svc.AccrueInviteRebateForOrder(context.Background(), 3, 100, nil)
	require.NoError(t, err)
	require.InDelta(t, 2.0, res.Level1, 1e-9)
	require.InDelta(t, 5.0, res.Level2, 1e-9)
	require.Len(t, repo.entries, 2)
	require.InDelta(t, 2.0, repo.entries[0].Amount, 1e-9)
}

func TestAccrueInviteRebateForAdminRecharge_CreatesLotWithSourceRef(t *testing.T) {
	t.Parallel()
	svc, repo := newTwoLevelFixture(t)

	res, err := svc.AccrueInviteRebateForAdminRecharge(context.Background(), 3, 100, 55)
	require.NoError(t, err)
	require.InDelta(t, 25.0, res.Total, 1e-9)
	require.Len(t, repo.adminLots, 1)
	require.Equal(t, int64(3), repo.adminLots[0].UserID)
	require.Equal(t, int64(55), repo.adminLots[0].AdjustmentID)
	require.InDelta(t, 100.0, repo.adminLots[0].Amount, 1e-9)
	require.Len(t, repo.entries, 2)
	for _, entry := range repo.entries {
		require.Equal(t, AffiliateSourceAdminBalance, entry.SourceType)
		require.NotNil(t, entry.SourceRefID)
		require.Equal(t, int64(55), *entry.SourceRefID)
		require.Nil(t, entry.SourceOrderID)
	}
}

func TestAccrueInviteRebateForAdminRecharge_RequiresAdjustmentID(t *testing.T) {
	t.Parallel()
	svc, repo := newTwoLevelFixture(t)
	res, err := svc.AccrueInviteRebateForAdminRecharge(context.Background(), 3, 100, 0)
	require.NoError(t, err)
	require.Zero(t, res.Total)
	require.Empty(t, repo.entries)
	require.Empty(t, repo.adminLots)
}

func TestGetAffiliateDetail_DebtAndLevel2Fields(t *testing.T) {
	t.Parallel()
	now := time.Now()
	repo := &affiliateTwoLevelRepoStub{
		summaries: map[int64]*AffiliateSummary{
			7: {
				UserID:             7,
				AffCode:            "MYCODE",
				AffCount:           2,
				AffQuota:           -5.5,
				AffFrozenQuota:     10,
				AffHistoryQuota:    30,
				AffClawedBackQuota: 12.5,
				CreatedAt:          now,
			},
		},
		invitees:       []AffiliateInvitee{{UserID: 8, Email: "direct@example.com", Username: "direct", GrossRebate: 20, ClawedBackRebate: 5, TotalRebate: 15}},
		level2Invitees: []AffiliateInvitee{{UserID: 9, Email: "second@example.com", Username: "second", GrossRebate: 5, ClawedBackRebate: 1, TotalRebate: 4}},
		level2Count:    1,
		accruedByPair:  map[[2]int64]float64{},
	}
	svc := NewAffiliateService(repo, affiliateTestSettingService(map[string]string{
		SettingKeyAffiliateEnabled:          "true",
		SettingKeyAffiliateRebateRate:       "20",
		SettingKeyAffiliateRebateRateLevel2: "5",
	}), nil, nil)

	detail, err := svc.GetAffiliateDetail(context.Background(), 7)
	require.NoError(t, err)
	require.InDelta(t, 0.0, detail.AffQuota, 1e-9)
	require.InDelta(t, 5.5, detail.AffDebtQuota, 1e-9)
	require.InDelta(t, 10.0, detail.AffFrozenQuota, 1e-9)
	require.InDelta(t, 30.0, detail.AffHistoryQuota, 1e-9)
	require.InDelta(t, 12.5, detail.AffClawedBackQuota, 1e-9)
	require.Equal(t, 1, detail.AffLevel2Count)
	require.Len(t, detail.Level2Invitees, 1)
	require.Equal(t, "s***@e***.com", detail.Level2Invitees[0].Email)
	require.InDelta(t, 20.0, detail.EffectiveRebateRatePercent, 1e-9)
	require.InDelta(t, 5.0, detail.EffectiveRebateRateLevel2Percent, 1e-9)
}

func TestBindInviterByCode_PropagatesCycleError(t *testing.T) {
	t.Parallel()
	repo := &affiliateTwoLevelRepoStub{
		summaries: map[int64]*AffiliateSummary{
			1: {UserID: 1, AffCode: "ABCD"},
			2: {UserID: 2, AffCode: "EFGH"},
		},
		codeOwners: map[string]int64{"ABCD": 1},
		bindErr:    ErrAffiliateInviteCycle,
	}
	svc := NewAffiliateService(repo, affiliateTestSettingService(map[string]string{
		SettingKeyAffiliateEnabled: "true",
	}), nil, nil)

	err := svc.BindInviterByCode(context.Background(), 2, "ABCD")
	require.ErrorIs(t, err, ErrAffiliateInviteCycle)
}

func TestClawbackInviteRebateForOrder_PassesThroughAndClampsRefund(t *testing.T) {
	t.Parallel()
	repo := &affiliateTwoLevelRepoStub{
		summaries:        map[int64]*AffiliateSummary{},
		accruedByPair:    map[[2]int64]float64{},
		clawbackOrderRes: &AffiliateClawbackResult{Level1: 10, Level2: 2.5, Total: 12.5},
	}
	svc := NewAffiliateService(repo, nil, nil, nil)

	res, err := svc.ClawbackInviteRebateForOrder(context.Background(), 88, 120, 100)
	require.NoError(t, err)
	require.InDelta(t, 12.5, res.Total, 1e-9)
	require.Len(t, repo.clawbackOrder, 1)
	require.Equal(t, int64(88), repo.clawbackOrder[0].orderID)
	require.InDelta(t, 100.0, repo.clawbackOrder[0].refundAmount, 1e-9, "refund must be clamped to order amount")
	require.InDelta(t, 100.0, repo.clawbackOrder[0].orderAmount, 1e-9)
}

func TestClawbackInviteRebateForAdminDeduction_PassesThrough(t *testing.T) {
	t.Parallel()
	repo := &affiliateTwoLevelRepoStub{
		summaries:        map[int64]*AffiliateSummary{},
		accruedByPair:    map[[2]int64]float64{},
		clawbackAdminRes: &AffiliateClawbackResult{Level1: 5, Total: 5},
	}
	svc := NewAffiliateService(repo, nil, nil, nil)

	res, err := svc.ClawbackInviteRebateForAdminDeduction(context.Background(), 7, 50, 123)
	require.NoError(t, err)
	require.InDelta(t, 5.0, res.Total, 1e-9)
	require.Len(t, repo.clawbackAdmin, 1)
	require.Equal(t, int64(7), repo.clawbackAdmin[0].userID)
	require.InDelta(t, 50.0, repo.clawbackAdmin[0].deductAmount, 1e-9)
	require.Equal(t, int64(123), repo.clawbackAdmin[0].adjustmentID)
}

func TestAccrueInviteRebateForRedeem_TagsSourceRef(t *testing.T) {
	t.Parallel()
	svc, repo := newTwoLevelFixture(t)
	codeID := int64(77)

	res, err := svc.AccrueInviteRebateForRedeem(context.Background(), 3, 100, &codeID)
	require.NoError(t, err)
	require.InDelta(t, 25.0, res.Total, 1e-9)
	require.Len(t, repo.entries, 2)
	for _, entry := range repo.entries {
		require.Equal(t, AffiliateSourceRedeemCode, entry.SourceType)
		require.NotNil(t, entry.SourceRefID)
		require.Equal(t, codeID, *entry.SourceRefID)
		require.Nil(t, entry.SourceOrderID)
	}
}

func TestSettingService_AffiliateRebateRateLevel2(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	svc := affiliateTestSettingService(map[string]string{})
	require.Zero(t, svc.GetAffiliateRebateRateLevel2Percent(ctx), "missing key must default to 0")

	svc = affiliateTestSettingService(map[string]string{SettingKeyAffiliateRebateRateLevel2: "5"})
	require.InDelta(t, 5.0, svc.GetAffiliateRebateRateLevel2Percent(ctx), 1e-9)

	// 一级默认 20%，二级 150% 先 clamp 到 100%，再联合限制为 80%。
	svc = affiliateTestSettingService(map[string]string{SettingKeyAffiliateRebateRateLevel2: "150"})
	require.InDelta(t, 80.0, svc.GetAffiliateRebateRateLevel2Percent(ctx), 1e-9)

	svc = affiliateTestSettingService(map[string]string{SettingKeyAffiliateRebateRateLevel2: "bad"})
	require.Zero(t, svc.GetAffiliateRebateRateLevel2Percent(ctx))
}
