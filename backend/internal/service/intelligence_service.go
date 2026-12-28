package service

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
)

var (
	ErrIntelligenceTargetNotFound     = infraerrors.NotFound("INTELLIGENCE_TARGET_NOT_FOUND", "intelligence target not found")
	ErrIntelligenceTargetExists       = infraerrors.Conflict("INTELLIGENCE_TARGET_EXISTS", "intelligence target already exists for this group and model")
	ErrIntelligenceArtifactNotFound   = infraerrors.NotFound("INTELLIGENCE_ARTIFACT_NOT_FOUND", "intelligence artifact not found")
	ErrIntelligenceRenderTokenInvalid = infraerrors.Forbidden("INTELLIGENCE_RENDER_TOKEN_INVALID", "render token is invalid or expired")
)

const (
	intelligenceProbeReasoningTimeout = 120 * time.Second
	// 动画题不再使用 240s 总超时：改为分段超时（首 token / chunk 间空闲 / 兜底上限）。
	intelligenceProbeAnimationFirstTokenTimeout = 60 * time.Second
	intelligenceProbeAnimationIdleTimeout       = 60 * time.Second
	// intelligenceProbeAnimationMaxDuration 是防止连接永久挂死的宽松安全上限（30 分钟），
	// 不是正常超时口径：只要持续有输出就不会被它打断。
	intelligenceProbeAnimationMaxDuration = 30 * time.Minute
	// intelligenceProbeAnimationRetryDelay 是动画题 timeout 失败后的一次短退避重试延迟。
	intelligenceProbeAnimationRetryDelay = 90 * time.Second
	intelligenceProbeReasoningTokens     = 8192
	intelligenceProbeKeyTTL              = 24 * time.Hour
	// intelligenceDetectionWorkers 是一次检测内并发请求的模型数。
	intelligenceDetectionWorkers = 8
	// intelligenceMaxConcurrentProbeRequests 是全局探测请求并发上限，防止多目标
	// 检测叠加打爆网关。
	intelligenceMaxConcurrentProbeRequests = 16
	intelligenceArtifactRenderTokenTTL     = 30 * time.Minute
)

var intelligenceAllowedAuditSections = map[string]bool{
	"fingerprint": true, "injection": true, "cache": true, "tools": true, "web": true,
	"tokenizer": true, "identity_signals": true, "knowledge": true, "token_inflation": true,
	"thinking": true, "deepseek_official": true, "kimi_kvv": true, "gpt_official": true,
	"iq": true, "vision": true,
}

var intelligenceAllowedProtocols = map[string]bool{
	"auto": true, "chat": true, "anthropic": true, "openai": true,
}

// IntelligenceService owns target CRUD, status aggregation, probe identity and
// execution of lightweight + chanshui audit probes.
type IntelligenceService struct {
	repo                   IntelligenceRepository
	userRepo               UserRepository
	apiKeyRepo             APIKeyRepository
	groupRepo              GroupRepository
	userSubRepo            UserSubscriptionRepository
	apiKeyCacheInvalidator APIKeyAuthCacheInvalidator
	settingService         *SettingService
	probeClient            *IntelligenceProbeHTTPClient
	chanshui               *chanshuiAuditClient
	now                    func() time.Time
	probeUserMu            sync.Mutex
	probeKeyMu             sync.Mutex
	renderSecret           []byte
	allowedAuditOrigins    []string
	// modelAvailabilityDiagnoser 可选：用于创建/更新目标与提交审计前的账号模型
	// 支持预检。nil 时跳过该校验（保守放行）。
	modelAvailabilityDiagnoser ModelAvailabilityDiagnoser
	// gatewayBaseURLOverride is used by tests when no SettingService is wired.
	gatewayBaseURLOverride string
}

func NewIntelligenceService(
	repo IntelligenceRepository,
	userRepo UserRepository,
	apiKeyRepo APIKeyRepository,
	groupRepo GroupRepository,
	settingService *SettingService,
	probeBaseURL string,
) *IntelligenceService {
	var renderSecret []byte
	if secret, err := intelligenceRandomHex(32); err == nil && secret != "" {
		renderSecret = []byte(secret)
	}
	return &IntelligenceService{
		repo:           repo,
		userRepo:       userRepo,
		apiKeyRepo:     apiKeyRepo,
		groupRepo:      groupRepo,
		settingService: settingService,
		probeClient:    NewIntelligenceProbeHTTPClient(probeBaseURL),
		chanshui:       newChanshuiAuditClient(),
		now:            time.Now,
		renderSecret:   renderSecret,
	}
}

func (s *IntelligenceService) SetUserSubscriptionRepo(repo UserSubscriptionRepository) {
	if s != nil {
		s.userSubRepo = repo
	}
}

// intelligenceRenderSecretLabel is the domain-separation label used when
// deriving the artifact render signing key from a master secret.
const intelligenceRenderSecretLabel = "intelligence-render"

// deriveIntelligenceRenderSecret derives a domain-separated key from the
// master secret (HMAC-SHA256 with a fixed label) so the JWT secret itself is
// never used directly as the render signing key and every instance derives
// the same value from the same deployment config.
func deriveIntelligenceRenderSecret(master string) []byte {
	master = strings.TrimSpace(master)
	if master == "" {
		return nil
	}
	mac := hmac.New(sha256.New, []byte(master))
	_, _ = mac.Write([]byte(intelligenceRenderSecretLabel))
	return mac.Sum(nil)
}

func (s *IntelligenceService) SetRenderSecret(secret string) {
	if s == nil {
		return
	}
	if derived := deriveIntelligenceRenderSecret(secret); len(derived) > 0 {
		s.renderSecret = derived
	}
}

func (s *IntelligenceService) SetAPIKeyCacheInvalidator(invalidator APIKeyAuthCacheInvalidator) {
	if s != nil {
		s.apiKeyCacheInvalidator = invalidator
	}
}

// SetModelAvailabilityDiagnoser 注入账号模型可用性诊断器（由 GatewayService 实现）。
func (s *IntelligenceService) SetModelAvailabilityDiagnoser(diagnoser ModelAvailabilityDiagnoser) {
	if s != nil {
		s.modelAvailabilityDiagnoser = diagnoser
	}
}

// precheckTargetForGroup 在持久化目标或提交审计前校验分组侧可行性，返回可读的
// 400 错误（INTELLIGENCE_INVALID_TARGET）：
//   - 分组模型白名单未命中目标模型；
//   - 显式审计协议与分组平台应使用的协议不一致（auto 解析后总是一致）；
//   - 诊断器存在且池内有账号但无账号支持该模型（检查 model_mapping）。
//
// 池内没有账号（!HasAccountsInPool）在创建/更新时只记录不拒绝（账号可能稍后添加）；
// 调用方（SubmitAudit）可对这种情况单独 failJob。
func (s *IntelligenceService) precheckTargetForGroup(ctx context.Context, group *Group, model string) error {
	if group == nil || !group.IsActive() {
		return infraerrors.BadRequest("INTELLIGENCE_INVALID_TARGET", "分组不存在或已停用")
	}
	if group.ModelAllowlistEnabled() && !group.ModelAllowlist.Allows(model) {
		return infraerrors.BadRequest("INTELLIGENCE_INVALID_TARGET",
			fmt.Sprintf("模型 %q 不在分组 %q 的模型白名单内", model, group.Name))
	}
	if s.modelAvailabilityDiagnoser != nil {
		groupID := group.ID
		diag := s.modelAvailabilityDiagnoser.DiagnoseModelAvailabilityForPlatform(ctx, &groupID, model, group.Platform)
		if diag.HasAccountsInPool && !diag.HasModelSupport {
			return infraerrors.BadRequest("INTELLIGENCE_INVALID_TARGET",
				fmt.Sprintf("分组 %q 下没有支持模型 %q 的账号（请检查账号 model_mapping）", group.Name, model))
		}
		if !diag.HasAccountsInPool {
			logger.LegacyPrintf("service.intelligence", "[Intelligence] precheck: group %d has no enabled accounts for model %q", group.ID, model)
		}
	}
	return nil
}

// precheckTargetProtocol 校验显式审计协议与分组平台的兼容性。
func precheckTargetProtocol(group *Group, protocol string) error {
	p := strings.ToLower(strings.TrimSpace(protocol))
	if p == "" || p == "auto" {
		return nil
	}
	expected := auditProtocolForPlatform(group.Platform)
	if p != expected {
		return infraerrors.BadRequest("INTELLIGENCE_INVALID_TARGET",
			fmt.Sprintf("分组平台 %s 的标准审计应使用 %s 协议（当前配置为 %s）", group.Platform, expected, p))
	}
	return nil
}

func (s *IntelligenceService) SetAllowedAuditOrigins(origins []string) {
	if s != nil {
		s.allowedAuditOrigins = append([]string(nil), origins...)
	}
}

func (s *IntelligenceService) clock() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

// IsIntelligenceProbeCredential reports whether an authenticated API key is an
// internal intelligence probe credential. The caller must also pass the raw
// API key from the request so a different key with the same name/owner cannot
// gain the probe bypass.
func IsIntelligenceProbeCredential(apiKey *APIKey, rawKey string) bool {
	if apiKey == nil || apiKey.User == nil {
		return false
	}
	if !strings.HasPrefix(rawKey, IntelligenceProbeKeyPrefix) {
		return false
	}
	if !strings.HasPrefix(apiKey.Name, IntelligenceProbeKeyNamePrefix) {
		return false
	}
	return strings.EqualFold(apiKey.User.Email, IntelligenceProbeUserEmail) &&
		strings.EqualFold(apiKey.User.Username, IntelligenceProbeUsername)
}

func intelligenceProbeKeyName(groupID int64) string {
	return fmt.Sprintf("%sg%d", IntelligenceProbeKeyNamePrefix, groupID)
}

