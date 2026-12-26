package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

var (
	ErrIntelligenceTargetNotFound   = infraerrors.NotFound("INTELLIGENCE_TARGET_NOT_FOUND", "intelligence target not found")
	ErrIntelligenceTargetExists     = infraerrors.Conflict("INTELLIGENCE_TARGET_EXISTS", "intelligence target already exists for this group and model")
	ErrIntelligenceArtifactNotFound = infraerrors.NotFound("INTELLIGENCE_ARTIFACT_NOT_FOUND", "intelligence artifact not found")
)

const (
	intelligenceProbeReasoningTimeout = 90 * time.Second
	intelligenceProbeAnimationTimeout = 240 * time.Second
	intelligenceProbeReasoningTokens  = 4096
	intelligenceProbeAnimationTokens  = 16384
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
	repo           IntelligenceRepository
	userRepo       UserRepository
	apiKeyRepo     APIKeyRepository
	groupRepo      GroupRepository
	settingService *SettingService
	probeClient    *IntelligenceProbeHTTPClient
	chanshui       *chanshuiAuditClient
	now            func() time.Time
	probeUserMu    sync.Mutex
	probeKeyMu     sync.Mutex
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
	return &IntelligenceService{
		repo:           repo,
		userRepo:       userRepo,
		apiKeyRepo:     apiKeyRepo,
		groupRepo:      groupRepo,
		settingService: settingService,
		probeClient:    NewIntelligenceProbeHTTPClient(probeBaseURL),
		chanshui:       newChanshuiAuditClient(),
		now:            time.Now,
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

// EnsureProbeAPIKey returns (creating if needed) the internal probe API key
// bound to a group.
func (s *IntelligenceService) EnsureProbeAPIKey(ctx context.Context, groupID int64) (string, error) {
	s.probeKeyMu.Lock()
	defer s.probeKeyMu.Unlock()
	if id, key, found, err := s.repo.FindIntelligenceProbeAPIKey(ctx, groupID); err != nil {
		return "", err
	} else if found && id > 0 && key != "" {
		return key, nil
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
		apiKey := &APIKey{
			UserID:  userID,
			Key:     key,
			Name:    intelligenceProbeKeyName(groupID),
			GroupID: &groupIDCopy,
			Status:  StatusActive,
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
		if v < 0 || v > 100 {
			return infraerrors.BadRequest("INTELLIGENCE_INVALID_TARGET", "IQ 基线需在 0～100 之间")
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
	now := s.clock()
	if strings.TrimSpace(in.Model) != "" {
		existing.Model = in.Model
	}
	if in.Enabled != nil {
		wasEnabled := existing.Enabled
		existing.Enabled = *in.Enabled
		if !wasEnabled && existing.Enabled {
			existing.NextProbeAt = now
			existing.NextAnimationAt = now
			existing.NextAuditAt = now
		}
	}
	if in.IntervalSeconds != nil {
		if *in.IntervalSeconds != existing.IntervalSeconds {
			existing.NextProbeAt = now.Add(time.Duration(*in.IntervalSeconds) * time.Second)
		}
		existing.IntervalSeconds = *in.IntervalSeconds
	}
	if in.AnimationEnabled != nil {
		wasEnabled := existing.AnimationEnabled
		existing.AnimationEnabled = *in.AnimationEnabled
		if !wasEnabled && existing.AnimationEnabled {
			existing.NextAnimationAt = now
		}
	}
	if in.AnimationIntervalSeconds != nil {
		if *in.AnimationIntervalSeconds != existing.AnimationIntervalSeconds {
			existing.NextAnimationAt = now.Add(time.Duration(*in.AnimationIntervalSeconds) * time.Second)
		}
		existing.AnimationIntervalSeconds = *in.AnimationIntervalSeconds
	}
	if in.AuditEnabled != nil {
		wasEnabled := existing.AuditEnabled
		existing.AuditEnabled = *in.AuditEnabled
		if !wasEnabled && existing.AuditEnabled {
			existing.NextAuditAt = now
		}
	}
	if in.AuditIntervalSeconds != nil {
		if *in.AuditIntervalSeconds != existing.AuditIntervalSeconds {
			existing.NextAuditAt = now.Add(time.Duration(*in.AuditIntervalSeconds) * time.Second)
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
	if err := validateIntelligenceTarget(existing); err != nil {
		return nil, err
	}
	if err := s.repo.UpdateIntelligenceTarget(ctx, existing); err != nil {
		return nil, err
	}
	return s.repo.GetIntelligenceTarget(ctx, id)
}

func (s *IntelligenceService) DeleteTarget(ctx context.Context, id int64) error {
	return s.repo.DeleteIntelligenceTarget(ctx, id)
}

func (s *IntelligenceService) ResetTargetSchedule(ctx context.Context, id int64, kind string) error {
	target, err := s.repo.GetIntelligenceTarget(ctx, id)
	if err != nil {
		return err
	}
	now := s.clock()
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "probe", "reasoning", "":
		target.NextProbeAt = now
	case "animation":
		if !target.AnimationEnabled {
			return infraerrors.BadRequest("INTELLIGENCE_ANIMATION_DISABLED", "请先启用动画题")
		}
		target.NextAnimationAt = now
	case "audit":
		target.NextAuditAt = now
	default:
		return infraerrors.BadRequest("INTELLIGENCE_INVALID_KIND", "不支持的检测类型")
	}
	return s.repo.UpdateIntelligenceTarget(ctx, target)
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
	now := s.clock()
	groupIDs := make([]int64, 0, len(targets))
	seenGroups := map[int64]bool{}
	for _, target := range targets {
		if !seenGroups[target.GroupID] {
			seenGroups[target.GroupID] = true
			groupIDs = append(groupIDs, target.GroupID)
		}
	}
	probeUserID := s.probeUserID(ctx)
	cacheRates, cacheErr := s.repo.CacheRatesIntelligence24h(ctx, groupIDs, now.Add(-IntelligenceDayWindow), probeUserID)
	if cacheErr != nil {
		cacheRates = map[int64]IntelligenceCacheRate{}
	}

	items := make([]IntelligenceStatusItem, 0, len(targets))
	for i := range targets {
		target := targets[i]
		runs, runErr := s.repo.ListRecentIntelligenceProbeRuns(ctx, target.ID, IntelligenceProbeKindReasoning, IntelligenceRecentWindow)
		if runErr != nil {
			runs = nil
		}
		dayStats, statsErr := s.repo.CountIntelligenceProbeDayStats(ctx, target.ID, IntelligenceProbeKindReasoning, now.Add(-IntelligenceDayWindow))
		if statsErr != nil {
			dayStats = IntelligenceProbeDayStats{}
		}
		var cachePtr *IntelligenceCacheRate
		if rate, ok := cacheRates[target.GroupID]; ok && rate.Requests > 0 {
			rateCopy := rate
			cachePtr = &rateCopy
		}
		summary := summarizeIntelligenceProbes(runs, dayStats, cachePtr, now)
		if len(runs) > 0 {
			summary.LatestQuestion = intelligenceRunQuestionPrompt(runs[0])
		}
		item := IntelligenceStatusItem{
			Target: target,
			Probe:  summary,
		}
		if meta, animErr := s.repo.GetLatestIntelligenceAnimationArtifact(ctx, target.ID); animErr == nil && meta != nil {
			item.Animation = meta
		}
		if latestAnim, animErr := s.repo.GetLatestIntelligenceProbeRun(ctx, target.ID, IntelligenceProbeKindAnimation); animErr == nil && latestAnim != nil {
			point := intelligenceProbePointForRun(*latestAnim)
			item.AnimationRun = &point
		}
		snapshot := &IntelligenceAuditSnapshot{BaselineIQScore: target.BaselineIQScore}
		if latest, auditErr := s.repo.GetLatestIntelligenceAuditResult(ctx, target.ID); auditErr == nil && latest != nil {
			snapshot.Latest = latest
		}
		if job, jobErr := s.repo.GetLatestIntelligenceAuditJob(ctx, target.ID); jobErr == nil && job != nil {
			snapshot.Job = job
		}
		item.Audit = snapshot
		items = append(items, item)
	}

	gatewayBaseURL := s.gatewayBaseURL(ctx)
	return &IntelligenceStatusResponse{
		UpdatedAt:         now,
		ChanshuiBaseURL:   s.chanshui.serviceURL(),
		GatewayBaseURL:    gatewayBaseURL,
		GatewayConfigured: gatewayBaseURL != "",
		Items:             items,
	}, nil
}

// ListTargetRuns returns recent probe runs with question/answer details for
// the read-only 题目与答案 view. It is available to all authenticated users.
func (s *IntelligenceService) ListTargetRuns(ctx context.Context, targetID int64, kind string, limit int) ([]IntelligenceProbeRunDetail, error) {
	if targetID <= 0 {
		return nil, infraerrors.BadRequest("INTELLIGENCE_INVALID_TARGET", "无效的检测目标")
	}
	if _, err := s.repo.GetIntelligenceTarget(ctx, targetID); err != nil {
		return nil, err
	}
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
	runs, err := s.repo.ListRecentIntelligenceProbeRuns(ctx, targetID, kind, limit)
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
	artifact.HTML = intelligenceAnimationSandboxDocument(artifact.HTML)
	return artifact, nil
}

// --- Probe execution ---

func (s *IntelligenceService) RunLightProbe(ctx context.Context, target IntelligenceProbeTarget) {
	started := s.clock()
	next := started.Add(time.Duration(target.IntervalSeconds) * time.Second)
	defer func() {
		_ = s.repo.MarkIntelligenceProbeRun(context.WithoutCancel(ctx), target.ID, started, next)
	}()

	run := &IntelligenceProbeRun{
		TargetID: target.ID,
		GroupID:  target.GroupID,
		Model:    target.Model,
		Kind:     IntelligenceProbeKindReasoning,
	}
	apiKey, err := s.EnsureProbeAPIKey(ctx, target.GroupID)
	if err != nil {
		run.Outcome = IntelligenceOutcomeError
		run.ErrorKind = "probe_key"
		run.ErrorMessage = "无法创建内部探测凭证"
		_, _ = s.repo.InsertIntelligenceProbeRun(ctx, run)
		return
	}
	roundID, question := intelligenceRound(started)
	run.QuestionID = fmt.Sprintf("%d:%s", roundID, question.ID)
	run.QuestionPrompt = question.Prompt
	run.ExpectedAnswer = question.Expected
	prompt := intelligenceReasoningPromptFor(question)
	result := s.probeClient.RunProbe(ctx, apiKey, target.Model, target.GroupPlatform, prompt,
		intelligenceProbeReasoningTimeout, intelligenceProbeReasoningTokens, intelligenceProbeMaxReasoningResponseBytes)
	run.FirstTokenMs = result.FirstTokenMs
	run.DurationMs = result.DurationMs
	run.RawResponse = result.RawResponse
	if result.failed() {
		run.Outcome = IntelligenceOutcomeError
		run.ErrorKind = result.ErrorKind
		run.ErrorMessage = result.ErrorMessage
		_, _ = s.repo.InsertIntelligenceProbeRun(ctx, run)
		return
	}
	passed, answer := judgeIntelligenceAnswer(question, result.Text)
	run.AnswerText = answer
	if passed {
		run.Outcome = IntelligenceOutcomePass
	} else {
		run.Outcome = IntelligenceOutcomeWrong
	}
	_, _ = s.repo.InsertIntelligenceProbeRun(ctx, run)
}

func (s *IntelligenceService) RunAnimationProbe(ctx context.Context, target IntelligenceProbeTarget) {
	started := s.clock()
	next := started.Add(time.Duration(target.AnimationIntervalSeconds) * time.Second)
	defer func() {
		_ = s.repo.MarkIntelligenceAnimationRun(context.WithoutCancel(ctx), target.ID, started, next)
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
		_, _ = s.repo.InsertIntelligenceProbeRun(ctx, run)
		return
	}
	result := s.probeClient.RunProbe(ctx, apiKey, target.Model, target.GroupPlatform, intelligenceAnimationPrompt,
		intelligenceProbeAnimationTimeout, intelligenceProbeAnimationTokens, intelligenceProbeMaxAnimationResponseBytes)
	run.FirstTokenMs = result.FirstTokenMs
	run.DurationMs = result.DurationMs
	run.RawResponse = result.RawResponse
	if result.failed() {
		run.Outcome = IntelligenceOutcomeError
		run.ErrorKind = result.ErrorKind
		run.ErrorMessage = result.ErrorMessage
		_, _ = s.repo.InsertIntelligenceProbeRun(ctx, run)
		return
	}
	html, hasSVG, hasAnimation, ok := sanitizeIntelligenceAnimationHTML(result.Text)
	if !ok {
		run.Outcome = IntelligenceOutcomeError
		run.ErrorKind = "invalid_artifact"
		run.ErrorMessage = "模型未返回有效的 HTML/SVG 动画"
		_, _ = s.repo.InsertIntelligenceProbeRun(ctx, run)
		return
	}
	run.Outcome = IntelligenceOutcomePass
	run.AnswerText = "SVG"
	runID, insertErr := s.repo.InsertIntelligenceProbeRun(ctx, run)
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
	_ = s.repo.InsertIntelligenceProbeArtifact(ctx, artifact)
}

func (s *IntelligenceService) gatewayBaseURL(ctx context.Context) string {
	if override := strings.TrimRight(strings.TrimSpace(s.gatewayBaseURLOverride), "/"); override != "" {
		return override
	}
	if s.settingService != nil {
		if url := strings.TrimRight(strings.TrimSpace(s.settingService.GetFrontendURL(ctx)), "/"); url != "" {
			return url
		}
	}
	return ""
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

// SubmitAudit creates a job and submits it to chanshui. It returns the created
// job and a cooldown when chanshui asked us to wait (429/503).
func (s *IntelligenceService) SubmitAudit(ctx context.Context, target IntelligenceProbeTarget) (*IntelligenceAuditJob, time.Duration, error) {
	started := s.clock()
	next := started.Add(time.Duration(target.AuditIntervalSeconds) * time.Second)

	job := &IntelligenceAuditJob{
		TargetID:   target.ID,
		GroupID:    target.GroupID,
		Model:      target.Model,
		ServiceURL: s.chanshui.serviceURL(),
		Status:     IntelligenceAuditStatusSubmitting,
	}
	if err := s.repo.CreateIntelligenceAuditJob(ctx, job); err != nil {
		return nil, 0, err
	}
	_ = s.repo.MarkIntelligenceAuditAttempt(ctx, target.ID, started, next)

	failJob := func(status, message string, recordErrorResult bool) (*IntelligenceAuditJob, time.Duration, error) {
		now := s.clock()
		_ = s.repo.FinishIntelligenceAuditJob(context.WithoutCancel(ctx), job.ID, status, message, now)
		job.Status = status
		job.ErrorMessage = message
		job.CompletedAt = &now
		if recordErrorResult {
			s.recordAuditError(ctx, target, "job-"+strconv.FormatInt(job.ID, 10), message)
		}
		return job, 0, nil
	}

	gateway := s.gatewayBaseURL(ctx)
	if gateway == "" {
		return failJob(IntelligenceAuditStatusError, "未配置站点地址，无法向 chanshui 提供审计入口", true)
	}
	apiKey, err := s.EnsureProbeAPIKey(ctx, target.GroupID)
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
		if errors.As(err, &httpErr) && (httpErr.Status == 429 || httpErr.Status == 503) {
			cooldown := httpErr.RetryAfter
			if cooldown <= 0 {
				cooldown = intelligenceChanshuiPollInterval
			}
			if httpErr.Status == 429 {
				// Rate-limited submissions are retried soon rather than waiting a full day.
				next = s.clock().Add(cooldown)
				_ = s.repo.MarkIntelligenceAuditAttempt(ctx, target.ID, started, next)
			}
			_, _, _ = failJob(IntelligenceAuditStatusError, "审计服务限流："+httpErr.Error(), false)
			return job, cooldown, nil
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
	if err := s.repo.UpdateIntelligenceAuditJobSubmitted(ctx, job.ID, resp.ID, resp.PollURL, status, expiresAt, sha256Hex(apiKey)); err != nil {
		_, _, _ = failJob(IntelligenceAuditStatusUnknown, "审计已提交，但本地保存轮询状态失败；未重复提交", false)
		return job, 0, nil
	}
	job.AuditID = resp.ID
	job.PollURL = resp.PollURL
	job.Status = status
	job.ExpiresAt = expiresAt
	job.KeyFingerprint = sha256Hex(apiKey)
	return job, 0, nil
}

// PollAuditJob polls one active job and persists terminal results.
func (s *IntelligenceService) PollAuditJob(ctx context.Context, job IntelligenceAuditJob) error {
	if job.Status == IntelligenceAuditStatusSubmitting {
		if strings.TrimSpace(job.AuditID) == "" {
			if s.clock().Sub(job.CreatedAt) >= 2*time.Minute {
				now := s.clock()
				msg := "上次提交在保存检测编号前中断，结果不确定；本轮不重复创建"
				_ = s.repo.FinishIntelligenceAuditJob(context.WithoutCancel(ctx), job.ID, IntelligenceAuditStatusUnknown, msg, now)
				if target, err := s.repo.GetIntelligenceTarget(ctx, job.TargetID); err == nil && target != nil {
					s.recordAuditError(ctx, *target, "job-"+strconv.FormatInt(job.ID, 10), msg)
				}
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
			case httpErr.Status == 429 || httpErr.Status == 503 || httpErr.Status == 0 || httpErr.Status >= 500:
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
		_ = s.repo.UpdateIntelligenceAuditJobStatus(ctx, job.ID, status, "")
		return nil
	}
	if status != IntelligenceAuditStatusDone && status != IntelligenceAuditStatusPartial {
		return s.finishAuditUnknown(ctx, job, "标准审计未完成："+status)
	}
	target, targetErr := s.repo.GetIntelligenceTarget(ctx, job.TargetID)
	if targetErr != nil || target == nil {
		return s.finishAuditUnknown(ctx, job, "无法读取检测目标")
	}
	result := buildIntelligenceAuditResult(target, report, target.BaselineIQScore)
	s.applyBaselineAndDecision(ctx, target, result)
	if err := s.repo.InsertIntelligenceAuditResult(ctx, result); err != nil {
		return err
	}
	now := s.clock()
	_ = s.repo.FinishIntelligenceAuditJob(ctx, job.ID, status, "", now)
	return nil
}

func (s *IntelligenceService) finishAuditUnknown(ctx context.Context, job IntelligenceAuditJob, message string) error {
	now := s.clock()
	_ = s.repo.FinishIntelligenceAuditJob(ctx, job.ID, IntelligenceAuditStatusUnknown, message, now)
	if target, err := s.repo.GetIntelligenceTarget(ctx, job.TargetID); err == nil && target != nil {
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
	_ = s.repo.InsertIntelligenceAuditResult(ctx, result)
}

func (s *IntelligenceService) applyBaselineAndDecision(ctx context.Context, target *IntelligenceProbeTarget, result *IntelligenceAuditResult) {
	baseline := target.BaselineIQScore
	if baseline == nil && result.IQComplete && result.IQScore != nil {
		scores, err := s.repo.ListIntelligenceAuditIQScores(ctx, target.ID, IntelligenceBaselineSamples)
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
				if err := s.repo.UpdateIntelligenceBaselineIQ(ctx, target.ID, value); err == nil {
					baseline = &value
					target.BaselineIQScore = &value
				}
			}
		}
	}
	result.DecisionStatus, result.DecisionReason = decideIntelligenceAudit(result, baseline)
}
