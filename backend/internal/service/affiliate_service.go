package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
)

var (
	ErrAffiliateProfileNotFound = infraerrors.NotFound("AFFILIATE_PROFILE_NOT_FOUND", "affiliate profile not found")
	ErrAffiliateCodeInvalid     = infraerrors.BadRequest("AFFILIATE_CODE_INVALID", "invalid affiliate code")
	ErrAffiliateCodeTaken       = infraerrors.Conflict("AFFILIATE_CODE_TAKEN", "affiliate code already in use")
	ErrAffiliateAlreadyBound    = infraerrors.Conflict("AFFILIATE_ALREADY_BOUND", "affiliate inviter already bound")
	ErrAffiliateInviteCycle     = infraerrors.BadRequest("AFFILIATE_INVITE_CYCLE", "invite cycle is not allowed")
	ErrAffiliateQuotaEmpty      = infraerrors.BadRequest("AFFILIATE_QUOTA_EMPTY", "no affiliate quota available to transfer")

	ErrAffiliateQuotaInsufficient     = infraerrors.BadRequest("AFFILIATE_QUOTA_INSUFFICIENT", "insufficient available affiliate quota")
	ErrAffiliateWithdrawAmountInvalid = infraerrors.BadRequest("AFFILIATE_WITHDRAW_AMOUNT_INVALID", "invalid offline withdrawal amount")
)

const (
	affiliateInviteesLimit = 100
	// AffiliateCodeMinLength / AffiliateCodeMaxLength bound both system-generated
	// 12-char codes and admin-customized codes (e.g. "VIP2026").
	AffiliateCodeMinLength = 4
	AffiliateCodeMaxLength = 32
)

// affiliateCodeValidChar accepts uppercase letters, digits, underscore and dash.
// All input passes through strings.ToUpper before validation, so lowercase from
// users is normalized — admins may supply mixed case in their UI.
var affiliateCodeValidChar = func() [256]bool {
	var tbl [256]bool
	for c := byte('A'); c <= 'Z'; c++ {
		tbl[c] = true
	}
	for c := byte('0'); c <= '9'; c++ {
		tbl[c] = true
	}
	tbl['_'] = true
	tbl['-'] = true
	return tbl
}()

// isValidAffiliateCodeFormat validates code format for both binding (user input)
// and admin updates. Caller is expected to upper-case the input first.
func isValidAffiliateCodeFormat(code string) bool {
	if len(code) < AffiliateCodeMinLength || len(code) > AffiliateCodeMaxLength {
		return false
	}
	for i := 0; i < len(code); i++ {
		if !affiliateCodeValidChar[code[i]] {
			return false
		}
	}
	return true
}

type AffiliateSummary struct {
	UserID               int64     `json:"user_id"`
	AffCode              string    `json:"aff_code"`
	AffCodeCustom        bool      `json:"aff_code_custom"`
	AffRebateRatePercent *float64  `json:"aff_rebate_rate_percent,omitempty"`
	InviterID            *int64    `json:"inviter_id,omitempty"`
	AffCount             int       `json:"aff_count"`
	AffQuota             float64   `json:"aff_quota"`
	AffFrozenQuota       float64   `json:"aff_frozen_quota"`
	AffHistoryQuota      float64   `json:"aff_history_quota"`
	AffClawedBackQuota   float64   `json:"aff_clawed_back_quota"`
	CreatedAt            time.Time `json:"created_at"`
	UpdatedAt            time.Time `json:"updated_at"`
}

type AffiliateInvitee struct {
	UserID           int64      `json:"user_id"`
	Email            string     `json:"email"`
	Username         string     `json:"username"`
	CreatedAt        *time.Time `json:"created_at,omitempty"`
	GrossRebate      float64    `json:"gross_rebate"`
	ClawedBackRebate float64    `json:"clawed_back_rebate"`
	TotalRebate      float64    `json:"total_rebate"`
}

type AffiliateDetail struct {
	UserID             int64   `json:"user_id"`
	AffCode            string  `json:"aff_code"`
	InviterID          *int64  `json:"inviter_id,omitempty"`
	AffCount           int     `json:"aff_count"`
	AffLevel2Count     int     `json:"aff_level2_count"`
	AffQuota           float64 `json:"aff_quota"`
	AffDebtQuota       float64 `json:"aff_debt_quota"`
	AffFrozenQuota     float64 `json:"aff_frozen_quota"`
	AffHistoryQuota    float64 `json:"aff_history_quota"`
	AffClawedBackQuota float64 `json:"aff_clawed_back_quota"`
	// EffectiveRebateRatePercent 是当前用户作为邀请人时实际生效的一级返利比例：
	// 优先用户自己的专属比例（aff_rebate_rate_percent），否则回退到全局比例。
	// 用于在用户的 /affiliate 页面直观展示「分享后能拿到多少」。
	EffectiveRebateRatePercent       float64            `json:"effective_rebate_rate_percent"`
	EffectiveRebateRateLevel2Percent float64            `json:"effective_rebate_rate_level2_percent"`
	Invitees                         []AffiliateInvitee `json:"invitees"`
	Level2Invitees                   []AffiliateInvitee `json:"level2_invitees"`
}