// EnsureProbeUser creates the hidden system user that owns probe API keys.
func (s *IntelligenceService) EnsureProbeUser(ctx context.Context) (int64, error) {
	s.probeUserMu.Lock()
	defer s.probeUserMu.Unlock()

	user, err := s.userRepo.GetByEmail(ctx, IntelligenceProbeUserEmail)
	if err == nil && user != nil {
		if !strings.EqualFold(user.Username, IntelligenceProbeUsername) || user.Notes != IntelligenceProbeUserMarker {
			return 0, errors.New("intelligence probe identity conflict: reserved email is owned by another account")
		}
		return user.ID, nil
	}
	if err != nil && !errors.Is(err, ErrUserNotFound) {
		return 0, err
	}

	password, genErr := intelligenceRandomHex(32)
	if genErr != nil {
		return 0, genErr
	}
	now := s.clock()
	probeUser := &User{
		Email:        IntelligenceProbeUserEmail,
		Username:     IntelligenceProbeUsername,
		Notes:        IntelligenceProbeUserMarker,
		PasswordHash: "disabled:" + password,
		Role:         RoleUser,
		Balance:      1_000_000_000,
		Concurrency:  100,
		Status:       StatusActive,
		SignupSource: "intelligence_probe",
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := s.userRepo.Create(ctx, probeUser); err != nil {
		if errors.Is(err, ErrEmailExists) {
			user, getErr := s.userRepo.GetByEmail(ctx, IntelligenceProbeUserEmail)
			if getErr == nil && user != nil &&
				strings.EqualFold(user.Username, IntelligenceProbeUsername) &&
				user.Notes == IntelligenceProbeUserMarker {
				return user.ID, nil
			}
		}
		return 0, err
	}
	return probeUser.ID, nil
}

// intelligenceProbeKeyMinRemaining is the minimum remaining lifetime a probe
// key must have before it is used for a new request. Audits can run up to 10
// minutes; keys close to expiry are rotated proactively so an in-flight audit
// does not fail with 403 mid-flight.
const intelligenceProbeKeyMinRemaining = 15 * time.Minute

// EnsureProbeAPIKey returns (creating if needed) the internal probe API key
// bound to a group. The repository only returns unexpired keys, so an expired
// key is replaced here. When the caller passes a required remaining lifetime
// (audit submission passes the audit timeout + margin) a key that expires
// sooner is rotated proactively so an in-flight audit is not cut off; the old
// key stays valid until it expires.
func (s *IntelligenceService) EnsureProbeAPIKey(ctx context.Context, groupID int64, minRemaining ...time.Duration) (string, error) {
	require := intelligenceProbeKeyMinRemaining
	for _, m := range minRemaining {
		if m > require {
			require = m
		}
	}
	s.probeKeyMu.Lock()
	defer s.probeKeyMu.Unlock()
	if id, key, exp, found, err := s.repo.FindIntelligenceProbeAPIKey(ctx, groupID); err != nil {
		return "", err
	} else if found && id > 0 && key != "" {
		// 剩余有效期不足（临近过期）时轮换到新 key；旧 key 保持 active 直到自然过期，
		// 不打断在途请求（网关仍会在过期后拒绝旧 key）。
		if !exp.IsZero() && exp.Sub(s.clock()) >= require {
			return key, nil
		}
		// 剩余有效期不足：轮换到新 key（旧 key 在过期前仍可用）。
	}

	userID, err := s.EnsureProbeUser(ctx)
	if err != nil {
		return "", err
	}
	for attempt := 0; attempt < 2; attempt++ {
		randomPart, genErr := intelligenceRandomHex(24)
		if genErr != nil {
			return "", genErr
		}
		key := IntelligenceProbeKeyPrefix + randomPart
		groupIDCopy := groupID
		expiresAt := s.clock().Add(intelligenceProbeKeyTTL)
		apiKey := &APIKey{
			UserID:    userID,
			Key:       key,
			Name:      intelligenceProbeKeyName(groupID),
			GroupID:   &groupIDCopy,
			Status:    StatusActive,
			ExpiresAt: &expiresAt,
		}
		if err := s.apiKeyRepo.Create(ctx, apiKey); err != nil {
			if errors.Is(err, ErrAPIKeyExists) && attempt == 0 {
				continue
			}
			return "", err
		}
		return key, nil
	}
	return "", errors.New("failed to create intelligence probe key")
}

func (s *IntelligenceService) probeUserID(ctx context.Context) int64 {
	user, err := s.userRepo.GetByEmail(ctx, IntelligenceProbeUserEmail)
	if err != nil || user == nil {
		return 0
	}
	if user.Notes != IntelligenceProbeUserMarker {
		return 0
	}
	return user.ID
}

// --- Target CRUD ---

func validateIntelligenceTarget(target *IntelligenceProbeTarget) error {
	if target == nil {
		return infraerrors.BadRequest("INTELLIGENCE_INVALID_TARGET", "检测目标不能为空")
	}
	target.Model = strings.TrimSpace(target.Model)
	if target.Model == "" || len(target.Model) > 160 || strings.ContainsAny(target.Model, "\r\n\t") {
		return infraerrors.BadRequest("INTELLIGENCE_INVALID_TARGET", "模型名称需为 1～160 字节，且不能包含换行或制表符")
	}
	if target.IntervalSeconds < IntelligenceMinIntervalSeconds || target.IntervalSeconds > IntelligenceMaxIntervalSeconds {
		return infraerrors.BadRequest("INTELLIGENCE_INVALID_TARGET", fmt.Sprintf("探测间隔需在 %d～%d 秒之间", IntelligenceMinIntervalSeconds, IntelligenceMaxIntervalSeconds))
	}
	if target.AnimationIntervalSeconds < IntelligenceMinAnimationIntervalSeconds || target.AnimationIntervalSeconds > IntelligenceMaxAnimationIntervalSeconds {
		return infraerrors.BadRequest("INTELLIGENCE_INVALID_TARGET", fmt.Sprintf("动画题间隔需在 %d～%d 秒之间", IntelligenceMinAnimationIntervalSeconds, IntelligenceMaxAnimationIntervalSeconds))
	}
	if target.AuditIntervalSeconds < IntelligenceMinAuditIntervalSeconds || target.AuditIntervalSeconds > IntelligenceMaxAuditIntervalSeconds {
		return infraerrors.BadRequest("INTELLIGENCE_INVALID_TARGET", fmt.Sprintf("标准审计间隔需在 %d～%d 秒之间", IntelligenceMinAuditIntervalSeconds, IntelligenceMaxAuditIntervalSeconds))
	}
	if target.AuditTimeoutSeconds < IntelligenceMinAuditTimeoutSeconds || target.AuditTimeoutSeconds > IntelligenceMaxAuditTimeoutSeconds {
		return infraerrors.BadRequest("INTELLIGENCE_INVALID_TARGET", fmt.Sprintf("审计超时需在 %d～%d 秒之间", IntelligenceMinAuditTimeoutSeconds, IntelligenceMaxAuditTimeoutSeconds))
	}
	if !intelligenceAllowedProtocols[target.AuditProtocol] {
		return infraerrors.BadRequest("INTELLIGENCE_INVALID_TARGET", "不支持的审计协议")
	}
	if len(target.AuditSections) == 0 {
		target.AuditSections = []string{"iq", "fingerprint"}
	}
	seen := make(map[string]bool, len(target.AuditSections))
	sections := make([]string, 0, len(target.AuditSections))
	for _, section := range target.AuditSections {
		section = strings.ToLower(strings.TrimSpace(section))
		if !intelligenceAllowedAuditSections[section] {
			return infraerrors.BadRequest("INTELLIGENCE_INVALID_TARGET", fmt.Sprintf("不支持的审计板块: %s", section))
		}
		if !seen[section] {
			seen[section] = true
			sections = append(sections, section)
		}
	}
	target.AuditSections = sections
	if target.BaselineIQScore != nil {
		v := *target.BaselineIQScore
		if v <= 0 || v > 100 {
			return infraerrors.BadRequest("INTELLIGENCE_INVALID_TARGET", "IQ 基线需大于 0 且不超过 100")
		}
	}
	return nil
}

func applyIntelligenceTargetDefaults(target *IntelligenceProbeTarget) {
	if target.IntervalSeconds == 0 {
		target.IntervalSeconds = IntelligenceDefaultIntervalSeconds
	}
	if target.AnimationIntervalSeconds == 0 {
		target.AnimationIntervalSeconds = IntelligenceDefaultAnimationIntervalSeconds
	}
	if target.AuditIntervalSeconds == 0 {
		target.AuditIntervalSeconds = IntelligenceDefaultAuditIntervalSeconds
	}
	if target.AuditTimeoutSeconds == 0 {
		target.AuditTimeoutSeconds = IntelligenceDefaultAuditTimeoutSeconds
	}
	if target.AuditProtocol == "" {
		target.AuditProtocol = "auto"
	}
	if len(target.AuditSections) == 0 {
		target.AuditSections = []string{"iq", "fingerprint"}
	}
}

func (s *IntelligenceService) CreateTarget(ctx context.Context, in IntelligenceProbeTargetInput) (*IntelligenceProbeTarget, error) {
	if in.GroupID <= 0 {
		return nil, infraerrors.BadRequest("INTELLIGENCE_INVALID_TARGET", "请选择分组")
	}
	group, err := s.groupRepo.GetByID(ctx, in.GroupID)
	if err != nil {
		return nil, infraerrors.BadRequest("INTELLIGENCE_INVALID_TARGET", "分组不存在或不可用")
	}
	if group == nil || !group.IsActive() {
		return nil, infraerrors.BadRequest("INTELLIGENCE_INVALID_TARGET", "分组已停用")
	}
	now := s.clock()
	target := &IntelligenceProbeTarget{
		GroupID:                  in.GroupID,
		GroupName:                group.Name,
		GroupPlatform:            group.Platform,
		Model:                    in.Model,
		Enabled:                  true,
		IntervalSeconds:          IntelligenceDefaultIntervalSeconds,
		AnimationEnabled:         true,
		AnimationIntervalSeconds: IntelligenceDefaultAnimationIntervalSeconds,
		AuditEnabled:             true,
		AuditIntervalSeconds:     IntelligenceDefaultAuditIntervalSeconds,
		AuditSections:            []string{"iq", "fingerprint"},
		AuditProtocol:            "auto",
		AuditTimeoutSeconds:      IntelligenceDefaultAuditTimeoutSeconds,
		NextProbeAt:              now,
		NextAnimationAt:          now,
		NextAuditAt:              now,
	}
	if in.Enabled != nil {
		target.Enabled = *in.Enabled
	}
	if in.IntervalSeconds != nil {
		target.IntervalSeconds = *in.IntervalSeconds
	}
	if in.AnimationEnabled != nil {
		target.AnimationEnabled = *in.AnimationEnabled
	}
	if in.AnimationIntervalSeconds != nil {
		target.AnimationIntervalSeconds = *in.AnimationIntervalSeconds
	}
	if in.AuditEnabled != nil {
		target.AuditEnabled = *in.AuditEnabled
	}
	if in.AuditIntervalSeconds != nil {
		target.AuditIntervalSeconds = *in.AuditIntervalSeconds
	}
	if in.AuditSections != nil {
		target.AuditSections = append([]string(nil), (*in.AuditSections)...)
	}
	if in.AuditProtocol != nil {
		target.AuditProtocol = strings.ToLower(strings.TrimSpace(*in.AuditProtocol))
	}
	if in.AuditTimeoutSeconds != nil {
		target.AuditTimeoutSeconds = *in.AuditTimeoutSeconds
	}
	if in.BaselineIQScore != nil {
		v := *in.BaselineIQScore
		target.BaselineIQScore = &v
	}
	applyIntelligenceTargetDefaults(target)
	if err := validateIntelligenceTarget(target); err != nil {
		return nil, err
	}
	if err := s.precheckTargetForGroup(ctx, group, target.Model); err != nil {
		return nil, err
	}
	if err := precheckTargetProtocol(group, target.AuditProtocol); err != nil {
		return nil, err
	}
	if err := s.repo.CreateIntelligenceTarget(ctx, target); err != nil {
		return nil, err
	}
	created, err := s.repo.GetIntelligenceTarget(ctx, target.ID)
	if err != nil {
		return nil, err
	}
	return created, nil
}

func (s *IntelligenceService) UpdateTarget(ctx context.Context, id int64, in IntelligenceProbeTargetInput) (*IntelligenceProbeTarget, error) {
	existing, err := s.repo.GetIntelligenceTarget(ctx, id)
	if err != nil {
		return nil, err
	}
	// 重新读取分组并刷新名称/平台：分组平台变化后目标里不能残留旧值。
	group, gErr := s.groupRepo.GetByID(ctx, existing.GroupID)
	if gErr != nil || group == nil {
		return nil, infraerrors.BadRequest("INTELLIGENCE_INVALID_TARGET", "分组不存在或已停用")
	}
	existing.GroupName = group.Name
	existing.GroupPlatform = group.Platform
	now := s.clock()
	var nextProbe, nextAnimation, nextAudit *time.Time
	modelChanged := false
	if model := strings.TrimSpace(in.Model); model != "" && model != existing.Model {
		existing.Model = model
		modelChanged = true
		if !in.ClearBaseline && in.BaselineIQScore == nil {
			existing.BaselineIQScore = nil
		}
	}
	if in.Enabled != nil {
		wasEnabled := existing.Enabled
		existing.Enabled = *in.Enabled
		if !wasEnabled && existing.Enabled {
			nextProbe = &now
			nextAnimation = &now
			nextAudit = &now
		}
	}
	if in.IntervalSeconds != nil {
		if *in.IntervalSeconds != existing.IntervalSeconds {
			next := now.Add(time.Duration(*in.IntervalSeconds) * time.Second)
			nextProbe = &next
		}
		existing.IntervalSeconds = *in.IntervalSeconds
	}
	if in.AnimationEnabled != nil {
		wasEnabled := existing.AnimationEnabled
		existing.AnimationEnabled = *in.AnimationEnabled
		if !wasEnabled && existing.AnimationEnabled {
			nextAnimation = &now
		}
	}
	if in.AnimationIntervalSeconds != nil {
		if *in.AnimationIntervalSeconds != existing.AnimationIntervalSeconds {
			next := now.Add(time.Duration(*in.AnimationIntervalSeconds) * time.Second)
			nextAnimation = &next
		}
		existing.AnimationIntervalSeconds = *in.AnimationIntervalSeconds
	}
	if in.AuditEnabled != nil {
		wasEnabled := existing.AuditEnabled
		existing.AuditEnabled = *in.AuditEnabled
		if !wasEnabled && existing.AuditEnabled {
			nextAudit = &now
		}
	}
	if in.AuditIntervalSeconds != nil {
		if *in.AuditIntervalSeconds != existing.AuditIntervalSeconds {
			next := now.Add(time.Duration(*in.AuditIntervalSeconds) * time.Second)
			nextAudit = &next
		}
		existing.AuditIntervalSeconds = *in.AuditIntervalSeconds
	}
	if in.AuditSections != nil {
		existing.AuditSections = append([]string(nil), (*in.AuditSections)...)
	}
	if in.AuditProtocol != nil {
		existing.AuditProtocol = strings.ToLower(strings.TrimSpace(*in.AuditProtocol))
	}
	if in.AuditTimeoutSeconds != nil {
		existing.AuditTimeoutSeconds = *in.AuditTimeoutSeconds
	}
	if in.ClearBaseline {
		existing.BaselineIQScore = nil
	} else if in.BaselineIQScore != nil {
		v := *in.BaselineIQScore
		existing.BaselineIQScore = &v
	}
	if modelChanged {
		nextProbe = &now
		nextAnimation = &now
		nextAudit = &now
	}
	if err := validateIntelligenceTarget(existing); err != nil {
		return nil, err
	}
	if err := s.precheckTargetForGroup(ctx, group, existing.Model); err != nil {
		return nil, err
	}
	if err := precheckTargetProtocol(group, existing.AuditProtocol); err != nil {
		return nil, err
	}
	if err := s.repo.UpdateIntelligenceTargetWithSchedule(ctx, existing, nextProbe, nextAnimation, nextAudit, modelChanged); err != nil {
		return nil, err
	}
	return s.repo.GetIntelligenceTarget(ctx, id)
}

// ListTargetDetections returns detection headers for one target, newest first.
func (s *IntelligenceService) ListTargetDetections(ctx context.Context, targetID int64, limit int) ([]IntelligenceDetection, error) {
	if targetID <= 0 {
		return nil, infraerrors.BadRequest("INTELLIGENCE_INVALID_TARGET", "无效的检测目标")
	}
	if _, err := s.repo.GetIntelligenceTarget(ctx, targetID); err != nil {
		return nil, err
	}
	return s.repo.ListTargetDetections(ctx, targetID, IntelligenceProbeKindReasoning, limit)
}

// ListTargetDetectionsForUser exposes detection headers only when the target's
// group is visible to the user; the model name is stripped from the payload.
func (s *IntelligenceService) ListTargetDetectionsForUser(ctx context.Context, userID, targetID int64, limit int) ([]IntelligenceDetection, error) {
	if targetID <= 0 {
		return nil, infraerrors.BadRequest("INTELLIGENCE_INVALID_TARGET", "无效的检测目标")
	}
	target, err := s.repo.GetIntelligenceTarget(ctx, targetID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureUserCanViewGroup(ctx, userID, target.GroupID, ErrIntelligenceTargetNotFound); err != nil {
		return nil, err
	}
	detections, err := s.repo.ListTargetDetections(ctx, targetID, IntelligenceProbeKindReasoning, limit)
	if err != nil {
		return nil, err
	}
	for i := range detections {
		detections[i].Model = ""
	}
	return detections, nil
}

// ListRunsByDetection returns the per-question detail rows of one detection.
func (s *IntelligenceService) ListRunsByDetection(ctx context.Context, detectionID int64, limit int) ([]IntelligenceProbeRunDetail, error) {
	if detectionID <= 0 {
		return nil, infraerrors.BadRequest("INTELLIGENCE_INVALID_DETECTION", "无效的检测记录")
	}
	runs, err := s.repo.ListIntelligenceProbeRunsByDetection(ctx, detectionID, limit)
	if err != nil {
		return nil, err
	}
	return mapProbeRunsToDetails(runs), nil
}

// ListRunsByDetectionForUser applies the same visibility and sanitization rules
// as ListTargetRunsForUser.
func (s *IntelligenceService) ListRunsByDetectionForUser(ctx context.Context, userID, detectionID int64, limit int) ([]IntelligenceProbeRunDetail, error) {
	runs, err := s.repo.ListIntelligenceProbeRunsByDetection(ctx, detectionID, limit)
	if err != nil {
		return nil, err
	}
	if len(runs) == 0 {
		return []IntelligenceProbeRunDetail{}, nil
	}
	target, err := s.repo.GetIntelligenceTarget(ctx, runs[0].TargetID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureUserCanViewGroup(ctx, userID, target.GroupID, ErrIntelligenceTargetNotFound); err != nil {
		return nil, err
	}
	return s.sanitizeRunsForUser(target, mapProbeRunsToDetails(runs)), nil
}

// mapProbeRunsToDetails projects run rows to the runs API detail shape.
func mapProbeRunsToDetails(runs []IntelligenceProbeRun) []IntelligenceProbeRunDetail {
	out := make([]IntelligenceProbeRunDetail, 0, len(runs))
	for _, run := range runs {
		out = append(out, IntelligenceProbeRunDetail{
			ID:             run.ID,
			TargetID:       run.TargetID,
			Kind:           run.Kind,
			QuestionID:     run.QuestionID,
			QuestionPrompt: intelligenceRunQuestionPrompt(run),
			Outcome:        run.Outcome,
			ErrorKind:      run.ErrorKind,
			ErrorMessage:   run.ErrorMessage,
			ExpectedAnswer: run.ExpectedAnswer,
			AnswerText:     run.AnswerText,
			RawResponse:    run.RawResponse,
			FirstTokenMs:   run.FirstTokenMs,
			DurationMs:     run.DurationMs,
			DetectionID:    run.DetectionID,
			CreatedAt:      run.CreatedAt,
		})
	}
	return out
}

func (s *IntelligenceService) DeleteTarget(ctx context.Context, id int64) error {
	keys, err := s.repo.DeleteIntelligenceTargetAndDisableProbeKeys(ctx, id)
	if err != nil {
		return err
	}
	if s.apiKeyCacheInvalidator != nil {
		invalidateCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		for _, key := range keys {
			s.apiKeyCacheInvalidator.InvalidateAuthCacheByKey(invalidateCtx, key)
		}
	}
	return nil
}

func (s *IntelligenceService) ResetTargetSchedule(ctx context.Context, id int64, kind string) error {
	target, err := s.repo.GetIntelligenceTarget(ctx, id)
	if err != nil {
		return err
	}
	if !target.Enabled {
		return infraerrors.BadRequest("INTELLIGENCE_TARGET_DISABLED", "检测目标已停用，请先启用")
	}
	now := s.clock()
	var nextProbe, nextAnimation, nextAudit *time.Time
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "probe", "reasoning", "":
		nextProbe = &now
	case "animation":
		if !target.AnimationEnabled {
			return infraerrors.BadRequest("INTELLIGENCE_ANIMATION_DISABLED", "请先启用动画题")
		}
		nextAnimation = &now
	case "audit":
		if !target.AuditEnabled {
			return infraerrors.BadRequest("INTELLIGENCE_AUDIT_DISABLED", "请先启用标准审计")
		}
		nextAudit = &now
	default:
		return infraerrors.BadRequest("INTELLIGENCE_INVALID_KIND", "不支持的检测类型")
	}
	return s.repo.UpdateIntelligenceTargetSchedule(ctx, id, nextProbe, nextAnimation, nextAudit)
}

// --- Status aggregation ---

type IntelligenceStatusItem struct {
	Target       IntelligenceProbeTarget    `json:"target"`
	Probe        IntelligenceProbeSummary   `json:"probe"`
	Animation    *IntelligenceArtifactMeta  `json:"animation"`
	AnimationRun *IntelligenceProbePoint    `json:"animation_run"`
	Audit        *IntelligenceAuditSnapshot `json:"audit"`
}

type IntelligenceAuditSnapshot struct {
	BaselineIQScore *float64                 `json:"baseline_iq_score"`
	Latest          *IntelligenceAuditResult `json:"latest"`
	Job             *IntelligenceAuditJob    `json:"job"`
}

type IntelligenceStatusResponse struct {
	UpdatedAt         time.Time                `json:"updated_at"`
	ChanshuiBaseURL   string                   `json:"chanshui_base_url"`
	GatewayBaseURL    string                   `json:"gateway_base_url"`
	GatewayConfigured bool                     `json:"gateway_configured"`
	Items             []IntelligenceStatusItem `json:"items"`
}

func (s *IntelligenceService) GetStatus(ctx context.Context) (*IntelligenceStatusResponse, error) {
	targets, err := s.repo.ListIntelligenceTargets(ctx)
	if err != nil {
		return nil, err
	}
	return s.buildStatus(ctx, targets, true)
}

// GetStatusForUser returns only targets whose group is accessible to the user
// and strips internal scheduler/chanshui metadata.
func (s *IntelligenceService) GetStatusForUser(ctx context.Context, userID int64) (*IntelligenceStatusResponse, error) {
	if userID <= 0 {
		return nil, infraerrors.Forbidden("INTELLIGENCE_USER_REQUIRED", "需要登录后查看")
	}
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if user.IsAdmin() {
		return s.GetStatus(ctx)
	}
	allowed, err := s.accessibleGroupIDsForUser(ctx, user)
	if err != nil {
		return nil, err
	}
	targets, err := s.repo.ListIntelligenceTargets(ctx)
	if err != nil {
		return nil, err
	}
	filtered := make([]IntelligenceProbeTarget, 0, len(targets))
	for _, target := range targets {
		if allowed[target.GroupID] {
			filtered = append(filtered, target)
		}
	}
	return s.buildStatus(ctx, filtered, false)
}

func (s *IntelligenceService) buildStatus(ctx context.Context, targets []IntelligenceProbeTarget, admin bool) (*IntelligenceStatusResponse, error) {
	now := s.clock()
	resp := &IntelligenceStatusResponse{
		UpdatedAt: now,
		Items:     make([]IntelligenceStatusItem, 0, len(targets)),
	}
	if admin {
		gatewayBaseURL := s.gatewayBaseURL(ctx)
		resp.ChanshuiBaseURL = s.chanshui.serviceURL()
		resp.GatewayBaseURL = gatewayBaseURL
		resp.GatewayConfigured = gatewayBaseURL != ""
	}
	if len(targets) == 0 {
		return resp, nil
	}

	targetIDs := make([]int64, 0, len(targets))
	groupIDs := make([]int64, 0, len(targets))
	seenGroups := map[int64]bool{}
	for _, target := range targets {
		targetIDs = append(targetIDs, target.ID)
		if !seenGroups[target.GroupID] {
			seenGroups[target.GroupID] = true
			groupIDs = append(groupIDs, target.GroupID)
		}
	}

	probeUserID := s.probeUserID(ctx)
	cacheRates, err := s.repo.CacheRatesIntelligence24h(ctx, groupIDs, now.Add(-IntelligenceDayWindow), probeUserID)
	if err != nil {
		return nil, err
	}
	runsByTarget, err := s.repo.ListIntelligenceStatusProbeRuns(ctx, targetIDs, IntelligenceProbeKindReasoning, IntelligenceRecentWindow)
	if err != nil {
		return nil, err
	}
	dayStatsByTarget, err := s.repo.CountIntelligenceProbeDayStatsBatch(ctx, targetIDs, IntelligenceProbeKindReasoning, now.Add(-IntelligenceDayWindow))
	if err != nil {
		return nil, err
	}
	animationsByTarget, err := s.repo.GetLatestIntelligenceAnimationArtifacts(ctx, targetIDs)
	if err != nil {
		return nil, err
	}
	animationRunsByTarget, err := s.repo.GetLatestIntelligenceProbeRuns(ctx, targetIDs, IntelligenceProbeKindAnimation)
	if err != nil {
		return nil, err
	}
	detectionsByTarget, err := s.repo.ListRecentIntelligenceDetections(ctx, targetIDs, IntelligenceProbeKindReasoning, IntelligenceRecentDetections)
	if err != nil {
		return nil, err
	}
	auditsByTarget, err := s.repo.GetLatestIntelligenceAuditResults(ctx, targetIDs)
	if err != nil {
		return nil, err
	}
	auditJobsByTarget, err := s.repo.GetLatestIntelligenceAuditJobs(ctx, targetIDs)
	if err != nil {
		return nil, err
	}

	for _, target := range targets {
		runs := runsByTarget[target.ID]
		dayStats := dayStatsByTarget[target.ID]
		var cachePtr *IntelligenceCacheRate
		if rate, ok := cacheRates[target.GroupID]; ok && rate.Requests > 0 {
			rateCopy := rate
			cachePtr = &rateCopy
		}
		summary := summarizeIntelligenceProbes(runs, dayStats, cachePtr, now)
		if dets := detectionsByTarget[target.ID]; len(dets) > 0 {
			applyDetectionSummary(&summary, dets)
		}
		if len(runs) > 0 {
			summary.LatestQuestion = intelligenceRunQuestionPrompt(runs[0])
		}
		item := IntelligenceStatusItem{
			Target: target,
			Probe:  summary,
		}
		if meta := animationsByTarget[target.ID]; meta != nil {
			item.Animation = meta
		}
		if latestAnim := animationRunsByTarget[target.ID]; latestAnim != nil {
			point := intelligenceProbePointForRun(*latestAnim)
			item.AnimationRun = &point
		}
		item.Audit = &IntelligenceAuditSnapshot{
			BaselineIQScore: target.BaselineIQScore,
			Latest:          auditsByTarget[target.ID],
			Job:             auditJobsByTarget[target.ID],
		}
		resp.Items = append(resp.Items, item)
	}
	if !admin {
		sanitizeIntelligenceStatusForUser(resp)
	}
	return resp, nil
}

func sanitizeIntelligenceDecisionReason(status string) string {
	switch status {
	case IntelligenceDecisionNormal:
		return "IQ 与基线相比处于正常范围"
	case IntelligenceDecisionDegraded:
		return "IQ 明显低于基线"
	case IntelligenceDecisionObserving:
		return "标准审计基线建立中"
	case IntelligenceDecisionWatered:
		return "模型指纹与期望模型不一致"
	case IntelligenceDecisionIncomplete:
		return "IQ 证据不完整"
	case IntelligenceDecisionError:
		return "标准审计失败"
	default:
		return ""
	}
}

func sanitizeIntelligenceStatusForUser(resp *IntelligenceStatusResponse) {
	if resp == nil {
		return
	}
	resp.ChanshuiBaseURL = ""
	resp.GatewayBaseURL = ""
	resp.GatewayConfigured = false
	for i := range resp.Items {
		item := &resp.Items[i]
		if item.Probe.LatestDetection != nil {
			item.Probe.LatestDetection.Model = ""
		}
		item.Target.AuditSections = nil
		item.Target.AuditProtocol = ""
		item.Target.AuditTimeoutSeconds = 0
		item.Target.BaselineIQScore = nil
		item.Target.NextProbeAt = time.Time{}
		item.Target.NextAnimationAt = time.Time{}
		item.Target.NextAuditAt = time.Time{}
		// Probe summary: hide raw upstream error text and the probe question.
		item.Probe.LatestQuestion = ""
		for j := range item.Probe.Runs {
			item.Probe.Runs[j].ErrorMessage = ""
		}
		if item.AnimationRun != nil {
			item.AnimationRun.ErrorMessage = ""
		}
		if item.Audit == nil {
			continue
		}
		item.Audit.BaselineIQScore = nil
		if item.Audit.Latest != nil {
			item.Audit.Latest.AuditID = ""
			item.Audit.Latest.DecisionReason = sanitizeIntelligenceDecisionReason(item.Audit.Latest.DecisionStatus)
			item.Audit.Latest.ErrorMessage = ""
			item.Audit.Latest.Probes = []IntelligenceAuditProbe{}
		}
		if item.Audit.Job != nil {
			item.Audit.Job.ID = 0
			item.Audit.Job.ServiceURL = ""
			item.Audit.Job.PollURL = ""
			item.Audit.Job.AuditID = ""
			item.Audit.Job.ErrorMessage = ""
			item.Audit.Job.ExpiresAt = 0
		}
	}
}

func (s *IntelligenceService) accessibleGroupIDsForUser(ctx context.Context, user *User) (map[int64]bool, error) {
	allowed := map[int64]bool{}
	if user == nil {
		return allowed, nil
	}
	groups, err := s.groupRepo.ListActive(ctx)
	if err != nil {
		return nil, err
	}
	var subscribed map[int64]bool
	if s.userSubRepo != nil {
		subs, err := s.userSubRepo.ListActiveByUserID(ctx, user.ID)
		if err != nil {
			return nil, err
		}
		subscribed = make(map[int64]bool, len(subs))
		now := s.clock()
		for _, sub := range subs {
			if sub.Status == SubscriptionStatusActive && now.Before(sub.ExpiresAt) {
				subscribed[sub.GroupID] = true
			}
		}
	}
	for _, group := range groups {
		if group.IsSubscriptionType() {
			if subscribed[group.ID] {
				allowed[group.ID] = true
			}
			continue
		}
		if user.CanBindGroup(group.ID, group.IsExclusive) {
			allowed[group.ID] = true
		}
	}
	return allowed, nil
}

func (s *IntelligenceService) ListTargetRuns(ctx context.Context, targetID int64, kind string, limit int) ([]IntelligenceProbeRunDetail, error) {
	if targetID <= 0 {
		return nil, infraerrors.BadRequest("INTELLIGENCE_INVALID_TARGET", "无效的检测目标")
	}
	target, err := s.repo.GetIntelligenceTarget(ctx, targetID)
	if err != nil {
		return nil, err
	}
	return s.listTargetRuns(ctx, target, kind, limit)
}

// ListTargetRunsForUser returns runs only when the target belongs to a group
// the user can access.
func (s *IntelligenceService) ListTargetRunsForUser(ctx context.Context, userID, targetID int64, kind string, limit int) ([]IntelligenceProbeRunDetail, error) {
	if targetID <= 0 {
		return nil, infraerrors.BadRequest("INTELLIGENCE_INVALID_TARGET", "无效的检测目标")
	}
	target, err := s.repo.GetIntelligenceTarget(ctx, targetID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureUserCanViewGroup(ctx, userID, target.GroupID, ErrIntelligenceTargetNotFound); err != nil {
		return nil, err
	}
	details, err := s.listTargetRuns(ctx, target, kind, limit)
	if err != nil {
		return nil, err
	}
	return s.sanitizeRunsForUser(target, details), nil
}

// sanitizeRunsForUser builds the user-facing projection of probe runs: raw
// model output, probe questions, expected answers and raw upstream error
// text are stripped. The repository already scopes runs to the target's
// current model (JOIN ... AND r.model = t.model), so old-model runs never
// reach this function.
func (s *IntelligenceService) sanitizeRunsForUser(_ *IntelligenceProbeTarget, runs []IntelligenceProbeRunDetail) []IntelligenceProbeRunDetail {
	out := make([]IntelligenceProbeRunDetail, 0, len(runs))
	for _, run := range runs {
		out = append(out, IntelligenceProbeRunDetail{
			ID:           run.ID,
			TargetID:     run.TargetID,
			Kind:         run.Kind,
			Outcome:      run.Outcome,
			ErrorKind:    run.ErrorKind,
			ErrorMessage: "",
			FirstTokenMs: run.FirstTokenMs,
			DurationMs:   run.DurationMs,
			DetectionID:  run.DetectionID,
			CreatedAt:    run.CreatedAt,
		})
	}
	return out
}

func (s *IntelligenceService) ensureUserCanViewGroup(ctx context.Context, userID, groupID int64, notFound error) error {
	if userID <= 0 {
		return notFound
	}
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			return notFound
		}
		return err
	}
	if user.IsAdmin() {
		return nil
	}
	allowed, err := s.accessibleGroupIDsForUser(ctx, user)
	if err != nil {
		return err
	}
	if !allowed[groupID] {
		return notFound
	}
	return nil
}

func (s *IntelligenceService) listTargetRuns(ctx context.Context, target *IntelligenceProbeTarget, kind string, limit int) ([]IntelligenceProbeRunDetail, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind == "" {
		kind = IntelligenceProbeKindReasoning
	}
	if kind != IntelligenceProbeKindReasoning && kind != IntelligenceProbeKindAnimation {
		return nil, infraerrors.BadRequest("INTELLIGENCE_INVALID_KIND", "不支持的检测类型")
	}
	if limit <= 0 {
		limit = IntelligenceRecentWindow
	}
	if limit > 100 {
		limit = 100
	}
	runs, err := s.repo.ListRecentIntelligenceProbeRuns(ctx, target.ID, kind, limit)
	if err != nil {
		return nil, err
	}
	out := make([]IntelligenceProbeRunDetail, 0, len(runs))
	for _, run := range runs {
		out = append(out, IntelligenceProbeRunDetail{
			ID:             run.ID,
			TargetID:       run.TargetID,
			Kind:           run.Kind,
			QuestionID:     run.QuestionID,
			QuestionPrompt: intelligenceRunQuestionPrompt(run),
			Outcome:        run.Outcome,
			ErrorKind:      run.ErrorKind,
			ErrorMessage:   run.ErrorMessage,
			ExpectedAnswer: run.ExpectedAnswer,
			AnswerText:     run.AnswerText,
			RawResponse:    run.RawResponse,
			FirstTokenMs:   run.FirstTokenMs,
			DurationMs:     run.DurationMs,
			CreatedAt:      run.CreatedAt,
		})
	}
	return out, nil
}

func intelligenceProbePointForRun(run IntelligenceProbeRun) IntelligenceProbePoint {
	return IntelligenceProbePoint{
		ID:           run.ID,
		Outcome:      run.Outcome,
		ErrorKind:    run.ErrorKind,
		ErrorMessage: run.ErrorMessage,
		FirstTokenMs: run.FirstTokenMs,
		DurationMs:   run.DurationMs,
		CreatedAt:    run.CreatedAt,
	}
}

func (s *IntelligenceService) GetArtifact(ctx context.Context, id int64) (*IntelligenceProbeArtifact, error) {
	artifact, err := s.repo.GetIntelligenceArtifact(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.decorateArtifact(artifact, 0), nil
}

// GetArtifactForUser returns an artifact only when its target group is visible
// to the user.
func (s *IntelligenceService) GetArtifactForUser(ctx context.Context, userID, id int64) (*IntelligenceProbeArtifact, error) {
	artifact, err := s.repo.GetIntelligenceArtifact(ctx, id)
	if err != nil {
		return nil, err
	}
	target, err := s.repo.GetIntelligenceTarget(ctx, artifact.TargetID)
	if err != nil {
		if errors.Is(err, ErrIntelligenceTargetNotFound) {
			return nil, ErrIntelligenceArtifactNotFound
		}
		return nil, err
	}
	if artifact.Model != "" && target.Model != "" && artifact.Model != target.Model {
		return nil, ErrIntelligenceArtifactNotFound
	}
	if err := s.ensureUserCanViewGroup(ctx, userID, target.GroupID, ErrIntelligenceArtifactNotFound); err != nil {
		return nil, err
	}
	return s.decorateArtifact(artifact, userID), nil
}

func (s *IntelligenceService) decorateArtifact(artifact *IntelligenceProbeArtifact, userID int64) *IntelligenceProbeArtifact {
	if artifact == nil {
		return nil
	}
	artifact.HTML = intelligenceAnimationSandboxDocument(artifact.HTML)
	artifact.RenderURL = s.artifactRenderURL(artifact, userID)
	return artifact
}

// artifactRenderTokenPayload formats the signed payload bound to an artifact
// render token: artifact id, an optional user id (0 = admin/unbound) and the
// expiry unix timestamp. Binding the user id prevents a render URL issued for
// one user's artifact list from being replayed by another user.
func artifactRenderTokenPayload(id, userID, exp int64) string {
	return fmt.Sprintf("%d:%d:%d", id, userID, exp)
}

func (s *IntelligenceService) artifactRenderURL(artifact *IntelligenceProbeArtifact, userID int64) string {
	if len(s.renderSecret) == 0 || artifact == nil {
		return ""
	}
	exp := s.clock().Add(intelligenceArtifactRenderTokenTTL).Unix()
	mac := hmac.New(sha256.New, s.renderSecret)
	_, _ = mac.Write([]byte(artifactRenderTokenPayload(artifact.ID, userID, exp)))
	return fmt.Sprintf("/api/v1/intelligence/artifacts/%d/render?token=%d.%d.%s", artifact.ID, userID, exp, hex.EncodeToString(mac.Sum(nil)))
}

// ResolveArtifactRender validates a short-lived render token and returns the
// sandbox-wrapped document for the same-origin render endpoint. The token
// payload includes artifact id, optional user id and expiry; the artifact's
// target must still exist, still have the same model, and the group must
// still be visible to the bound user.
func (s *IntelligenceService) ResolveArtifactRender(ctx context.Context, id int64, token string) (*IntelligenceProbeArtifact, error) {
	if id <= 0 {
		return nil, ErrIntelligenceArtifactNotFound
	}
	if len(s.renderSecret) == 0 {
		return nil, ErrIntelligenceRenderTokenInvalid
	}
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil, ErrIntelligenceRenderTokenInvalid
	}
	userID, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || userID < 0 {
		return nil, ErrIntelligenceRenderTokenInvalid
	}
	exp, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || s.clock().Unix() >= exp {
		return nil, ErrIntelligenceRenderTokenInvalid
	}
	mac := hmac.New(sha256.New, s.renderSecret)
	_, _ = mac.Write([]byte(artifactRenderTokenPayload(id, userID, exp)))
	provided, err := hex.DecodeString(parts[2])
	if err != nil || !hmac.Equal(mac.Sum(nil), provided) {
		return nil, ErrIntelligenceRenderTokenInvalid
	}
	artifact, err := s.repo.GetIntelligenceArtifact(ctx, id)
	if err != nil {
		return nil, err
	}
	target, err := s.repo.GetIntelligenceTarget(ctx, artifact.TargetID)
	if err != nil {
		if errors.Is(err, ErrIntelligenceTargetNotFound) {
			return nil, ErrIntelligenceArtifactNotFound
		}
		return nil, err
	}
	if artifact.Model != "" && target.Model != "" && artifact.Model != target.Model {
		return nil, ErrIntelligenceArtifactNotFound
	}
	if userID > 0 {
		if err := s.ensureUserCanViewGroup(ctx, userID, target.GroupID, ErrIntelligenceArtifactNotFound); err != nil {
			return nil, err
		}
	}
	artifact.HTML = intelligenceAnimationSandboxDocument(artifact.HTML)
	return artifact, nil
}

func intelligenceWriteContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
}

