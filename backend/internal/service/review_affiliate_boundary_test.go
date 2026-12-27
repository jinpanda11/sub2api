//go:build unit

package service

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestReviewAffiliateCombinedRateWithCustomOverrideMustNotExceedBase shows that
// a per-user level-1 override can push level1 + level2 above 100% of the
// recharge, because the joint 100% cap only compares global rates.
// EXPECTED TO FAIL until level2 is clamped against the inviter's effective
// level-1 rate (or custom rate + global level2 is validated).
func TestReviewAffiliateCombinedRateWithCustomOverrideMustNotExceedBase(t *testing.T) {
	svc, repo := newTwoLevelFixture(t)
	svc.settingService = affiliateTestSettingService(map[string]string{
		SettingKeyAffiliateEnabled:          "true",
		SettingKeyAffiliateRebateRate:       "20",
		SettingKeyAffiliateRebateRateLevel2: "30",
	})
	custom := 90.0
	repo.summaries[2].AffRebateRatePercent = &custom
	orderID := int64(99)

	res, err := svc.AccrueInviteRebateForOrder(context.Background(), 3, 100, &orderID)
	require.NoError(t, err)
	require.InDelta(t, 90.0, res.Level1, 1e-9)
	// Level-2 is clamped against the inviter's effective (custom) level-1 rate so
	// the combined rebate never exceeds 100% of the recharge: 30% is capped at 10%.
	require.InDelta(t, 10.0, res.Level2, 1e-9)
	require.LessOrEqual(t, res.Total, 100.0+1e-9,
		"combined level1+level2 rebate must not exceed the base recharge amount")
}

func TestReviewAffiliateLevel2SettingBoundaries(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		values map[string]string
		want   float64
	}{
		{"joint clamp", map[string]string{SettingKeyAffiliateRebateRate: "80", SettingKeyAffiliateRebateRateLevel2: "40"}, 20},
		{"joint clamp to zero", map[string]string{SettingKeyAffiliateRebateRate: "100", SettingKeyAffiliateRebateRateLevel2: "30"}, 0},
		{"level2 max clamp", map[string]string{SettingKeyAffiliateRebateRate: "0", SettingKeyAffiliateRebateRateLevel2: "150"}, 100},
		{"negative", map[string]string{SettingKeyAffiliateRebateRate: "20", SettingKeyAffiliateRebateRateLevel2: "-5"}, 0},
		{"nan", map[string]string{SettingKeyAffiliateRebateRate: "20", SettingKeyAffiliateRebateRateLevel2: "NaN"}, 0},
		{"inf", map[string]string{SettingKeyAffiliateRebateRate: "20", SettingKeyAffiliateRebateRateLevel2: "Inf"}, 0},
		{"malformed", map[string]string{SettingKeyAffiliateRebateRate: "20", SettingKeyAffiliateRebateRateLevel2: "abc"}, 0},
		{"missing", map[string]string{SettingKeyAffiliateRebateRate: "20"}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := affiliateTestSettingService(tc.values)
			require.InDelta(t, tc.want, svc.GetAffiliateRebateRateLevel2Percent(ctx), 1e-9)
		})
	}
}

func TestReviewAffiliateNoGrandInviterOnlyLevel1(t *testing.T) {
	svc, repo := newTwoLevelFixture(t)
	repo.summaries[2].InviterID = nil
	orderID := int64(99)

	res, err := svc.AccrueInviteRebateForOrder(context.Background(), 3, 100, &orderID)
	require.NoError(t, err)
	require.InDelta(t, 20.0, res.Level1, 1e-9)
	require.Zero(t, res.Level2)
	require.Len(t, repo.entries, 1)
	require.Equal(t, int64(2), repo.entries[0].InviterID)
}

func TestReviewAffiliateInvalidBaseAmountsProduceNoEntries(t *testing.T) {
	for _, amount := range []float64{0, -1, -100, math.NaN(), math.Inf(1), math.Inf(-1)} {
		svc, repo := newTwoLevelFixture(t)
		orderID := int64(99)
		res, err := svc.AccrueInviteRebateForOrder(context.Background(), 3, amount, &orderID)
		require.NoError(t, err)
		require.Zero(t, res.Total)
		require.Empty(t, repo.entries)
		require.Empty(t, repo.adminLots)
		res, err = svc.AccrueInviteRebateForAdminRecharge(context.Background(), 3, amount, 55)
		require.NoError(t, err)
		require.Zero(t, res.Total)
		require.Empty(t, repo.entries)
		require.Empty(t, repo.adminLots)
	}
}

func TestReviewAffiliateExpiredDurationSkipsRebate(t *testing.T) {
	svc, repo := newTwoLevelFixture(t)
	svc.settingService = affiliateTestSettingService(map[string]string{
		SettingKeyAffiliateEnabled:              "true",
		SettingKeyAffiliateRebateRate:           "20",
		SettingKeyAffiliateRebateRateLevel2:     "5",
		SettingKeyAffiliateRebateDurationDays:   "1",
		SettingKeyAffiliateRebateFreezeHours:    "0",
		SettingKeyAffiliateAdminRechargeEnabled: "true",
	})
	repo.summaries[3].CreatedAt = time.Now().Add(-48 * time.Hour)
	orderID := int64(99)

	res, err := svc.AccrueInviteRebateForOrder(context.Background(), 3, 100, &orderID)
	require.NoError(t, err)
	require.Zero(t, res.Total)
	require.Empty(t, repo.entries)
}

