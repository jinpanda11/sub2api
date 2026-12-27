package service

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/google/uuid"
)

const (
	intelligenceRunnerLockKey      = "intelligence:runner"
	// 一次推理检测 = 50 题 × 每题最长 intelligenceProbeReasoningTimeout(120s)，
	// 检测内并发 8；同时进行的检测数受 intelligenceMaxConcurrentDetections(2) 限制
	// （runDueProbes 的非阻塞 try-acquire 保证同进程最多 2 个在跑；多实例部署由
	// leader 锁保证单实例调度），全局请求槽 intelligenceMaxConcurrentProbeRequests(16)。
	// 最坏耗时 = 2 个在跑检测 × 50 题 = 100 题 ÷ 16 槽 ≈ ceil(100/16)=7 波 × 120s
	// ≈ 14 分钟 < 20 分钟周期；本轮没拿到槽位的到期目标不建检测行、不推进
	// next_probe_at，由后续 tick 的 ListDue 自然再取，不丢也不会被截断成假故障。
	// 周期与 leader 锁必须容纳单轮最坏耗时，否则在途检测会被 ctx 取消；动画/审计
	// 轮询与检测同轮并发执行且不依赖检测完成，不会被饿死。
	intelligenceRunnerLockTTL      = 25 * time.Minute
	intelligenceRunnerCycleTimeout = 20 * time.Minute
	intelligenceRunnerTickInterval = 20 * time.Second
	intelligenceRunnerWorkers      = 8
	intelligenceRunnerProbeBatch   = 8
	intelligenceRunnerAnimBatch    = 1
	intelligenceRunnerPollBatch    = 20
	intelligenceAuditSubmitGap     = 60 * time.Second
	intelligenceRetention          = 30 * 24 * time.Hour
	intelligencePruneInterval      = 24 * time.Hour
)

// IntelligenceRunnerService periodically executes lightweight probes, polls
// chanshui audits and submits throttled audit jobs.
type IntelligenceRunnerService struct {
	svc        *IntelligenceService
	lockCache  LeaderLockCache
	db         *sql.DB
	instanceID string

	// affiliateClawbackReplayer 可选：由 wire 注入，用于定期重放退款后失败的返利追回。
	// 通过接口解耦，避免 intelligence 包直接依赖 PaymentService。
	affiliateClawbackReplayer affiliateClawbackReplayer

	startOnce  sync.Once
	stopOnce   sync.Once
	stopCh     chan struct{}
	doneCh     chan struct{}
	baseCtx    context.Context
	baseCancel context.CancelFunc

	mu                 sync.Mutex
	lastAuditSubmitAt  time.Time
	auditCooldownUntil time.Time
	lastPruneAt        time.Time
	now                func() time.Time
}

func NewIntelligenceRunnerService(svc *IntelligenceService) *IntelligenceRunnerService {
	baseCtx, baseCancel := context.WithCancel(context.Background())
	return &IntelligenceRunnerService{
		svc:        svc,
		instanceID: uuid.NewString(),
		stopCh:     make(chan struct{}),
		doneCh:     make(chan struct{}),
		baseCtx:    baseCtx,
		baseCancel: baseCancel,
		now:        time.Now,
	}
}

func (r *IntelligenceRunnerService) SetLeaderLock(lockCache LeaderLockCache, db *sql.DB) {
	if r == nil {
		return
	}
	r.lockCache = lockCache
	r.db = db
}

func (r *IntelligenceRunnerService) clock() time.Time {
	if r != nil && r.now != nil {
		return r.now()
	}
	return time.Now()
}

func (r *IntelligenceRunnerService) Start() {
	if r == nil || r.svc == nil {
		return
	}
	r.startOnce.Do(func() {
		go r.loop()
		logger.LegacyPrintf("service.intelligence_runner", "[IntelligenceRunner] started (tick=%s)", intelligenceRunnerTickInterval)
	})
}

func (r *IntelligenceRunnerService) Stop() {
	if r == nil {
		return
	}
	r.stopOnce.Do(func() {
		close(r.stopCh)
		if r.baseCancel != nil {
			r.baseCancel()
		}
		select {
		case <-r.doneCh:
		case <-time.After(5 * time.Second):
			logger.LegacyPrintf("service.intelligence_runner", "[IntelligenceRunner] stop timed out")
		}
	})
}

func (r *IntelligenceRunnerService) loop() {
	defer close(r.doneCh)
	ticker := time.NewTicker(intelligenceRunnerTickInterval)
	defer ticker.Stop()
	r.runCycle()
	for {
		select {
		case <-r.stopCh:
			return
		case <-ticker.C:
			r.runCycle()
		}
	}
}