func (s *IntelligenceService) insertProbeRun(ctx context.Context, run *IntelligenceProbeRun) (int64, error) {
	writeCtx, cancel := intelligenceWriteContext(ctx)
	defer cancel()
	id, err := s.repo.InsertIntelligenceProbeRun(writeCtx, run)
	if err != nil {
		logger.LegacyPrintf("service.intelligence", "[Intelligence] insert probe run target=%d kind=%s error: %v", run.TargetID, run.Kind, err)
	}
	return id, err
}

func (s *IntelligenceService) markProbeRun(ctx context.Context, targetID int64, started, next time.Time, animation bool, retryPending bool) {
	writeCtx, cancel := intelligenceWriteContext(ctx)
	defer cancel()
	var err error
	if animation {
		err = s.repo.MarkIntelligenceAnimationRun(writeCtx, targetID, started, next, retryPending)
	} else {
		err = s.repo.MarkIntelligenceProbeRun(writeCtx, targetID, started, next)
	}
	if err != nil {
		logger.LegacyPrintf("service.intelligence", "[Intelligence] mark probe run target=%d animation=%v error: %v", targetID, animation, err)
	}
}

func (s *IntelligenceService) insertProbeArtifact(ctx context.Context, artifact *IntelligenceProbeArtifact) {
	writeCtx, cancel := intelligenceWriteContext(ctx)
	defer cancel()
	if err := s.repo.InsertIntelligenceProbeArtifact(writeCtx, artifact); err != nil {
		logger.LegacyPrintf("service.intelligence", "[Intelligence] insert artifact target=%d run=%d error: %v", artifact.TargetID, artifact.RunID, err)
	}
}