const (
	AffiliateSourcePaymentOrder = "payment_order"
	AffiliateSourceRedeemCode   = "redeem_code"
	AffiliateSourceAdminBalance = "admin_balance"
	AffiliateSourceLegacy       = "legacy"
)

// AffiliateAccrualEntry 描述一笔待入账的返利流水（一级或二级）。
type AffiliateAccrualEntry struct {
	InviterID     int64
	InviteeUserID int64
	Amount        float64
	FreezeHours   int
	SourceOrderID *int64
	SourceType    string
	SourceRefID   *int64
	RebateLevel   int
	ViaUserID     *int64
	// PerInviteeCap > 0 时，仓储在同一事务内按净累计返利原子截断本次入账金额。
	PerInviteeCap float64
}

// AffiliateAdminRechargeLot 记录一次管理员充值产生的返利批次，用于后续管理员扣减余额时按 FIFO 追回。
type AffiliateAdminRechargeLot struct {
	UserID       int64
	AdjustmentID int64
	Amount       float64
}

type AffiliateAccrualResult struct {
	Level1 float64 `json:"level1"`
	Level2 float64 `json:"level2"`
	Total  float64 `json:"total"`
}

type AffiliateClawbackResult struct {
	Level1 float64 `json:"level1"`
	Level2 float64 `json:"level2"`
	Total  float64 `json:"total"`
}

type AffiliateRepository interface {
	EnsureUserAffiliate(ctx context.Context, userID int64) (*AffiliateSummary, error)
	GetAffiliateByCode(ctx context.Context, code string) (*AffiliateSummary, error)
	BindInviter(ctx context.Context, userID, inviterID int64) (bool, error)
	AccrueQuotas(ctx context.Context, entries []AffiliateAccrualEntry, adminLot *AffiliateAdminRechargeLot) ([]float64, error)
	GetAccruedRebateFromInvitee(ctx context.Context, inviterID, inviteeUserID int64) (float64, error)
	ClawbackForOrder(ctx context.Context, orderID int64, refundAmount, orderAmount float64) (*AffiliateClawbackResult, error)
	ClawbackForAdminDeduction(ctx context.Context, userID int64, deductAmount float64, adjustmentID int64) (*AffiliateClawbackResult, error)
	ThawFrozenQuota(ctx context.Context, userID int64) (float64, error)
	TransferQuotaToBalance(ctx context.Context, userID int64) (float64, float64, error)
	WithdrawQuota(ctx context.Context, userID int64, amount float64, operationID string) (*AffiliateWithdrawResult, error)
	ListInvitees(ctx context.Context, inviterID int64, limit int) ([]AffiliateInvitee, error)
	ListLevel2Invitees(ctx context.Context, inviterID int64, limit int) ([]AffiliateInvitee, error)
	CountLevel2Invitees(ctx context.Context, inviterID int64) (int, error)

	// 管理端：用户级专属配置
	UpdateUserAffCode(ctx context.Context, userID int64, newCode string) error
	ResetUserAffCode(ctx context.Context, userID int64) (string, error)
	SetUserRebateRate(ctx context.Context, userID int64, ratePercent *float64) error
	BatchSetUserRebateRate(ctx context.Context, userIDs []int64, ratePercent *float64) error
	ListUsersWithCustomSettings(ctx context.Context, filter AffiliateAdminFilter) ([]AffiliateAdminEntry, int64, error)
	ListAffiliateInviteRecords(ctx context.Context, filter AffiliateRecordFilter) ([]AffiliateInviteRecord, int64, error)
	ListAffiliateRebateRecords(ctx context.Context, filter AffiliateRecordFilter) ([]AffiliateRebateRecord, int64, error)
	ListAffiliateTransferRecords(ctx context.Context, filter AffiliateRecordFilter) ([]AffiliateTransferRecord, int64, error)
	GetAffiliateUserOverview(ctx context.Context, userID int64) (*AffiliateUserOverview, error)
}

// AffiliateAdminFilter 列表筛选条件
type AffiliateAdminFilter struct {
	Search   string
	Page     int
	PageSize int
}

// AffiliateAdminEntry 专属用户列表条目
type AffiliateAdminEntry struct {
	UserID               int64    `json:"user_id"`
	Email                string   `json:"email"`
	Username             string   `json:"username"`
	AffCode              string   `json:"aff_code"`
	AffCodeCustom        bool     `json:"aff_code_custom"`
	AffRebateRatePercent *float64 `json:"aff_rebate_rate_percent,omitempty"`
	AffCount             int      `json:"aff_count"`
}

type AffiliateRecordFilter struct {
	Search   string
	Page     int
	PageSize int
	StartAt  *time.Time
	EndAt    *time.Time
	SortBy   string
	SortDesc bool
}