func (r *IntelligenceRunnerService) runCycle() {
	base := r.baseCtx
	if base == nil {
		base = context.Background()
	}
	lockCtx, cancel := context.WithTimeout(base, 2*time.Second)
	release, ok := tryAcquireSingletonLeaderLock(lockCtx, r.lockCache, r.db, intelligenceRunnerLockKey, r.instanceID, intelligenceRunnerLockTTL)
	cancel()
	if !ok {
		return
	}
	defer release()

	ctx, cancel := context.WithTimeout(base, intelligenceRunnerCycleTimeout)
	defer cancel()
	r.RunOnce(ctx)
}

// RunOnce executes one scheduling cycle. It is exported for tests.
func (r *IntelligenceRunnerService) RunOnce(ctx context.Context) {
	if r == nil || r.svc == nil {
		return
	}
	r.pollActiveAudits(ctx)
	r.submitDueAudit(ctx)
	r.replayFailedAffiliateClawbacks(ctx)
	r.disableExpiredProbeKeys(ctx)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		r.runDueProbes(ctx)
	}()
	go func() {
		defer wg.Done()
		r.runDueAnimations(ctx)
	}()
	wg.Wait()
	r.maybePrune(ctx)
}

// affiliateClawbackReplayer replays refund-affiliate clawbacks that failed at
// refund time. Implemented by *PaymentService (ReplayRefundAffiliateClawback).
type affiliateClawbackReplayer interface {
	ReplayFailedRefundAffiliateClawbacks(ctx context.Context, limit int) (int, error)
	ReplayAdminAffiliateCompensations(ctx context.Context, limit int) (int, error)
}

// SetAffiliateClawbackReplayer injects the optional refund-clawback replayer.
func (r *IntelligenceRunnerService) SetAffiliateClawbackReplayer(replayer affiliateClawbackReplayer) {
	if r != nil {
		r.affiliateClawbackReplayer = replayer
	}
}

func (r *IntelligenceRunnerService) replayFailedAffiliateClawbacks(ctx context.Context) {
	if r == nil || r.affiliateClawbackReplayer == nil {
		return
	}
	if _, err := r.affiliateClawbackReplayer.ReplayFailedRefundAffiliateClawbacks(ctx, 50); err != nil {
		logger.LegacyPrintf("service.intelligence_runner", "[IntelligenceRunner] replay failed affiliate clawbacks error: %v", err)
	}
	if _, err := r.affiliateClawbackReplayer.ReplayAdminAffiliateCompensations(ctx, 50); err != nil {
		logger.LegacyPrintf("service.intelligence_runner", "[IntelligenceRunner] replay admin affiliate compensations error: %v", err)
	}
}

func (r *IntelligenceRunnerService) pollActiveAudits(ctx context.Context) {
	jobs, err := r.svc.repo.ListActiveIntelligenceAuditJobs(ctx)
	if err != nil {
		logger.LegacyPrintf("service.intelligence_runner", "[IntelligenceRunner] list active audits error: %v", err)
		return
	}
	if len(jobs) == 0 {
		return
	}
	if len(jobs) > intelligenceRunnerPollBatch {
		jobs = jobs[:intelligenceRunnerPollBatch]
	}
	runWithWorkers(jobs, intelligenceRunnerWorkers, func(job IntelligenceAuditJob) {
		if err := r.svc.PollAuditJob(ctx, job); err != nil {
			logger.LegacyPrintf("service.intelligence_runner", "[IntelligenceRunner] poll audit job=%d error: %v", job.ID, err)
		}
	})
}

func (r *IntelligenceRunnerService) submitDueAudit(ctx context.Context) {
	now := r.clock()
	r.mu.Lock()
	if now.Before(r.auditCooldownUntil) || (!r.lastAuditSubmitAt.IsZero() && now.Sub(r.lastAuditSubmitAt) < intelligenceAuditSubmitGap) {
		r.mu.Unlock()
		return
	}
	r.mu.Unlock()

	targets, err := r.svc.repo.ListDueIntelligenceAuditTargets(ctx, now, 10)
	if err != nil {
		logger.LegacyPrintf("service.intelligence_runner", "[IntelligenceRunner] list due audits error: %v", err)
		return
	}
	if len(targets) == 0 {
		return
	}
	// 在途检查：同一 target + model 已有 submitting/queued/running 任务时不重复提交，
	// 避免慢提交跨调度周期时产生两个在途 job。
	var target IntelligenceProbeTarget
	for _, candidate := range targets {
		if active, activeErr := r.svc.repo.HasActiveIntelligenceAuditJob(ctx, candidate.ID, candidate.Model); activeErr != nil {
			logger.LegacyPrintf("service.intelligence_runner", "[IntelligenceRunner] check active audit job target=%d error: %v", candidate.ID, activeErr)
		} else if active {
			continue
		}
		target = candidate
		break
	}
	if target.ID == 0 {
		return
	}

	r.mu.Lock()
	// Re-check after listing; the gate is global across all targets because
	// chanshui limits POST /api/v1/audits to one per client IP per 60s.
	r.lastAuditSubmitAt = r.clock()
	r.mu.Unlock()

	_, cooldown, err := r.svc.SubmitAudit(ctx, target)
	if err != nil {
		logger.LegacyPrintf("service.intelligence_runner", "[IntelligenceRunner] submit audit target=%d error: %v", target.ID, err)
	}
	if cooldown > 0 {
		r.mu.Lock()
		r.auditCooldownUntil = r.clock().Add(cooldown)
		r.mu.Unlock()
	}
}