// intelligenceAnimationFirstTokenTimeout / intelligenceAnimationIdleTimeout
// 返回动画题首 token / chunk 间空闲超时（默认 60s；测试可用包内变量覆盖）。
var (
	intelligenceAnimationFirstTokenTimeoutOverride time.Duration
	intelligenceAnimationIdleTimeoutOverride       time.Duration
)

func intelligenceAnimationFirstTokenTimeout() time.Duration {
	if intelligenceAnimationFirstTokenTimeoutOverride > 0 {
		return intelligenceAnimationFirstTokenTimeoutOverride
	}
	return intelligenceProbeAnimationFirstTokenTimeout
}

func intelligenceAnimationIdleTimeout() time.Duration {
	if intelligenceAnimationIdleTimeoutOverride > 0 {
		return intelligenceAnimationIdleTimeoutOverride
	}
	return intelligenceProbeAnimationIdleTimeout
}

// RunLightProbe executes ONE reasoning detection: a batch of
// IntelligenceDetectionQuestionCount questions asked to the target, answered
// X/N aggregated on an intelligence_probe_detections row with per-question
// detail rows linked by detection_id. Scheduling semantics are unchanged:
// next_probe_at advances by interval_seconds from this run's start.
func (s *IntelligenceService) RunLightProbe(ctx context.Context, target IntelligenceProbeTarget) {
	started := s.clock()
	// 检测级并发上限：同时最多 intelligenceMaxConcurrentDetections 个检测在跑。
	// 非阻塞尝试获取：拿不到槽位（或 ctx 已取消）直接 return，不建检测行、不推进
	// 调度；该目标保持原 next_probe_at，由下一轮 ListDue 自然再取（见 runner 注释的最坏耗时推导）。
	if !acquireIntelligenceDetectionSlot(ctx) {
		logger.LegacyPrintf("service.intelligence", "[Intelligence] detection concurrency limit reached; defer target=%d to next cycle", target.ID)
		return
	}
	defer releaseIntelligenceDetectionSlot()

	next := started.Add(time.Duration(target.IntervalSeconds) * time.Second)
	defer func() {
		s.markProbeRun(ctx, target.ID, started, next, false, false)
	}()

	apiKey, err := s.EnsureProbeAPIKey(ctx, target.GroupID)
	if err != nil {
		run := &IntelligenceProbeRun{
			TargetID: target.ID, GroupID: target.GroupID, Model: target.Model,
			Kind: IntelligenceProbeKindReasoning, Outcome: IntelligenceOutcomeError,
			ErrorKind: "probe_key", ErrorMessage: "无法创建内部探测凭证",
		}
		_, _ = s.insertProbeRun(ctx, run)
		return
	}

	// Deterministic seed stored on the detection row so any detection can be
	// reproduced for debugging/tests. Questions are generated BEFORE the
	// detection row is created so QuestionCount always equals the real batch
	// size (generator may return fewer than the nominal 50 under dedup limits);
	// an empty batch still produces a completed zero-count detection so the
	// aggregate stays consistent with its (empty) detail rows.
	seed := int64(started.UnixNano()) + target.ID*7919
	questions := generateIntelligenceDetectionQuestions(seed, IntelligenceDetectionQuestionCount)
	if len(questions) == 0 {
		logger.LegacyPrintf("service.intelligence", "[Intelligence] question generation returned empty set for target=%d seed=%d", target.ID, seed)
	}
	detection := &IntelligenceDetection{
		TargetID: target.ID, GroupID: target.GroupID, Model: target.Model,
		Kind: IntelligenceProbeKindReasoning, Seed: seed,
		QuestionCount: len(questions),
	}
	createCtx, cancelCreate := intelligenceWriteContext(ctx)
	detectionID, createErr := s.repo.CreateIntelligenceDetection(createCtx, detection)
	cancelCreate()
	if createErr != nil {
		logger.LegacyPrintf("service.intelligence", "[Intelligence] create detection failed target=%d error: %v", target.ID, createErr)
		detectionID = 0
	}

	var mu sync.Mutex
	correct, wrong, errs := 0, 0, 0
	type indexedQuestion struct {
		index int
		item  intelligenceQuestion
	}
	items := make([]indexedQuestion, 0, len(questions))
	for idx, q := range questions {
		items = append(items, indexedQuestion{index: idx, item: q})
	}
	runWithWorkers(items, intelligenceDetectionWorkers, func(iq indexedQuestion) {
		q := iq.item
		run := &IntelligenceProbeRun{
			TargetID:       target.ID,
			GroupID:        target.GroupID,
			Model:          target.Model,
			Kind:           IntelligenceProbeKindReasoning,
			QuestionID:     fmt.Sprintf("%d:%d:%s", detectionID, iq.index+1, q.ID),
			QuestionPrompt: q.Prompt,
			ExpectedAnswer: q.Expected,
			DetectionID:    detectionID,
		}
		if !acquireIntelligenceProbeSlot(ctx) {
			run.Outcome = IntelligenceOutcomeError
			run.ErrorKind = "cancelled"
			run.ErrorMessage = "探测调度被取消"
			mu.Lock()
			errs++
			mu.Unlock()
			_, _ = s.insertProbeRun(ctx, run)
			return
		}
		// defer 成对释放，防止 RunProbe panic 泄漏全局槽位。
		result := func() IntelligenceProbeHTTPResult {
			defer releaseIntelligenceProbeSlot()
			return s.probeClient.RunProbe(ctx, apiKey, target.Model, target.GroupPlatform,
				intelligenceReasoningPromptFor(q),
				intelligenceProbeReasoningTimeout, intelligenceProbeReasoningTokens, intelligenceProbeMaxReasoningResponseBytes)
		}()
		run.FirstTokenMs = result.FirstTokenMs
		run.DurationMs = result.DurationMs
		run.RawResponse = result.RawResponse
		if result.failed() {
			run.Outcome = IntelligenceOutcomeError
			run.ErrorKind = result.ErrorKind
			run.ErrorMessage = result.ErrorMessage
			mu.Lock()
			errs++
			mu.Unlock()
			_, _ = s.insertProbeRun(ctx, run)
			return
		}
		passed, answer := judgeIntelligenceProbeAnswer(q, result.Text)
		run.AnswerText = answer
		if passed {
			run.Outcome = IntelligenceOutcomePass
		} else {
			run.Outcome = IntelligenceOutcomeWrong
		}
		mu.Lock()
		if passed {
			correct++
		} else {
			wrong++
		}
		mu.Unlock()
		_, _ = s.insertProbeRun(ctx, run)
	})

	if detectionID > 0 {
		finishCtx, cancelFinish := intelligenceWriteContext(ctx)
		if err := s.repo.FinishIntelligenceDetection(finishCtx, detectionID, correct, wrong, errs,
			time.Since(started).Milliseconds(), s.clock()); err != nil {
			logger.LegacyPrintf("service.intelligence", "[Intelligence] finish detection=%d error: %v", detectionID, err)
		}
		cancelFinish()
	}
}