type AffiliateInviteRecord struct {
	InviterID        int64     `json:"inviter_id"`
	InviterEmail     string    `json:"inviter_email"`
	InviterUsername  string    `json:"inviter_username"`
	InviteeID        int64     `json:"invitee_id"`
	InviteeEmail     string    `json:"invitee_email"`
	InviteeUsername  string    `json:"invitee_username"`
	AffCode          string    `json:"aff_code"`
	GrossRebate      float64   `json:"gross_rebate"`
	ClawedBackRebate float64   `json:"clawed_back_rebate"`
	TotalRebate      float64   `json:"total_rebate"`
	CreatedAt        time.Time `json:"created_at"`
}

// AffiliateRebateRecord 是一笔返利入账流水。非订单来源（兑换码、管理员充值）
// 的流水没有订单信息，OrderID/OrderAmount/PayAmount 为 nil；被邀请人账号被删除时
// InviteeID 为 nil。
type AffiliateRebateRecord struct {
	OrderID         *int64    `json:"order_id"`
	OutTradeNo      string    `json:"out_trade_no"`
	Action          string    `json:"action"`
	RebateLevel     int       `json:"rebate_level"`
	ViaUserID       *int64    `json:"via_user_id"`
	ViaEmail        string    `json:"via_email"`
	ViaUsername     string    `json:"via_username"`
	InviterID       int64     `json:"inviter_id"`
	InviterEmail    string    `json:"inviter_email"`
	InviterUsername string    `json:"inviter_username"`
	InviteeID       *int64    `json:"invitee_id"`
	InviteeEmail    string    `json:"invitee_email"`
	InviteeUsername string    `json:"invitee_username"`
	OrderAmount     *float64  `json:"order_amount"`
	PayAmount       *float64  `json:"pay_amount"`
	RebateAmount    float64   `json:"rebate_amount"`
	PaymentType     string    `json:"payment_type"`
	OrderStatus     string    `json:"order_status"`
	CreatedAt       time.Time `json:"created_at"`
}

// AffiliateTransferRecord 是一笔返利额度流出：Action 为 transfer（用户转入余额）
// 或 withdraw（管理员登记的线下提现）。
type AffiliateTransferRecord struct {
	LedgerID            int64     `json:"ledger_id"`
	Action              string    `json:"action"`
	UserID              int64     `json:"user_id"`
	UserEmail           string    `json:"user_email"`
	Username            string    `json:"username"`
	Amount              float64   `json:"amount"`
	BalanceAfter        *float64  `json:"balance_after,omitempty"`
	AvailableQuotaAfter *float64  `json:"available_quota_after,omitempty"`
	FrozenQuotaAfter    *float64  `json:"frozen_quota_after,omitempty"`
	HistoryQuotaAfter   *float64  `json:"history_quota_after,omitempty"`
	SnapshotAvailable   bool      `json:"snapshot_available"`
	CurrentBalance      float64   `json:"-"`
	RemainingQuota      float64   `json:"-"`
	FrozenQuota         float64   `json:"-"`
	HistoryQuota        float64   `json:"-"`
	CreatedAt           time.Time `json:"created_at"`
}

// AffiliateWithdrawResult 是线下提现登记完成后的流水 ID 与额度快照。
// Replayed 表示本次请求命中了同一幂等标识的已有登记，返回的是首次登记的结果。
type AffiliateWithdrawResult struct {
	LedgerID            int64   `json:"ledger_id"`
	UserID              int64   `json:"user_id"`
	Amount              float64 `json:"amount"`
	AvailableQuotaAfter float64 `json:"available_quota_after"`
	FrozenQuotaAfter    float64 `json:"frozen_quota_after"`
	HistoryQuotaAfter   float64 `json:"history_quota_after"`
	Replayed            bool    `json:"-"`
}

type AffiliateUserOverview struct {
	UserID              int64   `json:"user_id"`
	Email               string  `json:"email"`
	Username            string  `json:"username"`
	AffCode             string  `json:"aff_code"`
	RebateRatePercent   float64 `json:"rebate_rate_percent"`
	RebateRateCustom    bool    `json:"-"`
	InvitedCount        int     `json:"invited_count"`
	Level2InvitedCount  int     `json:"level2_invited_count"`
	RebatedInviteeCount int     `json:"rebated_invitee_count"`
	AvailableQuota      float64 `json:"available_quota"`
	DebtQuota           float64 `json:"debt_quota"`
	HistoryQuota        float64 `json:"history_quota"`
	ClawedBackQuota     float64 `json:"clawed_back_quota"`
}

type AffiliateService struct {
	repo                 AffiliateRepository
	settingService       *SettingService
	authCacheInvalidator APIKeyAuthCacheInvalidator
	billingCacheService  *BillingCacheService
}