func TestReviewAffiliateClawbackInvalidInputsDoNotCallRepo(t *testing.T) {
	repo := &affiliateTwoLevelRepoStub{
		summaries:     map[int64]*AffiliateSummary{},
		accruedByPair: map[[2]int64]float64{},
	}
	svc := NewAffiliateService(repo, nil, nil, nil)
	ctx := context.Background()

	for _, tc := range []struct {
		orderID      int64
		refundAmount float64
		orderAmount  float64
	}{
		{0, 50, 100},
		{1, math.NaN(), 100},
		{1, math.Inf(1), 100},
		{1, 50, math.NaN()},
		{1, 50, 0},
		{1, -1, 100},
	} {
		res, err := svc.ClawbackInviteRebateForOrder(ctx, tc.orderID, tc.refundAmount, tc.orderAmount)
		require.NoError(t, err)
		require.Zero(t, res.Total)
	}
	require.Empty(t, repo.clawbackOrder)

	for _, tc := range []struct {
		userID       int64
		deductAmount float64
		adjustmentID int64
	}{
		{0, 10, 5},
		{1, math.NaN(), 5},
		{1, math.Inf(1), 5},
		{1, 10, 0},
		{1, -1, 5},
	} {
		res, err := svc.ClawbackInviteRebateForAdminDeduction(ctx, tc.userID, tc.deductAmount, tc.adjustmentID)
		require.NoError(t, err)
		require.Zero(t, res.Total)
	}
	require.Empty(t, repo.clawbackAdmin)
}

func TestReviewAffiliateLevel2DisabledWithoutSetting(t *testing.T) {
	svc, repo := newTwoLevelFixture(t)
	svc.settingService = affiliateTestSettingService(map[string]string{
		SettingKeyAffiliateEnabled:    "true",
		SettingKeyAffiliateRebateRate: "20",
	})
	res, err := svc.AccrueInviteRebateForOrder(context.Background(), 3, 100, nil)
	require.NoError(t, err)
	require.InDelta(t, 20.0, res.Level1, 1e-9)
	require.Zero(t, res.Level2)
	require.Len(t, repo.entries, 1)

	detail, err := svc.GetAffiliateDetail(context.Background(), 1)
	require.NoError(t, err)
	require.Zero(t, detail.EffectiveRebateRateLevel2Percent)
}

func TestReviewAffiliateExclusiveRateNotAppliedWhenNilOrInvalid(t *testing.T) {
	svc, repo := newTwoLevelFixture(t)
	repo.summaries[2].AffRebateRatePercent = nil
	rate := svc.resolveRebateRatePercent(context.Background(), repo.summaries[2])
	require.InDelta(t, 20.0, rate, 1e-9)

	nan := math.NaN()
	repo.summaries[2].AffRebateRatePercent = &nan
	require.InDelta(t, 20.0, svc.resolveRebateRatePercent(context.Background(), repo.summaries[2]), 1e-9)

	high := 150.0
	repo.summaries[2].AffRebateRatePercent = &high
	require.InDelta(t, 100.0, svc.resolveRebateRatePercent(context.Background(), repo.summaries[2]), 1e-9)
}

// TestReviewAffiliateAdminRateCombinedCap validates the exclusive+level2 100%
// cap on admin rate updates.
func TestReviewAffiliateAdminRateCombinedCap(t *testing.T) {
	svc, repo := newTwoLevelFixture(t)
	_ = repo
	svc.settingService = affiliateTestSettingService(map[string]string{
		SettingKeyAffiliateEnabled:          "true",
		SettingKeyAffiliateRebateRate:       "20",
		SettingKeyAffiliateRebateRateLevel2: "30",
	})
	tooHigh := 80.0
	err := svc.AdminSetUserRebateRate(context.Background(), 1, &tooHigh)
	require.Error(t, err, "exclusive 80% + level2 30% must be rejected")
	okRate := 70.0
	require.NoError(t, validateExclusiveRate(&okRate))
}

// TestReviewAffiliateRejectedRateErrorIsLocalized checks the combined-rate
// rejection message is Chinese (admin UI is zh).
func TestReviewAffiliateRejectedRateErrorIsLocalized(t *testing.T) {
	svc, _ := newTwoLevelFixture(t)
	svc.settingService = affiliateTestSettingService(map[string]string{
		SettingKeyAffiliateEnabled:          "true",
		SettingKeyAffiliateRebateRate:       "20",
		SettingKeyAffiliateRebateRateLevel2: "30",
	})
	r := 90.0
	err := svc.AdminSetUserRebateRate(context.Background(), 1, &r)
	require.Error(t, err)
	require.Contains(t, err.Error(), "不能超过 100%")
}