// intelligenceMaxConcurrentDetections 限制同时进行的检测数：最坏 2 个检测 ×
// 50 题共享全局 16 个请求槽 ≈ ceil(100/16)=7 波 × 120s ≈ 14m < 20m 单轮周期。
const intelligenceMaxConcurrentDetections = 2

var intelligenceDetectionSem = make(chan struct{}, intelligenceMaxConcurrentDetections)

// acquireIntelligenceDetectionSlot 是非阻塞的尝试获取：槽位已满立即返回
// false，调用方（RunLightProbe）直接 return——不建检测行、不推进 next_probe_at，
// 到期目标由 ListDueIntelligenceProbeTargets 在后续 tick 自然再取，不丢。
// 先检查取消是为了让已取消的 ctx 与"槽满"一样走提前返回路径。
func acquireIntelligenceDetectionSlot(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	default:
	}
	select {
	case intelligenceDetectionSem <- struct{}{}:
		return true
	default:
		return false
	}
}

func releaseIntelligenceDetectionSlot() {
	select {
	case <-intelligenceDetectionSem:
	default:
	}
}

// acquireIntelligenceProbeSlot blocks until a global probe request slot frees
// up or ctx is done; releaseIntelligenceProbeSlot hands it back.
var intelligenceProbeRequestSem = make(chan struct{}, intelligenceMaxConcurrentProbeRequests)