func NewAffiliateService(repo AffiliateRepository, settingService *SettingService, authCacheInvalidator APIKeyAuthCacheInvalidator, billingCacheService *BillingCacheService) *AffiliateService {
	return &AffiliateService{
		repo:                 repo,
		settingService:       settingService,
		authCacheInvalidator: authCacheInvalidator,
		billingCacheService:  billingCacheService,
	}
}

// IsEnabled reports whether the affiliate (邀请返利) feature is turned on.
func (s *AffiliateService) IsEnabled(ctx context.Context) bool {
	if s == nil || s.settingService == nil {
		return AffiliateEnabledDefault
	}
	return s.settingService.IsAffiliateEnabled(ctx)
}

func (s *AffiliateService) EnsureUserAffiliate(ctx context.Context, userID int64) (*AffiliateSummary, error) {
	if userID <= 0 {
		return nil, infraerrors.BadRequest("INVALID_USER", "invalid user")
	}
	if s == nil || s.repo == nil {
		return nil, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	return s.repo.EnsureUserAffiliate(ctx, userID)
}

func (s *AffiliateService) GetAffiliateDetail(ctx context.Context, userID int64) (*AffiliateDetail, error) {
	// Lazy thaw: move any matured frozen quota to available before reading.
	if s != nil && s.repo != nil {
		// best-effort: thaw failure is non-fatal
		_, _ = s.repo.ThawFrozenQuota(ctx, userID)
	}

	summary, err := s.EnsureUserAffiliate(ctx, userID)
	if err != nil {
		return nil, err
	}
	invitees, err := s.listInvitees(ctx, userID)
	if err != nil {
		return nil, err
	}
	level2Invitees, err := s.listLevel2Invitees(ctx, userID)
	if err != nil {
		return nil, err
	}
	level2Count, err := s.repo.CountLevel2Invitees(ctx, userID)
	if err != nil {
		return nil, err
	}
	availableQuota := summary.AffQuota
	debtQuota := 0.0
	if availableQuota < 0 {
		debtQuota = roundTo(-availableQuota, 8)
		availableQuota = 0
	} else {
		availableQuota = roundTo(availableQuota, 8)
	}
	return &AffiliateDetail{
		UserID:                           summary.UserID,
		AffCode:                          summary.AffCode,
		InviterID:                        summary.InviterID,
		AffCount:                         summary.AffCount,
		AffLevel2Count:                   level2Count,
		AffQuota:                         availableQuota,
		AffDebtQuota:                     debtQuota,
		AffFrozenQuota:                   summary.AffFrozenQuota,
		AffHistoryQuota:                  summary.AffHistoryQuota,
		AffClawedBackQuota:               summary.AffClawedBackQuota,
		EffectiveRebateRatePercent:       s.resolveRebateRatePercent(ctx, summary),
		EffectiveRebateRateLevel2Percent: s.resolveLevel2RatePercent(ctx),
		Invitees:                         invitees,
		Level2Invitees:                   level2Invitees,
	}, nil
}

func (s *AffiliateService) BindInviterByCode(ctx context.Context, userID int64, rawCode string) error {
	code := strings.ToUpper(strings.TrimSpace(rawCode))
	if code == "" {
		return nil
	}
	if s == nil || s.repo == nil {
		return infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	// 总开关关闭时，注册阶段静默忽略 aff 参数（不报错，避免阻断注册流程）
	if !s.IsEnabled(ctx) {
		return nil
	}
	if !isValidAffiliateCodeFormat(code) {
		return ErrAffiliateCodeInvalid
	}

	selfSummary, err := s.repo.EnsureUserAffiliate(ctx, userID)
	if err != nil {
		return err
	}
	if selfSummary.InviterID != nil {
		return nil
	}

	inviterSummary, err := s.repo.GetAffiliateByCode(ctx, code)
	if err != nil {
		if errors.Is(err, ErrAffiliateProfileNotFound) {
			return ErrAffiliateCodeInvalid
		}
		return err
	}
	if inviterSummary == nil || inviterSummary.UserID <= 0 || inviterSummary.UserID == userID {
		return ErrAffiliateCodeInvalid
	}

	bound, err := s.repo.BindInviter(ctx, userID, inviterSummary.UserID)
	if err != nil {
		return err
	}
	if !bound {
		return ErrAffiliateAlreadyBound
	}
	return nil
}

// AccrueInviteRebate 是历史兼容入口：按 legacy 来源入账，返回总返利金额。
// 新业务应使用带来源的 AccrueInviteRebateForOrder / ForRedeem / ForAdminRecharge。
func (s *AffiliateService) AccrueInviteRebate(ctx context.Context, inviteeUserID int64, baseRechargeAmount float64) (float64, error) {
	result, err := s.accrueInviteRebates(ctx, inviteeUserID, baseRechargeAmount, AffiliateSourceLegacy, nil, nil, nil)
	return result.Total, err
}

func (s *AffiliateService) AccrueInviteRebateForOrder(ctx context.Context, inviteeUserID int64, baseRechargeAmount float64, sourceOrderID *int64) (AffiliateAccrualResult, error) {
	return s.accrueInviteRebates(ctx, inviteeUserID, baseRechargeAmount, AffiliateSourcePaymentOrder, sourceOrderID, nil, nil)
}

func (s *AffiliateService) AccrueInviteRebateForRedeem(ctx context.Context, inviteeUserID int64, baseRechargeAmount float64, redeemCodeID *int64) (AffiliateAccrualResult, error) {
	return s.accrueInviteRebates(ctx, inviteeUserID, baseRechargeAmount, AffiliateSourceRedeemCode, nil, redeemCodeID, nil)
}

func (s *AffiliateService) AccrueInviteRebateForAdminRecharge(ctx context.Context, inviteeUserID int64, baseRechargeAmount float64, adjustmentID int64) (AffiliateAccrualResult, error) {
	var result AffiliateAccrualResult
	if adjustmentID <= 0 {
		// 没有管理员调整记录 ID 就无法建立可追回的批次，宁可不发返利也不留下不可追踪的返利。
		return result, nil
	}
	ref := adjustmentID
	lot := &AffiliateAdminRechargeLot{UserID: inviteeUserID, AdjustmentID: adjustmentID, Amount: baseRechargeAmount}
	return s.accrueInviteRebates(ctx, inviteeUserID, baseRechargeAmount, AffiliateSourceAdminBalance, nil, &ref, lot)
}

func (s *AffiliateService) accrueInviteRebates(
	ctx context.Context,
	inviteeUserID int64,
	baseRechargeAmount float64,
	sourceType string,
	sourceOrderID, sourceRefID *int64,
	adminLot *AffiliateAdminRechargeLot,
) (AffiliateAccrualResult, error) {
	var result AffiliateAccrualResult
	if s == nil || s.repo == nil {
		return result, nil
	}
	if inviteeUserID <= 0 || baseRechargeAmount <= 0 || math.IsNaN(baseRechargeAmount) || math.IsInf(baseRechargeAmount, 0) {
		return result, nil
	}
	// 总开关关闭时，新充值不再产生返利
	if !s.IsEnabled(ctx) {
		return result, nil
	}
	if sourceType == "" {
		sourceType = AffiliateSourceLegacy
	}

	inviteeSummary, err := s.repo.EnsureUserAffiliate(ctx, inviteeUserID)
	if err != nil {
		return result, err
	}
	if inviteeSummary.InviterID == nil || *inviteeSummary.InviterID <= 0 {
		return result, nil
	}
	inviterID := *inviteeSummary.InviterID

	// 加载一级邀请人 profile，优先使用专属比例（覆盖全局）
	inviterSummary, err := s.repo.EnsureUserAffiliate(ctx, inviterID)
	if err != nil {
		return result, err
	}
	// 有效期检查：超过返利有效期后不再产生返利（一级、二级都基于充值用户的档案时间）
	if s.settingService != nil {
		if durationDays := s.settingService.GetAffiliateRebateDurationDays(ctx); durationDays > 0 {
			if time.Now().After(inviteeSummary.CreatedAt.AddDate(0, 0, durationDays)) {
				return result, nil
			}
		}
	}

	var freezeHours int
	var perInviteeCap float64
	if s.settingService != nil {
		freezeHours = s.settingService.GetAffiliateRebateFreezeHours(ctx)
		perInviteeCap = s.settingService.GetAffiliateRebatePerInviteeCap(ctx)
	}

	entries := make([]AffiliateAccrualEntry, 0, 2)

	// 一级返利
	rate1 := s.resolveRebateRatePercent(ctx, inviterSummary)
	rebate1 := roundTo(baseRechargeAmount*(rate1/100), 8)
	rebate1, err = s.truncateAffiliateRebateByCap(ctx, inviterID, inviteeUserID, rebate1, perInviteeCap)
	if err != nil {
		return result, err
	}
	if rebate1 > 0 {
		entries = append(entries, AffiliateAccrualEntry{
			InviterID:     inviterID,
			InviteeUserID: inviteeUserID,
			Amount:        rebate1,
			FreezeHours:   freezeHours,
			SourceOrderID: sourceOrderID,
			SourceType:    sourceType,
			SourceRefID:   sourceRefID,
			RebateLevel:   1,
			PerInviteeCap: perInviteeCap,
		})
	}

	// 二级返利：X -> P -> G，只到两跳；防自返/重复
	if rate2 := s.resolveLevel2RatePercent(ctx); rate2 > 0 && inviterSummary.InviterID != nil {
		grandInviterID := *inviterSummary.InviterID
		if grandInviterID > 0 && grandInviterID != inviteeUserID && grandInviterID != inviterID {
			if _, err := s.repo.EnsureUserAffiliate(ctx, grandInviterID); err != nil {
				return result, err
			}
			rebate2 := roundTo(baseRechargeAmount*(rate2/100), 8)
			rebate2, err = s.truncateAffiliateRebateByCap(ctx, grandInviterID, inviteeUserID, rebate2, perInviteeCap)
			if err != nil {
				return result, err
			}
			if rebate2 > 0 {
				via := inviterID
				entries = append(entries, AffiliateAccrualEntry{
					InviterID:     grandInviterID,
					InviteeUserID: inviteeUserID,
					Amount:        rebate2,
					FreezeHours:   freezeHours,
					SourceOrderID: sourceOrderID,
					SourceType:    sourceType,
					SourceRefID:   sourceRefID,
					RebateLevel:   2,
					ViaUserID:     &via,
					PerInviteeCap: perInviteeCap,
				})
			}
		}
	}

	if len(entries) == 0 {
		return result, nil
	}
	appliedAmounts, err := s.repo.AccrueQuotas(ctx, entries, adminLot)
	if err != nil {
		return result, err
	}
	for i, entry := range entries {
		if i < len(appliedAmounts) && appliedAmounts[i] > 0 {
			if entry.RebateLevel == 2 {
				result.Level2 += appliedAmounts[i]
			} else {
				result.Level1 += appliedAmounts[i]
			}
		}
	}
	result.Level1 = roundTo(result.Level1, 8)
	result.Level2 = roundTo(result.Level2, 8)
	result.Total = roundTo(result.Level1+result.Level2, 8)
	return result, nil
}

// truncateAffiliateRebateByCap 按「返利获得人 + 充值来源用户」的净累计返利截断本次返利。
func (s *AffiliateService) truncateAffiliateRebateByCap(ctx context.Context, inviterID, inviteeUserID int64, rebate, perInviteeCap float64) (float64, error) {
	if rebate <= 0 {
		return 0, nil
	}
	if perInviteeCap <= 0 {
		return rebate, nil
	}
	existing, err := s.repo.GetAccruedRebateFromInvitee(ctx, inviterID, inviteeUserID)
	if err != nil {
		return 0, err
	}
	if existing >= perInviteeCap {
		return 0, nil
	}
	if remaining := perInviteeCap - existing; rebate > remaining {
		rebate = roundTo(remaining, 8)
	}
	return rebate, nil
}

// ClawbackInviteRebateForOrder 在支付订单退款成功终态追回该订单实际入账的一级/二级返利。
func (s *AffiliateService) ClawbackInviteRebateForOrder(ctx context.Context, orderID int64, refundAmount, orderAmount float64) (AffiliateClawbackResult, error) {
	var result AffiliateClawbackResult
	if s == nil || s.repo == nil {
		return result, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	if orderID <= 0 || refundAmount <= 0 || orderAmount <= 0 ||
		math.IsNaN(refundAmount) || math.IsInf(refundAmount, 0) ||
		math.IsNaN(orderAmount) || math.IsInf(orderAmount, 0) {
		return result, nil
	}
	if refundAmount > orderAmount {
		refundAmount = orderAmount
	}
	res, err := s.repo.ClawbackForOrder(ctx, orderID, refundAmount, orderAmount)
	if err != nil {
		return result, err
	}
	if res != nil {
		result = *res
	}
	return result, nil
}

// ClawbackInviteRebateForAdminDeduction 在管理员扣减用户余额时按 FIFO 追回升级后管理员充值产生的返利。
func (s *AffiliateService) ClawbackInviteRebateForAdminDeduction(ctx context.Context, userID int64, deductAmount float64, adjustmentID int64) (AffiliateClawbackResult, error) {
	var result AffiliateClawbackResult
	if s == nil || s.repo == nil {
		return result, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	if userID <= 0 || adjustmentID <= 0 || deductAmount <= 0 || math.IsNaN(deductAmount) || math.IsInf(deductAmount, 0) {
		return result, nil
	}
	res, err := s.repo.ClawbackForAdminDeduction(ctx, userID, deductAmount, adjustmentID)
	if err != nil {
		return result, err
	}
	if res != nil {
		result = *res
	}
	return result, nil
}

// resolveRebateRatePercent returns the inviter's exclusive rate when set,
// otherwise the global setting value (clamped to [Min, Max]).
func (s *AffiliateService) resolveRebateRatePercent(ctx context.Context, inviter *AffiliateSummary) float64 {
	if inviter != nil && inviter.AffRebateRatePercent != nil {
		v := *inviter.AffRebateRatePercent
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return s.globalRebateRatePercent(ctx)
		}
		return clampAffiliateRebateRate(v)
	}
	return s.globalRebateRatePercent(ctx)
}

// resolveLevel2RatePercent returns the global level-2 rebate rate (0 = disabled).
func (s *AffiliateService) resolveLevel2RatePercent(ctx context.Context) float64 {
	if s == nil || s.settingService == nil {
		return AffiliateRebateRateLevel2Default
	}
	return s.settingService.GetAffiliateRebateRateLevel2Percent(ctx)
}

// globalRebateRatePercent reads the system-wide rebate rate via SettingService,
// returning the documented default when SettingService is unavailable.
func (s *AffiliateService) globalRebateRatePercent(ctx context.Context) float64 {
	if s == nil || s.settingService == nil {
		return AffiliateRebateRateDefault
	}
	return s.settingService.GetAffiliateRebateRatePercent(ctx)
}

func (s *AffiliateService) TransferAffiliateQuota(ctx context.Context, userID int64) (float64, float64, error) {
	if s == nil || s.repo == nil {
		return 0, 0, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}

	transferred, balance, err := s.repo.TransferQuotaToBalance(ctx, userID)
	if err != nil {
		return 0, 0, err
	}
	if transferred > 0 {
		s.invalidateAffiliateCaches(ctx, userID)
	}
	return transferred, balance, nil
}

func (s *AffiliateService) listInvitees(ctx context.Context, inviterID int64) ([]AffiliateInvitee, error) {
	if s == nil || s.repo == nil {
		return nil, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	invitees, err := s.repo.ListInvitees(ctx, inviterID, affiliateInviteesLimit)
	if err != nil {
		return nil, err
	}
	for i := range invitees {
		invitees[i].Email = maskEmail(invitees[i].Email)
	}
	return invitees, nil
}

func (s *AffiliateService) listLevel2Invitees(ctx context.Context, inviterID int64) ([]AffiliateInvitee, error) {
	if s == nil || s.repo == nil {
		return nil, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	invitees, err := s.repo.ListLevel2Invitees(ctx, inviterID, affiliateInviteesLimit)
	if err != nil {
		return nil, err
	}
	for i := range invitees {
		invitees[i].Email = maskEmail(invitees[i].Email)
	}
	return invitees, nil
}

func roundTo(v float64, scale int) float64 {
	factor := math.Pow10(scale)
	return math.Round(v*factor) / factor
}

func maskEmail(email string) string {
	email = strings.TrimSpace(email)
	if email == "" {
		return ""
	}
	at := strings.Index(email, "@")
	if at <= 0 || at >= len(email)-1 {
		return "***"
	}

	local := email[:at]
	domain := email[at+1:]
	dot := strings.LastIndex(domain, ".")

	maskedLocal := maskSegment(local)
	if dot <= 0 || dot >= len(domain)-1 {
		return maskedLocal + "@" + maskSegment(domain)
	}

	domainName := domain[:dot]
	tld := domain[dot:]
	return maskedLocal + "@" + maskSegment(domainName) + tld
}

func maskSegment(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return "***"
	}
	if len(r) == 1 {
		return string(r[0]) + "***"
	}
	return string(r[0]) + "***"
}

func (s *AffiliateService) invalidateAffiliateCaches(ctx context.Context, userID int64) {
	if s.authCacheInvalidator != nil {
		s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, userID)
	}
	if s.billingCacheService != nil {
		if err := s.billingCacheService.InvalidateUserBalance(ctx, userID); err != nil {
			logger.LegacyPrintf("service.affiliate", "[Affiliate] Failed to invalidate billing cache for user %d: %v", userID, err)
		}
	}
}

// =========================
// Admin: 专属配置管理
// =========================

// validateExclusiveRate ensures a per-user override is finite and within
// [Min, Max]. nil is always valid (means "clear / fall back to global").
func validateExclusiveRate(ratePercent *float64) error {
	if ratePercent == nil {
		return nil
	}
	v := *ratePercent
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return infraerrors.BadRequest("INVALID_RATE", "invalid rebate rate")
	}
	if v < AffiliateRebateRateMin || v > AffiliateRebateRateMax {
		return infraerrors.BadRequest("INVALID_RATE", "rebate rate out of range")
	}
	return nil
}

// AdminUpdateUserAffCode 管理员改写用户的邀请码（专属邀请码）。
func (s *AffiliateService) AdminUpdateUserAffCode(ctx context.Context, userID int64, rawCode string) error {
	if s == nil || s.repo == nil {
		return infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	code := strings.ToUpper(strings.TrimSpace(rawCode))
	if !isValidAffiliateCodeFormat(code) {
		return ErrAffiliateCodeInvalid
	}
	return s.repo.UpdateUserAffCode(ctx, userID, code)
}

// AdminResetUserAffCode 重置用户邀请码为系统随机码。
func (s *AffiliateService) AdminResetUserAffCode(ctx context.Context, userID int64) (string, error) {
	if s == nil || s.repo == nil {
		return "", infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	return s.repo.ResetUserAffCode(ctx, userID)
}

// AdminSetUserRebateRate 设置/清除用户专属返利比例。ratePercent==nil 表示清除。
func (s *AffiliateService) AdminSetUserRebateRate(ctx context.Context, userID int64, ratePercent *float64) error {
	if s == nil || s.repo == nil {
		return infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	if err := validateExclusiveRate(ratePercent); err != nil {
		return err
	}
	return s.repo.SetUserRebateRate(ctx, userID, ratePercent)
}

// AdminBatchSetUserRebateRate 批量设置/清除用户专属返利比例。
func (s *AffiliateService) AdminBatchSetUserRebateRate(ctx context.Context, userIDs []int64, ratePercent *float64) error {
	if s == nil || s.repo == nil {
		return infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	if err := validateExclusiveRate(ratePercent); err != nil {
		return err
	}
	cleaned := make([]int64, 0, len(userIDs))
	for _, uid := range userIDs {
		if uid > 0 {
			cleaned = append(cleaned, uid)
		}
	}
	if len(cleaned) == 0 {
		return nil
	}
	return s.repo.BatchSetUserRebateRate(ctx, cleaned, ratePercent)
}

// AdminWithdrawQuota 登记一笔已在站外打款的线下提现：从用户可提取返利额度
// 中扣除 amount，并写入 action=withdraw 的流水。冻结期内的额度不可扣除。
// 金额按返利流水精度保留 8 位小数，舍入后必须为正。
//
// idempotencyKey 标识一次登记且必填：同一个键只扣减一次，重复请求在用户与金额
// 一致时返回首次登记的结果，不一致时返回 ErrIdempotencyKeyConflict。
func (s *AffiliateService) AdminWithdrawQuota(ctx context.Context, userID int64, amount float64, idempotencyKey string) (*AffiliateWithdrawResult, error) {
	if userID <= 0 {
		return nil, infraerrors.BadRequest("INVALID_USER", "invalid user")
	}
	if s == nil || s.repo == nil {
		return nil, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	key, err := NormalizeIdempotencyKey(idempotencyKey)
	if err != nil {
		return nil, err
	}
	if key == "" {
		return nil, ErrIdempotencyKeyRequired
	}
	if math.IsNaN(amount) || math.IsInf(amount, 0) {
		return nil, ErrAffiliateWithdrawAmountInvalid
	}
	amount = roundTo(amount, 8)
	if amount <= 0 || math.IsInf(amount, 0) {
		return nil, ErrAffiliateWithdrawAmountInvalid
	}
	return s.repo.WithdrawQuota(ctx, userID, amount, affiliateWithdrawOperationID(key))
}

// affiliateWithdrawOperationID 把线下提现登记的幂等键映射为流水的 operation_id，
// 同一个键始终得到同一个值。
func affiliateWithdrawOperationID(idempotencyKey string) string {
	sum := sha256.Sum256([]byte("admin.affiliates.withdraw\x00" + idempotencyKey))
	return hex.EncodeToString(sum[:])
}

// AdminListCustomUsers 列出有专属配置的用户。
func (s *AffiliateService) AdminListCustomUsers(ctx context.Context, filter AffiliateAdminFilter) ([]AffiliateAdminEntry, int64, error) {
	if s == nil || s.repo == nil {
		return nil, 0, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	return s.repo.ListUsersWithCustomSettings(ctx, filter)
}

func (s *AffiliateService) AdminListInviteRecords(ctx context.Context, filter AffiliateRecordFilter) ([]AffiliateInviteRecord, int64, error) {
	if s == nil || s.repo == nil {
		return nil, 0, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	return s.repo.ListAffiliateInviteRecords(ctx, normalizeAffiliateRecordFilter(filter))
}

func (s *AffiliateService) AdminListRebateRecords(ctx context.Context, filter AffiliateRecordFilter) ([]AffiliateRebateRecord, int64, error) {
	if s == nil || s.repo == nil {
		return nil, 0, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	return s.repo.ListAffiliateRebateRecords(ctx, normalizeAffiliateRecordFilter(filter))
}

func (s *AffiliateService) AdminListTransferRecords(ctx context.Context, filter AffiliateRecordFilter) ([]AffiliateTransferRecord, int64, error) {
	if s == nil || s.repo == nil {
		return nil, 0, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	return s.repo.ListAffiliateTransferRecords(ctx, normalizeAffiliateRecordFilter(filter))
}

func (s *AffiliateService) AdminGetUserOverview(ctx context.Context, userID int64) (*AffiliateUserOverview, error) {
	if userID <= 0 {
		return nil, infraerrors.BadRequest("INVALID_USER", "invalid user")
	}
	if s == nil || s.repo == nil {
		return nil, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	overview, err := s.repo.GetAffiliateUserOverview(ctx, userID)
	if err != nil {
		return nil, err
	}
	if overview != nil {
		if !overview.RebateRateCustom {
			overview.RebateRatePercent = s.globalRebateRatePercent(ctx)
		}
		overview.RebateRatePercent = clampAffiliateRebateRate(overview.RebateRatePercent)
	}
	return overview, nil
}

func normalizeAffiliateRecordFilter(filter AffiliateRecordFilter) AffiliateRecordFilter {
	if filter.Page <= 0 {
		filter.Page = 1
	}
	if filter.PageSize <= 0 {
		filter.PageSize = 20
	}
	if filter.PageSize > 100 {
		filter.PageSize = 100
	}
	filter.Search = strings.TrimSpace(filter.Search)
	filter.SortBy = strings.TrimSpace(filter.SortBy)
	return filter
}