func (r *IntelligenceRunnerService) runDueProbes(ctx context.Context) {
	targets, err := r.svc.repo.ListDueIntelligenceProbeTargets(ctx, r.clock(), intelligenceRunnerProbeBatch)
	if err != nil {
		logger.LegacyPrintf("service.intelligence_runner", "[IntelligenceRunner] list due probes error: %v", err)
		return
	}
	if len(targets) == 0 {
		return
	}
	runWithWorkers(targets, intelligenceRunnerWorkers, func(target IntelligenceProbeTarget) {
		r.svc.RunLightProbe(ctx, target)
	})
}

func (r *IntelligenceRunnerService) runDueAnimations(ctx context.Context) {
	targets, err := r.svc.repo.ListDueIntelligenceAnimationTargets(ctx, r.clock(), intelligenceRunnerAnimBatch)
	if err != nil {
		logger.LegacyPrintf("service.intelligence_runner", "[IntelligenceRunner] list due animations error: %v", err)
		return
	}
	if len(targets) == 0 {
		return
	}
	runWithWorkers(targets, 1, func(target IntelligenceProbeTarget) {
		r.svc.RunAnimationProbe(ctx, target)
	})
}

func (r *IntelligenceRunnerService) maybePrune(ctx context.Context) {
	now := r.clock()
	r.mu.Lock()
	if !r.lastPruneAt.IsZero() && now.Sub(r.lastPruneAt) < intelligencePruneInterval {
		r.mu.Unlock()
		return
	}
	r.lastPruneAt = now
	r.mu.Unlock()
	pruneCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := r.svc.repo.PruneIntelligenceData(pruneCtx, now.Add(-intelligenceRetention)); err != nil && !errors.Is(err, context.Canceled) {
		logger.LegacyPrintf("service.intelligence_runner", "[IntelligenceRunner] prune error: %v", err)
	}
}

// disableExpiredProbeKeys runs on every cycle (not gated by the 24h prune
// interval): expired probe keys are marked disabled and their auth cache
// entries invalidated so gateway auth stops rejecting them via stale cache
// entries. New keys are created lazily by EnsureProbeAPIKey.
func (r *IntelligenceRunnerService) disableExpiredProbeKeys(ctx context.Context) {
	if r == nil || r.svc == nil || r.svc.repo == nil {
		return
	}
	keys, err := r.svc.repo.DisableExpiredIntelligenceProbeKeys(ctx)
	if err != nil {
		logger.LegacyPrintf("service.intelligence_runner", "[IntelligenceRunner] disable expired probe keys error: %v", err)
		return
	}
	if len(keys) == 0 {
		return
	}
	r.svc.invalidateProbeKeyAuthCache(ctx, keys)
	logger.LegacyPrintf("service.intelligence_runner", "[IntelligenceRunner] disabled %d expired probe keys", len(keys))
}

// invalidateProbeKeyAuthCache drops cached auth entries for disabled probe keys.
func (s *IntelligenceService) invalidateProbeKeyAuthCache(ctx context.Context, keys []string) {
	if s == nil || s.apiKeyCacheInvalidator == nil || len(keys) == 0 {
		return
	}
	invalidateCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	for _, key := range keys {
		s.apiKeyCacheInvalidator.InvalidateAuthCacheByKey(invalidateCtx, key)
	}
}

func runWithWorkers[T any](items []T, workers int, fn func(T)) {
	if len(items) == 0 {
		return
	}
	if workers <= 0 {
		workers = 1
	}
	if workers > len(items) {
		workers = len(items)
	}
	jobs := make(chan T)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range jobs {
				fn(item)
			}
		}()
	}
	for _, item := range items {
		jobs <- item
	}
	close(jobs)
	wg.Wait()
}