func acquireIntelligenceProbeSlot(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	default:
	}
	select {
	case intelligenceProbeRequestSem <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func releaseIntelligenceProbeSlot() {
	select {
	case <-intelligenceProbeRequestSem:
	default:
	}
}

// RunAnimationProbe runs one animation (pelican) probe. A timeout failure is
// retried once after intelligenceProbeAnimationRetryDelay instead of waiting
// the full animation_interval_seconds. Whether this run is itself the owed
// short retry is tracked persistently on the target row
// (intelligence_probe_targets.animation_retry_pending, migration 262), so the
// state survives restarts and cannot get stuck:
//   - normal run times out            -> next = started+retryDelay, flag = true
//   - owed retry fails (any reason)   -> next = started+interval, flag = false
//   - any other outcome               -> next = started+interval, flag = false
//
// Thus every fresh timeout earns exactly one short retry; later timeouts earn
// another one again.
func (s *IntelligenceService) RunAnimationProbe(ctx context.Context, target IntelligenceProbeTarget) {
	started := s.clock()
	intervalNext := started.Add(time.Duration(target.AnimationIntervalSeconds) * time.Second)
	next := intervalNext
	retryPending := false
	isOwedShortRetry := target.AnimationRetryPending
	defer func() {
		s.markProbeRun(ctx, target.ID, started, next, true, retryPending)
	}()

	run := &IntelligenceProbeRun{
		TargetID:       target.ID,
		GroupID:        target.GroupID,
		Model:          target.Model,
		Kind:           IntelligenceProbeKindAnimation,
		QuestionID:     "pelican",
		QuestionPrompt: intelligenceAnimationPrompt,
	}
	apiKey, err := s.EnsureProbeAPIKey(ctx, target.GroupID)
	if err != nil {
		run.Outcome = IntelligenceOutcomeError
		run.ErrorKind = "probe_key"
		run.ErrorMessage = "无法创建内部探测凭证"
		_, _ = s.insertProbeRun(ctx, run)
		return
	}
	result := s.probeClient.RunProbeWithOptions(ctx, apiKey, target.Model, target.GroupPlatform, intelligenceAnimationPrompt,
		IntelligenceProbeOptions{
			// 动画题不限制 max_tokens（chat/completions 不发送该字段；
			// /v1/messages 由客户端使用足够大的默认值）。
			MaxTokens:         0,
			MaxResponseBytes:  intelligenceProbeMaxAnimationResponseBytes,
			FirstTokenTimeout: intelligenceAnimationFirstTokenTimeout(),
			IdleTimeout:       intelligenceAnimationIdleTimeout(),
			MaxDuration:       intelligenceProbeAnimationMaxDuration,
		})
	run.FirstTokenMs = result.FirstTokenMs
	run.DurationMs = result.DurationMs
	run.RawResponse = result.RawResponse
	if result.failed() {
		run.Outcome = IntelligenceOutcomeError
		run.ErrorKind = result.ErrorKind
		run.ErrorMessage = result.ErrorMessage
		if result.ErrorKind == intelligenceProbeTimeoutErrorKind && !isOwedShortRetry {
			// 普通 interval run timeout：安排一次短退避重试（不等整个 animation interval），
			// 并在目标行上持久化"欠一次短重试"标记。
			next = started.Add(intelligenceProbeAnimationRetryDelay)
			retryPending = true
		} else {
			// 欠着的短重试再次失败（无论 timeout 还是其他错误）或非 timeout 失败：
			// 回到正常 interval 并清除标记。
			next = intervalNext
			retryPending = false
		}
		_, _ = s.insertProbeRun(ctx, run)
		return
	}
	html, hasSVG, hasAnimation, ok := sanitizeIntelligenceAnimationHTML(result.Text)
	if !ok || !hasAnimation {
		run.Outcome = IntelligenceOutcomeError
		run.ErrorKind = "invalid_artifact"
		if ok {
			run.ErrorMessage = "模型只返回了静态 SVG，未包含可播放的动画"
		} else {
			run.ErrorMessage = "模型未返回有效的 HTML/SVG 动画"
		}
		_, _ = s.insertProbeRun(ctx, run)
		return
	}
	run.Outcome = IntelligenceOutcomePass
	run.AnswerText = "SVG"
	// 成功：清除可能残留的短重试标记，回到正常 interval。
	next = intervalNext
	retryPending = false
	runID, insertErr := s.insertProbeRun(ctx, run)
	if insertErr != nil {
		return
	}
	artifact := &IntelligenceProbeArtifact{
		RunID:        runID,
		TargetID:     target.ID,
		HTML:         html,
		HTMLBytes:    len(html),
		HasSVG:       hasSVG,
		HasAnimation: hasAnimation,
	}
	s.insertProbeArtifact(ctx, artifact)
}

// auditBaseURLDiagnosis describes why a stored audit base URL was rejected
// (empty string when the effective URL is valid or not configured).
type auditBaseURLDiagnosis struct {
	EffectiveURL     string
	StoredRejected   bool
	StoredRejectWhy  string
	SiteURLRejected  bool
	SiteURLRejectWhy string
}

// auditBaseURLDiag resolves the effective audit callback URL and records any
// silent fallback so GetSettings can surface it to administrators.
func (s *IntelligenceService) auditBaseURLDiag(ctx context.Context) auditBaseURLDiagnosis {
	var diag auditBaseURLDiagnosis
	if override := strings.TrimRight(strings.TrimSpace(s.gatewayBaseURLOverride), "/"); override != "" {
		diag.EffectiveURL = override
		return diag
	}
	if s.settingService != nil {
		if stored := s.settingService.GetStoredIntelligenceAuditBaseURL(ctx); stored != "" {
			if err := validateIntelligenceAuditBaseURL(stored); err == nil && s.isAllowedAuditOrigin(ctx, stored) {
				diag.EffectiveURL = stored
				return diag
			} else {
				diag.StoredRejected = true
				if err != nil {
					diag.StoredRejectWhy = err.Error()
				} else {
					diag.StoredRejectWhy = "审计回调地址不属于允许的站点来源"
				}
				logger.LegacyPrintf("service.intelligence", "[Intelligence] stored audit base URL rejected (%s); falling back to site URL", diag.StoredRejectWhy)
			}
		}
		if fallback := strings.TrimRight(strings.TrimSpace(s.settingService.GetFrontendURL(ctx)), "/"); fallback != "" {
			if err := validateIntelligenceAuditBaseURL(fallback); err == nil {
				diag.EffectiveURL = fallback
				return diag
			} else {
				diag.SiteURLRejected = true
				diag.SiteURLRejectWhy = err.Error()
				logger.LegacyPrintf("service.intelligence", "[Intelligence] configured site URL is not a valid audit callback (%s); ignoring", err.Error())
			}
		}
	}
	return diag
}

func (s *IntelligenceService) gatewayBaseURL(ctx context.Context) string {
	return s.auditBaseURLDiag(ctx).EffectiveURL
}

// SiteURL returns the configured site base URL without reading unrelated
// intelligence settings (used by the render endpoint for frame-ancestors).
func (s *IntelligenceService) SiteURL(ctx context.Context) string {
	if s == nil || s.settingService == nil {
		return ""
	}
	return strings.TrimRight(strings.TrimSpace(s.settingService.GetFrontendURL(ctx)), "/")
}

func urlOrigin(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "*" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return ""
	}
	port := u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		return scheme + "://" + host + ":" + port
	}
	return scheme + "://" + host
}

func isDisallowedAuditIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return false
	}
	if ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		// CGNAT 100.64.0.0/10
		if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
			return true
		}
		// Documentation, benchmarking, and reserved IPv4 ranges.
		if v4[0] == 192 && v4[1] == 0 && v4[2] == 2 {
			return true
		}
		if v4[0] == 198 && v4[1] == 51 && v4[2] == 100 {
			return true
		}
		if v4[0] == 203 && v4[1] == 0 && v4[2] == 113 {
			return true
		}
		if v4[0] == 198 && (v4[1] == 18 || v4[1] == 19) {
			return true
		}
		if v4[0] == 192 && v4[1] == 0 && v4[2] == 0 {
			return true
		}
		if v4[0] >= 240 {
			return true
		}
		return false
	}
	if v6 := ip.To16(); v6 != nil {
		// Unique local fc00::/7 and documentation 2001:db8::/32.
		if v6[0]&0xfe == 0xfc {
			return true
		}
		if v6[0] == 0x20 && v6[1] == 0x01 && v6[2] == 0x0d && v6[3] == 0xb8 {
			return true
		}
	}
	return false
}

func validateIntelligenceAuditBaseURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Host == "" {
		return errors.New("审计回调地址需为完整的 http(s) URL")
	}
	if u.User != nil {
		return errors.New("审计回调地址不能包含用户信息")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return errors.New("审计回调地址不能包含查询参数或片段")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return errors.New("审计回调地址仅支持 http(s)")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return errors.New("审计回调地址缺少主机名")
	}
	if strings.Contains(host, "%") {
		return errors.New("审计回调地址不能包含 IPv6 zone")
	}
	isLoopbackHost := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() {
			isLoopbackHost = true
		} else if isDisallowedAuditIP(ip) {
			return errors.New("审计回调地址不能使用内网或保留地址")
		}
	}
	if port := u.Port(); port != "" {
		allowedPort := port == "443" || (scheme == "http" && port == "80")
		if !allowedPort && !isLoopbackHost {
			return errors.New("审计回调地址仅允许使用默认端口（443），本地调试除外")
		}
	}
	if scheme != "https" && !isLoopbackHost {
		return errors.New("审计回调地址需使用 HTTPS（仅本地调试允许 http://localhost）")
	}
	// Hostnames (not literal IPs) are resolved lazily at dial time by the
	// chanshui client's DialContext guard so DNS rebinding cannot reach
	// private addresses; see intelligenceAuditDialControl.
	return nil
}

// validateResolvedAuditIP rejects private/reserved IPs after DNS resolution,
// except loopback addresses when an explicit local-debug switch is enabled.
func validateResolvedAuditIP(ip net.IP, allowLoopback bool) error {
	if ip == nil {
		return errors.New("无法解析审计回调地址")
	}
	if ip.IsLoopback() {
		if allowLoopback {
			return nil
		}
		return errors.New("审计回调地址不能指向回环地址")
	}
	if isDisallowedAuditIP(ip) {
		return errors.New("审计回调地址不能指向内网或保留地址")
	}
	return nil
}

func (s *IntelligenceService) isAllowedAuditOrigin(ctx context.Context, raw string) bool {
	target := urlOrigin(raw)
	if target == "" {
		return false
	}
	candidates := append([]string(nil), s.allowedAuditOrigins...)
	if s.settingService != nil {
		candidates = append(candidates, s.settingService.GetFrontendURL(ctx))
	}
	for _, candidate := range candidates {
		if urlOrigin(candidate) == target {
			return true
		}
	}
	return false
}

// IntelligenceSettings is the admin-editable configuration for standard audits.
type IntelligenceSettings struct {
	AuditBaseURL          string `json:"audit_base_url"`
	EffectiveAuditBaseURL string `json:"effective_audit_base_url"`
	SiteURL               string `json:"site_url"`
	ChanshuiBaseURL       string `json:"chanshui_base_url"`
	// AuditBaseURLRejected is true when the stored audit_base_url is invalid or
	// not an allowed origin, so the effective URL silently fell back to the
	// site URL. Admins should surface AuditBaseURLRejectReason.
	AuditBaseURLRejected     bool   `json:"audit_base_url_rejected"`
	AuditBaseURLRejectReason string `json:"audit_base_url_reject_reason,omitempty"`
	// SiteURLRejected is true when the configured site URL is not a valid
	// audit callback either; its reason is exposed for admins.
	SiteURLRejected     bool   `json:"site_url_rejected"`
	SiteURLRejectReason string `json:"site_url_reject_reason,omitempty"`
}

func (s *IntelligenceService) GetSettings(ctx context.Context) *IntelligenceSettings {
	diag := s.auditBaseURLDiag(ctx)
	settings := &IntelligenceSettings{
		EffectiveAuditBaseURL:    diag.EffectiveURL,
		ChanshuiBaseURL:          s.chanshui.serviceURL(),
		AuditBaseURLRejected:     diag.StoredRejected,
		AuditBaseURLRejectReason: diag.StoredRejectWhy,
		SiteURLRejected:          diag.SiteURLRejected,
		SiteURLRejectReason:      diag.SiteURLRejectWhy,
	}
	if s.settingService != nil {
		settings.AuditBaseURL = s.settingService.GetStoredIntelligenceAuditBaseURL(ctx)
		settings.SiteURL = strings.TrimRight(strings.TrimSpace(s.settingService.GetFrontendURL(ctx)), "/")
	}
	return settings
}

func (s *IntelligenceService) UpdateSettings(ctx context.Context, auditBaseURL string) (*IntelligenceSettings, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(auditBaseURL), "/")
	if trimmed != "" {
		if err := validateIntelligenceAuditBaseURL(trimmed); err != nil {
			return nil, infraerrors.BadRequest("INTELLIGENCE_INVALID_SETTINGS", err.Error())
		}
		if !s.isAllowedAuditOrigin(ctx, trimmed) {
			return nil, infraerrors.BadRequest("INTELLIGENCE_INVALID_SETTINGS", "审计回调地址需与站点地址同源，或属于部署配置中允许的站点来源")
		}
	}
	if s.settingService == nil {
		return nil, errors.New("setting service not configured")
	}
	oldValue := s.settingService.GetStoredIntelligenceAuditBaseURL(ctx)
	if err := s.settingService.SetIntelligenceAuditBaseURL(ctx, trimmed); err != nil {
		return nil, err
	}
	logger.LegacyPrintf("service.intelligence", "[Intelligence] audit base URL updated old=%q new=%q", oldValue, trimmed)
	return s.GetSettings(ctx), nil
}

func sha256Hex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func intelligenceRandomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// --- Chanshui audit lifecycle helpers ---

func isTransientIntelligenceAuditHTTPStatus(status int) bool {
	return status == 0 || status == 408 || status == 429 || status == 503 || status >= 500
}

func intelligenceAuditTransientBackoff(recentErrors int) time.Duration {
	switch {
	case recentErrors <= 0:
		return time.Minute
	case recentErrors == 1:
		return 5 * time.Minute
	default:
		return 15 * time.Minute
	}
}

func (s *IntelligenceService) markAuditAttempt(ctx context.Context, targetID int64, runAt, nextAt time.Time) {
	writeCtx, cancel := intelligenceWriteContext(ctx)
	defer cancel()
	if err := s.repo.MarkIntelligenceAuditAttempt(writeCtx, targetID, runAt, nextAt); err != nil {
		logger.LegacyPrintf("service.intelligence", "[Intelligence] mark audit attempt target=%d error: %v", targetID, err)
	}
}

// SubmitAudit creates a job and submits it to chanshui. It returns the created
// job and a cooldown when chanshui asked us to wait (429/503).
func (s *IntelligenceService) SubmitAudit(ctx context.Context, target IntelligenceProbeTarget) (*IntelligenceAuditJob, time.Duration, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	started := s.clock()
	next := started.Add(time.Duration(target.AuditIntervalSeconds) * time.Second)

	job := &IntelligenceAuditJob{
		TargetID:   target.ID,
		GroupID:    target.GroupID,
		Model:      target.Model,
		ServiceURL: s.chanshui.serviceURL(),
		Status:     IntelligenceAuditStatusSubmitting,
	}
	createCtx, cancelCreate := intelligenceWriteContext(ctx)
	err := s.repo.CreateIntelligenceAuditJob(createCtx, job)
	cancelCreate()
	if err != nil {
		return nil, 0, err
	}
	s.markAuditAttempt(ctx, target.ID, started, next)

	failJob := func(status, message string, recordErrorResult bool) (*IntelligenceAuditJob, time.Duration, error) {
		now := s.clock()
		writeCtx, cancel := intelligenceWriteContext(ctx)
		if err := s.repo.FinishIntelligenceAuditJob(writeCtx, job.ID, status, message, now); err != nil {
			logger.LegacyPrintf("service.intelligence", "[Intelligence] finish audit job=%d status=%s error: %v", job.ID, status, err)
		}
		cancel()
		job.Status = status
		job.ErrorMessage = message
		job.CompletedAt = &now
		if recordErrorResult {
			s.recordAuditError(ctx, target, "job-"+strconv.FormatInt(job.ID, 10), message)
		}
		return job, 0, nil
	}

	// 提交前预检：分组不存在/停用、白名单未命中、显式协议与平台不一致、
	// 账号池无可用账号或无账号支持该模型时不向 chanshui 提交，直接记录可读错误。
	// 预检失败沿用 markAuditAttempt 已写入的 next（started+AuditIntervalSeconds），
	// 不走 transient backoff，避免短周期重复提交。
	group, gErr := s.groupRepo.GetByID(ctx, target.GroupID)
	if gErr != nil || group == nil || !group.IsActive() {
		return failJob(IntelligenceAuditStatusError, "分组不存在或已停用，无法提交标准审计", true)
	}
	if group.ModelAllowlistEnabled() && !group.ModelAllowlist.Allows(target.Model) {
		return failJob(IntelligenceAuditStatusError,
			fmt.Sprintf("模型 %q 不在分组 %q 的模型白名单内", target.Model, group.Name), true)
	}
	if p := strings.ToLower(strings.TrimSpace(target.AuditProtocol)); p != "" && p != "auto" && p != auditProtocolForPlatform(group.Platform) {
		return failJob(IntelligenceAuditStatusError,
			fmt.Sprintf("分组平台 %s 的标准审计应使用 %s 协议（当前配置为 %s）", group.Platform, auditProtocolForPlatform(group.Platform), p), true)
	}
	if s.modelAvailabilityDiagnoser != nil {
		groupID := target.GroupID
		diag := s.modelAvailabilityDiagnoser.DiagnoseModelAvailabilityForPlatform(ctx, &groupID, target.Model, group.Platform)
		if !diag.HasAccountsInPool {
			return failJob(IntelligenceAuditStatusError,
				fmt.Sprintf("分组 %q 内没有可用账号", group.Name), true)
		}
		if !diag.HasModelSupport {
			return failJob(IntelligenceAuditStatusError,
				fmt.Sprintf("分组 %q 的账号 model_mapping 不支持模型 %q", group.Name, target.Model), true)
		}
	}

	gateway := s.gatewayBaseURL(ctx)
	if gateway == "" {
		return failJob(IntelligenceAuditStatusError, "未配置站点地址，无法向 chanshui 提供审计入口", true)
	}
	auditSuffix := time.Duration(target.AuditTimeoutSeconds) * time.Second
	if auditSuffix <= 0 {
		auditSuffix = time.Duration(IntelligenceDefaultAuditTimeoutSeconds) * time.Second
	}
	// 提交前确保探针 key 剩余有效期覆盖审计超时 + 余量；不足则轮换到新 key，
	// 旧 key 在过期前保持可用，不打断在途审计。
	apiKey, err := s.EnsureProbeAPIKey(ctx, target.GroupID, auditSuffix+intelligenceProbeKeyMinRemaining)
	if err != nil {
		return failJob(IntelligenceAuditStatusError, "无法创建内部探测凭证", true)
	}
	protocol := strings.ToLower(strings.TrimSpace(target.AuditProtocol))
	if protocol == "" || protocol == "auto" {
		protocol = auditProtocolForPlatform(target.GroupPlatform)
	}
	submitReq := chanshuiSubmitRequest{
		BaseURL:  gateway,
		APIKey:   apiKey,
		Model:    target.Model,
		Protocol: protocol,
		Sections: target.AuditSections,
		Timeout:  target.AuditTimeoutSeconds,
	}
	resp, err := s.chanshui.Submit(ctx, submitReq)
	if err != nil {
		var httpErr *chanshuiHTTPError
		if errors.As(err, &httpErr) && isTransientIntelligenceAuditHTTPStatus(httpErr.Status) {
			now := s.clock()
			recent, countErr := s.repo.CountRecentIntelligenceAuditFailures(ctx, target.ID, now.Add(-time.Hour))
			if countErr != nil || recent < 0 {
				recent = 0
			}
			backoff := intelligenceAuditTransientBackoff(recent)
			record := recent >= 2
			message := "提交标准审计失败：" + err.Error()
			if httpErr.Status == 429 || httpErr.Status == 503 {
				cooldown := httpErr.RetryAfter
				if cooldown <= 0 {
					cooldown = backoff
				}
				if httpErr.Status == 429 {
					message = "审计服务限流：" + err.Error()
				}
				next = now.Add(cooldown)
				s.markAuditAttempt(ctx, target.ID, started, next)
				_, _, _ = failJob(IntelligenceAuditStatusError, message, record)
				return job, cooldown, nil
			}
			next = now.Add(backoff)
			s.markAuditAttempt(ctx, target.ID, started, next)
			_, _, _ = failJob(IntelligenceAuditStatusError, message, record)
			return job, 0, nil
		}
		_, _, _ = failJob(IntelligenceAuditStatusError, "提交标准审计失败："+err.Error(), true)
		return job, 0, nil
	}
	status := strings.ToLower(strings.TrimSpace(resp.Status))
	if status == "" {
		status = IntelligenceAuditStatusQueued
	}
	if status != IntelligenceAuditStatusQueued && status != IntelligenceAuditStatusRunning &&
		status != IntelligenceAuditStatusDone && status != IntelligenceAuditStatusPartial {
		status = IntelligenceAuditStatusQueued
	}
	expiresAt := resp.ExpiresAt
	if expiresAt <= s.clock().Unix() {
		expiresAt = s.clock().Add(24 * time.Hour).Unix()
	}
	savedStatus := status
	if savedStatus == IntelligenceAuditStatusDone || savedStatus == IntelligenceAuditStatusPartial {
		// Store as queued so the runner's active-job poller always picks it up
		// even if the immediate poll below fails transiently.
		savedStatus = IntelligenceAuditStatusQueued
	}
	writeCtx, cancelWrite := intelligenceWriteContext(ctx)
	err = s.repo.UpdateIntelligenceAuditJobSubmitted(writeCtx, job.ID, resp.ID, resp.PollURL, savedStatus, expiresAt, sha256Hex(apiKey))
	cancelWrite()
	if err != nil {
		_, _, _ = failJob(IntelligenceAuditStatusUnknown, "审计已提交，但本地保存轮询状态失败；未重复提交", false)
		return job, 0, nil
	}
	job.AuditID = resp.ID
	job.PollURL = resp.PollURL
	job.Status = savedStatus
	job.ExpiresAt = expiresAt
	job.KeyFingerprint = sha256Hex(apiKey)
	if status == IntelligenceAuditStatusDone || status == IntelligenceAuditStatusPartial {
		if pollErr := s.PollAuditJob(ctx, *job); pollErr != nil {
			logger.LegacyPrintf("service.intelligence", "[Intelligence] immediate poll audit job=%d error: %v", job.ID, pollErr)
		}
		if latest, getErr := s.repo.GetLatestIntelligenceAuditJob(ctx, target.ID); getErr == nil && latest != nil {
			job = latest
		}
	}
	return job, 0, nil
}

func (s *IntelligenceService) PollAuditJob(ctx context.Context, job IntelligenceAuditJob) error {
	target, targetErr := s.repo.GetIntelligenceTarget(ctx, job.TargetID)
	if targetErr == nil && target != nil && strings.TrimSpace(job.Model) != "" && job.Model != target.Model {
		return s.finishAuditUnknown(ctx, job, "检测目标模型已变更，忽略旧审计任务")
	}
	if job.Status == IntelligenceAuditStatusSubmitting && strings.TrimSpace(job.AuditID) == "" {
		if s.clock().Sub(job.CreatedAt) >= 2*time.Minute {
			now := s.clock()
			msg := "上次提交在保存检测编号前中断，结果不确定；本轮不重复创建"
			writeCtx, cancel := intelligenceWriteContext(ctx)
			_ = s.repo.FinishIntelligenceAuditJob(writeCtx, job.ID, IntelligenceAuditStatusUnknown, msg, now)
			cancel()
			if targetErr == nil && target != nil {
				s.recordAuditError(ctx, *target, "job-"+strconv.FormatInt(job.ID, 10), msg)
			}
		}
		return nil
	}
	if strings.TrimSpace(job.AuditID) == "" {
		return nil
	}
	if job.ExpiresAt > 0 && s.clock().Unix() >= job.ExpiresAt {
		return s.finishAuditUnknown(ctx, job, "标准审计已超过结果有效期")
	}

	report, err := s.chanshui.Poll(ctx, job.ServiceURL, job.AuditID)
	if err != nil {
		var httpErr *chanshuiHTTPError
		if errors.As(err, &httpErr) {
			switch {
			case httpErr.Status == 429 || httpErr.Status == 503 || httpErr.Status == 408 || httpErr.Status == 0 || httpErr.Status >= 500:
				return nil // transient: retry next tick
			case httpErr.Status == 404 || httpErr.Status == 410:
				return s.finishAuditUnknown(ctx, job, "标准审计不存在或已过期")
			default:
				return s.finishAuditUnknown(ctx, job, "轮询标准审计失败："+httpErr.Error())
			}
		}
		return nil
	}
	id := strings.TrimSpace(report.ID)
	status := strings.ToLower(strings.TrimSpace(report.Status))
	if id == "" || id != job.AuditID || !chanshuiAuditStatusKnown(status) {
		return s.finishAuditUnknown(ctx, job, "标准审计返回了无法识别的任务状态")
	}
	if chanshuiAuditPollPending(status) {
		writeCtx, cancel := intelligenceWriteContext(ctx)
		if err := s.repo.UpdateIntelligenceAuditJobStatus(writeCtx, job.ID, status, ""); err != nil {
			logger.LegacyPrintf("service.intelligence", "[Intelligence] update audit job=%d status error: %v", job.ID, err)
		}
		cancel()
		return nil
	}
	if status != IntelligenceAuditStatusDone && status != IntelligenceAuditStatusPartial {
		return s.finishAuditUnknown(ctx, job, "标准审计未完成："+status)
	}
	if targetErr != nil || target == nil {
		return s.finishAuditUnknown(ctx, job, "无法读取检测目标")
	}
	result := buildIntelligenceAuditResult(target, report, target.BaselineIQScore)
	pendingBaseline := s.applyBaselineAndDecision(ctx, target, result)
	writeCtx, cancel := intelligenceWriteContext(ctx)
	err = s.repo.SaveIntelligenceAuditResultAndBaseline(writeCtx, result, pendingBaseline)
	cancel()
	if err != nil {
		return err
	}
	now := s.clock()
	writeCtx, cancel = intelligenceWriteContext(ctx)
	err = s.repo.FinishIntelligenceAuditJob(writeCtx, job.ID, status, "", now)
	cancel()
	return err
}

func (s *IntelligenceService) finishAuditUnknown(ctx context.Context, job IntelligenceAuditJob, message string) error {
	now := s.clock()
	writeCtx, cancel := intelligenceWriteContext(ctx)
	if err := s.repo.FinishIntelligenceAuditJob(writeCtx, job.ID, IntelligenceAuditStatusUnknown, message, now); err != nil {
		logger.LegacyPrintf("service.intelligence", "[Intelligence] finish unknown audit job=%d error: %v", job.ID, err)
	}
	cancel()
	target, err := s.repo.GetIntelligenceTarget(ctx, job.TargetID)
	if err == nil && target != nil && (strings.TrimSpace(job.Model) == "" || job.Model == target.Model) {
		s.recordAuditError(ctx, *target, "job-"+strconv.FormatInt(job.ID, 10), message)
	}
	return nil
}

func (s *IntelligenceService) recordAuditError(ctx context.Context, target IntelligenceProbeTarget, auditID, message string) {
	result := &IntelligenceAuditResult{
		TargetID:         target.ID,
		GroupID:          target.GroupID,
		Model:            target.Model,
		AuditID:          auditID,
		Status:           IntelligenceAuditStatusError,
		FingerprintState: IntelligenceFingerprintUnknown,
		DecisionStatus:   IntelligenceDecisionError,
		DecisionReason:   message,
		ErrorMessage:     message,
		Probes:           []IntelligenceAuditProbe{},
	}
	writeCtx, cancel := intelligenceWriteContext(ctx)
	defer cancel()
	if err := s.repo.InsertIntelligenceAuditResult(writeCtx, result); err != nil {
		logger.LegacyPrintf("service.intelligence", "[Intelligence] record audit error target=%d error: %v", target.ID, err)
	}
}

func (s *IntelligenceService) applyBaselineAndDecision(ctx context.Context, target *IntelligenceProbeTarget, result *IntelligenceAuditResult) *float64 {
	baseline := target.BaselineIQScore
	var pendingBaseline *float64
	if baseline == nil && result.IQComplete && result.IQScore != nil {
		scores, err := s.repo.ListIntelligenceAuditIQScores(ctx, target.ID, IntelligenceBaselineSamples)
		if err != nil {
			logger.LegacyPrintf("service.intelligence", "[Intelligence] list audit IQ scores target=%d error: %v", target.ID, err)
		}
		if err == nil {
			samples := make([]int, 0, IntelligenceBaselineSamples)
			samples = append(samples, *result.IQScore)
			for _, score := range scores {
				if len(samples) >= IntelligenceBaselineSamples {
					break
				}
				samples = append(samples, score)
			}
			if len(samples) >= IntelligenceBaselineSamples {
				maxScore := samples[0]
				for _, score := range samples[1:] {
					if score > maxScore {
						maxScore = score
					}
				}
				value := float64(maxScore)
				baseline = &value
				pendingBaseline = &value
			}
		}
	}
	result.DecisionStatus, result.DecisionReason = decideIntelligenceAudit(result, baseline)
	return pendingBaseline
}
