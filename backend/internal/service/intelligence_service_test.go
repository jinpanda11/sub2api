package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type fakeIntelligenceRepo struct {
	IntelligenceRepository
	mu                   sync.Mutex
	targets              []IntelligenceProbeTarget
	runs                 map[int64][]IntelligenceProbeRun
	dayStats             map[int64]IntelligenceProbeDayStats
	cacheRates           map[int64]IntelligenceCacheRate
	animationMeta        map[int64]*IntelligenceArtifactMeta
	artifacts            map[int64]*IntelligenceProbeArtifact
	auditResults         map[int64]*IntelligenceAuditResult
	auditJobs            map[int64]*IntelligenceAuditJob
	probeKeys            map[int64]string
	probeKeyExpiries     map[int64]time.Time
	auditIQs             map[int64][]int
	insertedResults      []*IntelligenceAuditResult
	createdJobs          []*IntelligenceAuditJob
	markedAudit          []time.Time
	markedAnimationNext  []time.Time
	markedAnimationRetry []bool
	baselineUpdates      map[int64]float64
	disabledGroups       map[int64]bool
	detections           map[int64]*IntelligenceDetection
	detectionOrder       []int64
	markedProbeRuns      map[int64]int
	nextID               int64
	failCreate           error
	insertResultErr      error
	updateBaselineErr    error
	statusErr            error
}

func newFakeIntelligenceRepo() *fakeIntelligenceRepo {
	return &fakeIntelligenceRepo{
		runs:             map[int64][]IntelligenceProbeRun{},
		dayStats:         map[int64]IntelligenceProbeDayStats{},
		cacheRates:       map[int64]IntelligenceCacheRate{},
		animationMeta:    map[int64]*IntelligenceArtifactMeta{},
		artifacts:        map[int64]*IntelligenceProbeArtifact{},
		auditResults:     map[int64]*IntelligenceAuditResult{},
		auditJobs:        map[int64]*IntelligenceAuditJob{},
		probeKeys:        map[int64]string{},
		probeKeyExpiries: map[int64]time.Time{},
		auditIQs:         map[int64][]int{},
		baselineUpdates:  map[int64]float64{},
		disabledGroups:   map[int64]bool{},
		detections:       map[int64]*IntelligenceDetection{},
		nextID:           1,
	}
}

func (r *fakeIntelligenceRepo) ListIntelligenceTargets(ctx context.Context) ([]IntelligenceProbeTarget, error) {
	return append([]IntelligenceProbeTarget(nil), r.targets...), nil
}

func (r *fakeIntelligenceRepo) GetIntelligenceTarget(ctx context.Context, id int64) (*IntelligenceProbeTarget, error) {
	for i := range r.targets {
		if r.targets[i].ID == id {
			t := r.targets[i]
			return &t, nil
		}
	}
	return nil, ErrIntelligenceTargetNotFound
}

func (r *fakeIntelligenceRepo) CreateIntelligenceTarget(ctx context.Context, target *IntelligenceProbeTarget) error {
	if r.failCreate != nil {
		return r.failCreate
	}
	target.ID = r.nextID
	r.nextID++
	target.CreatedAt = time.Now()
	target.UpdatedAt = target.CreatedAt
	r.targets = append(r.targets, *target)
	return nil
}

func (r *fakeIntelligenceRepo) UpdateIntelligenceTargetWithSchedule(ctx context.Context, target *IntelligenceProbeTarget, nextProbe, nextAnimation, nextAudit *time.Time, resetHistory bool) error {
	for i := range r.targets {
		if r.targets[i].ID == target.ID {
			updated := *target
			// Match the real repository: schedule columns stay unless new values
			// are supplied explicitly.
			updated.NextProbeAt = r.targets[i].NextProbeAt
			updated.NextAnimationAt = r.targets[i].NextAnimationAt
			updated.NextAuditAt = r.targets[i].NextAuditAt
			if nextProbe != nil {
				updated.NextProbeAt = *nextProbe
			}
			if nextAnimation != nil {
				updated.NextAnimationAt = *nextAnimation
			}
			if nextAudit != nil {
				updated.NextAuditAt = *nextAudit
			}
			if resetHistory {
				updated.LastProbeAt = nil
				updated.LastAnimationAt = nil
				updated.LastAuditAt = nil
			} else {
				updated.LastProbeAt = r.targets[i].LastProbeAt
				updated.LastAnimationAt = r.targets[i].LastAnimationAt
				updated.LastAuditAt = r.targets[i].LastAuditAt
			}
			r.targets[i] = updated
			return nil
		}
	}
	return ErrIntelligenceTargetNotFound
}

func (r *fakeIntelligenceRepo) UpdateIntelligenceTargetSchedule(ctx context.Context, targetID int64, nextProbe, nextAnimation, nextAudit *time.Time) error {
	for i := range r.targets {
		if r.targets[i].ID == targetID {
			if nextProbe != nil {
				r.targets[i].NextProbeAt = *nextProbe
			}
			if nextAnimation != nil {
				r.targets[i].NextAnimationAt = *nextAnimation
			}
			if nextAudit != nil {
				r.targets[i].NextAuditAt = *nextAudit
			}
			return nil
		}
	}
	return ErrIntelligenceTargetNotFound
}

func (r *fakeIntelligenceRepo) DeleteIntelligenceTargetAndDisableProbeKeys(ctx context.Context, id int64) ([]string, error) {
	var groupID int64
	found := false
	for i := range r.targets {
		if r.targets[i].ID == id {
			groupID = r.targets[i].GroupID
			r.targets = append(r.targets[:i], r.targets[i+1:]...)
			found = true
			break
		}
	}
	if !found {
		return nil, ErrIntelligenceTargetNotFound
	}
	for _, target := range r.targets {
		if target.GroupID == groupID {
			return nil, nil
		}
	}
	r.disabledGroups[groupID] = true
	if key := r.probeKeys[groupID]; key != "" {
		return []string{key}, nil
	}
	return nil, nil
}

func (r *fakeIntelligenceRepo) DeleteIntelligenceTarget(ctx context.Context, id int64) error {
	for i := range r.targets {
		if r.targets[i].ID == id {
			r.targets = append(r.targets[:i], r.targets[i+1:]...)
			return nil
		}
	}
	return ErrIntelligenceTargetNotFound
}

func (r *fakeIntelligenceRepo) targetModel(targetID int64) string {
	for _, target := range r.targets {
		if target.ID == targetID {
			return target.Model
		}
	}
	return ""
}

func (r *fakeIntelligenceRepo) runMatchesTargetModel(targetID int64, runModel string) bool {
	model := r.targetModel(targetID)
	return model == "" || runModel == "" || runModel == model
}

func (r *fakeIntelligenceRepo) ListRecentIntelligenceProbeRuns(ctx context.Context, targetID int64, kind string, limit int) ([]IntelligenceProbeRun, error) {
	runs := make([]IntelligenceProbeRun, 0, len(r.runs[targetID]))
	for _, run := range r.runs[targetID] {
		if (kind == "" || run.Kind == kind) && r.runMatchesTargetModel(targetID, run.Model) {
			runs = append(runs, run)
		}
	}
	sort.SliceStable(runs, func(i, j int) bool {
		if runs[i].CreatedAt.Equal(runs[j].CreatedAt) {
			return runs[i].ID > runs[j].ID
		}
		return runs[i].CreatedAt.After(runs[j].CreatedAt)
	})
	if len(runs) > limit {
		runs = runs[:limit]
	}
	return runs, nil
}

func (r *fakeIntelligenceRepo) CountIntelligenceProbeDayStats(ctx context.Context, targetID int64, kind string, since time.Time) (IntelligenceProbeDayStats, error) {
	return r.dayStats[targetID], nil
}

func (r *fakeIntelligenceRepo) GetLatestIntelligenceProbeRun(ctx context.Context, targetID int64, kind string) (*IntelligenceProbeRun, error) {
	var best *IntelligenceProbeRun
	for i := range r.runs[targetID] {
		run := r.runs[targetID][i]
		if run.Kind != kind || !r.runMatchesTargetModel(targetID, run.Model) {
			continue
		}
		if best == nil || run.CreatedAt.After(best.CreatedAt) || (run.CreatedAt.Equal(best.CreatedAt) && run.ID > best.ID) {
			copy := run
			best = &copy
		}
	}
	return best, nil
}

func (r *fakeIntelligenceRepo) GetLatestIntelligenceAnimationArtifact(ctx context.Context, targetID int64) (*IntelligenceArtifactMeta, error) {
	return r.animationMeta[targetID], nil
}

func (r *fakeIntelligenceRepo) GetIntelligenceArtifact(ctx context.Context, id int64) (*IntelligenceProbeArtifact, error) {
	artifact, ok := r.artifacts[id]
	if !ok || artifact == nil {
		return nil, ErrIntelligenceArtifactNotFound
	}
	copy := *artifact
	return &copy, nil
}

func (r *fakeIntelligenceRepo) CacheRatesIntelligence24h(ctx context.Context, groupIDs []int64, since time.Time, excludeUserID int64) (map[int64]IntelligenceCacheRate, error) {
	return r.cacheRates, nil
}

func (r *fakeIntelligenceRepo) ListIntelligenceStatusProbeRuns(ctx context.Context, targetIDs []int64, kind string, limit int) (map[int64][]IntelligenceProbeRun, error) {
	if r.statusErr != nil {
		return nil, r.statusErr
	}
	out := map[int64][]IntelligenceProbeRun{}
	for _, targetID := range targetIDs {
		runs, _ := r.ListRecentIntelligenceProbeRuns(ctx, targetID, kind, limit)
		out[targetID] = runs
	}
	return out, nil
}

func (r *fakeIntelligenceRepo) CountIntelligenceProbeDayStatsBatch(ctx context.Context, targetIDs []int64, kind string, since time.Time) (map[int64]IntelligenceProbeDayStats, error) {
	out := map[int64]IntelligenceProbeDayStats{}
	for _, targetID := range targetIDs {
		out[targetID] = r.dayStats[targetID]
	}
	return out, nil
}

func (r *fakeIntelligenceRepo) GetLatestIntelligenceAnimationArtifacts(ctx context.Context, targetIDs []int64) (map[int64]*IntelligenceArtifactMeta, error) {
	out := map[int64]*IntelligenceArtifactMeta{}
	for _, targetID := range targetIDs {
		if meta := r.animationMeta[targetID]; meta != nil {
			copy := *meta
			out[targetID] = &copy
		}
	}
	return out, nil
}

func (r *fakeIntelligenceRepo) GetLatestIntelligenceProbeRuns(ctx context.Context, targetIDs []int64, kind string) (map[int64]*IntelligenceProbeRun, error) {
	out := map[int64]*IntelligenceProbeRun{}
	for _, targetID := range targetIDs {
		if run, _ := r.GetLatestIntelligenceProbeRun(ctx, targetID, kind); run != nil {
			out[targetID] = run
		}
	}
	return out, nil
}

func (r *fakeIntelligenceRepo) GetLatestIntelligenceAuditResults(ctx context.Context, targetIDs []int64) (map[int64]*IntelligenceAuditResult, error) {
	out := map[int64]*IntelligenceAuditResult{}
	for _, targetID := range targetIDs {
		result := r.auditResults[targetID]
		if result == nil {
			continue
		}
		if model := r.targetModel(targetID); model != "" && result.Model != "" && result.Model != model {
			continue
		}
		out[targetID] = result
	}
	return out, nil
}

func (r *fakeIntelligenceRepo) GetLatestIntelligenceAuditJobs(ctx context.Context, targetIDs []int64) (map[int64]*IntelligenceAuditJob, error) {
	out := map[int64]*IntelligenceAuditJob{}
	for _, targetID := range targetIDs {
		job := r.auditJobs[targetID]
		if job == nil {
			continue
		}
		if model := r.targetModel(targetID); model != "" && job.Model != "" && job.Model != model {
			continue
		}
		out[targetID] = job
	}
	return out, nil
}

func (r *fakeIntelligenceRepo) FindIntelligenceProbeAPIKey(ctx context.Context, groupID int64) (int64, string, time.Time, bool, error) {
	key, ok := r.probeKeys[groupID]
	if !ok {
		return 0, "", time.Time{}, false, nil
	}
	return 1, key, r.probeKeyExpiries[groupID], true, nil
}

func (r *fakeIntelligenceRepo) CreateIntelligenceAuditJob(ctx context.Context, job *IntelligenceAuditJob) error {
	job.ID = int64(len(r.createdJobs) + 1)
	job.CreatedAt = time.Now()
	job.UpdatedAt = job.CreatedAt
	r.createdJobs = append(r.createdJobs, job)
	r.auditJobs[job.TargetID] = job
	return nil
}

func (r *fakeIntelligenceRepo) UpdateIntelligenceAuditJobSubmitted(ctx context.Context, id int64, auditID, pollURL, status string, expiresAt int64, keyFingerprint string) error {
	for _, job := range r.createdJobs {
		if job.ID == id {
			job.AuditID, job.PollURL, job.Status, job.ExpiresAt, job.KeyFingerprint = auditID, pollURL, status, expiresAt, keyFingerprint
			r.auditJobs[job.TargetID] = job
			return nil
		}
	}
	return nil
}

func (r *fakeIntelligenceRepo) UpdateIntelligenceAuditJobStatus(ctx context.Context, id int64, status, errorMessage string) error {
	for _, job := range r.createdJobs {
		if job.ID == id {
			job.Status, job.ErrorMessage = status, errorMessage
			r.auditJobs[job.TargetID] = job
			return nil
		}
	}
	return nil
}

func (r *fakeIntelligenceRepo) FinishIntelligenceAuditJob(ctx context.Context, id int64, status, errorMessage string, completedAt time.Time) error {
	for _, job := range r.createdJobs {
		if job.ID == id {
			job.Status, job.ErrorMessage, job.CompletedAt = status, errorMessage, &completedAt
			r.auditJobs[job.TargetID] = job
			return nil
		}
	}
	return nil
}

func (r *fakeIntelligenceRepo) MarkIntelligenceAuditAttempt(ctx context.Context, targetID int64, runAt, nextAt time.Time) error {
	r.markedAudit = append(r.markedAudit, nextAt)
	return nil
}

func (r *fakeIntelligenceRepo) InsertIntelligenceAuditResult(ctx context.Context, result *IntelligenceAuditResult) error {
	return r.SaveIntelligenceAuditResultAndBaseline(ctx, result, nil)
}

func (r *fakeIntelligenceRepo) SaveIntelligenceAuditResultAndBaseline(ctx context.Context, result *IntelligenceAuditResult, baseline *float64) error {
	if r.insertResultErr != nil {
		return r.insertResultErr
	}
	if baseline != nil && r.updateBaselineErr != nil {
		return r.updateBaselineErr
	}
	result.ID = int64(len(r.insertedResults) + 1)
	result.CreatedAt = time.Now()
	r.insertedResults = append(r.insertedResults, result)
	r.auditResults[result.TargetID] = result
	if baseline != nil {
		r.baselineUpdates[result.TargetID] = *baseline
	}
	return nil
}

func (r *fakeIntelligenceRepo) GetLatestIntelligenceAuditResult(ctx context.Context, targetID int64) (*IntelligenceAuditResult, error) {
	return r.auditResults[targetID], nil
}

func (r *fakeIntelligenceRepo) GetLatestIntelligenceAuditJob(ctx context.Context, targetID int64) (*IntelligenceAuditJob, error) {
	return r.auditJobs[targetID], nil
}

func (r *fakeIntelligenceRepo) ListIntelligenceAuditIQScores(ctx context.Context, targetID int64, limit int) ([]int, error) {
	return r.auditIQs[targetID], nil
}

func (r *fakeIntelligenceRepo) ListActiveIntelligenceAuditJobs(ctx context.Context) ([]IntelligenceAuditJob, error) {
	return nil, nil
}

func (r *fakeIntelligenceRepo) HasActiveIntelligenceAuditJob(ctx context.Context, targetID int64, model string) (bool, error) {
	job := r.auditJobs[targetID]
	if job == nil || job.Model != model || job.CompletedAt != nil {
		return false, nil
	}
	return job.Status == IntelligenceAuditStatusSubmitting || job.Status == IntelligenceAuditStatusQueued || job.Status == IntelligenceAuditStatusRunning, nil
}

func (r *fakeIntelligenceRepo) DisableExpiredIntelligenceProbeKeys(ctx context.Context) ([]string, error) {
	return nil, nil
}

func (r *fakeIntelligenceRepo) CountRecentIntelligenceAuditFailures(ctx context.Context, targetID int64, since time.Time) (int, error) {
	count := 0
	model := r.targetModel(targetID)
	for _, job := range r.createdJobs {
		if job.TargetID != targetID || job.Status != IntelligenceAuditStatusError || job.CreatedAt.Before(since) {
			continue
		}
		if model != "" && job.Model != "" && job.Model != model {
			continue
		}
		count++
	}
	return count, nil
}

func (r *fakeIntelligenceRepo) ListDueIntelligenceAuditTargets(ctx context.Context, now time.Time, limit int) ([]IntelligenceProbeTarget, error) {
	return append([]IntelligenceProbeTarget(nil), r.targets...), nil
}

func (r *fakeIntelligenceRepo) ListDueIntelligenceProbeTargets(ctx context.Context, now time.Time, limit int) ([]IntelligenceProbeTarget, error) {
	return nil, nil
}

func (r *fakeIntelligenceRepo) ListDueIntelligenceAnimationTargets(ctx context.Context, now time.Time, limit int) ([]IntelligenceProbeTarget, error) {
	return nil, nil
}

func (r *fakeIntelligenceRepo) PruneIntelligenceData(ctx context.Context, before time.Time) error {
	return nil
}

type fakeIntelligenceGroupRepo struct {
	GroupRepository
	group        *Group
	activeGroups []Group
}

func (r *fakeIntelligenceGroupRepo) GetByID(ctx context.Context, id int64) (*Group, error) {
	if r.group == nil || r.group.ID != id {
		return nil, ErrGroupNotFound
	}
	return r.group, nil
}

func (r *fakeIntelligenceGroupRepo) ListActive(ctx context.Context) ([]Group, error) {
	if len(r.activeGroups) > 0 {
		return append([]Group(nil), r.activeGroups...), nil
	}
	if r.group != nil {
		return []Group{*r.group}, nil
	}
	return nil, nil
}

type fakeIntelligenceUserRepo struct {
	UserRepository
	user        *User
	users       map[int64]*User
	createdUser *User
	getErr      error
}

func (r *fakeIntelligenceUserRepo) GetByID(ctx context.Context, id int64) (*User, error) {
	if r.users != nil {
		if user, ok := r.users[id]; ok && user != nil {
			copy := *user
			return &copy, nil
		}
	}
	if r.user != nil && r.user.ID == id {
		copy := *r.user
		return &copy, nil
	}
	return nil, ErrUserNotFound
}

type fakeIntelligenceUserSubRepo struct {
	UserSubscriptionRepository
	subs []UserSubscription
	err  error
}

func (r *fakeIntelligenceUserSubRepo) ListActiveByUserID(ctx context.Context, userID int64) ([]UserSubscription, error) {
	if r.err != nil {
		return nil, r.err
	}
	return append([]UserSubscription(nil), r.subs...), nil
}

func (r *fakeIntelligenceUserRepo) GetByEmail(ctx context.Context, email string) (*User, error) {
	if r.getErr != nil {
		return nil, r.getErr
	}
	if r.user != nil {
		return r.user, nil
	}
	return nil, ErrUserNotFound
}

func (r *fakeIntelligenceUserRepo) Create(ctx context.Context, user *User) error {
	user.ID = 99
	r.createdUser = user
	r.user = user
	return nil
}

type fakeIntelligenceAPIKeyRepo struct {
	APIKeyRepository
	created  *APIKey
	onCreate func(*APIKey)
}

func (r *fakeIntelligenceAPIKeyRepo) Create(ctx context.Context, key *APIKey) error {
	r.created = key
	key.ID = 55
	if r.onCreate != nil {
		r.onCreate(key)
	}
	return nil
}

func newTestIntelligenceService(repo *fakeIntelligenceRepo) *IntelligenceService {
	// 默认提供一个活跃分组（ID 5），使 SubmitAudit/UpdateTarget 的分组预检可通过；
	// 需要特殊分组的用例会显式覆盖 groupRepo。
	svc := NewIntelligenceService(repo, &fakeIntelligenceUserRepo{}, &fakeIntelligenceAPIKeyRepo{},
		&fakeIntelligenceGroupRepo{group: &Group{ID: 5, Name: "Codex", Platform: PlatformOpenAI, Status: StatusActive}},
		nil, "http://127.0.0.1:1")
	svc.now = func() time.Time { return time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC) }
	return svc
}

func TestIntelligenceTargetCreateValidationAndDefaults(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	svc := newTestIntelligenceService(repo)
	svc.groupRepo = &fakeIntelligenceGroupRepo{group: &Group{ID: 5, Name: "Codex", Platform: PlatformOpenAI, Status: StatusActive}}

	_, err := svc.CreateTarget(context.Background(), IntelligenceProbeTargetInput{GroupID: 5, Model: " "})
	require.Error(t, err)

	_, err = svc.CreateTarget(context.Background(), IntelligenceProbeTargetInput{GroupID: 999, Model: "gpt-6.3-astra"})
	require.Error(t, err)

	t.Run("defaults", func(t *testing.T) {
		target, err := svc.CreateTarget(context.Background(), IntelligenceProbeTargetInput{GroupID: 5, Model: " gpt-6.3-astra "})
		require.NoError(t, err)
		require.True(t, target.Enabled)
		require.True(t, target.AnimationEnabled)
		require.True(t, target.AuditEnabled)
		require.Equal(t, IntelligenceDefaultIntervalSeconds, target.IntervalSeconds)
		require.Equal(t, IntelligenceDefaultAnimationIntervalSeconds, target.AnimationIntervalSeconds)
		require.Equal(t, IntelligenceDefaultAuditIntervalSeconds, target.AuditIntervalSeconds)
		require.Equal(t, IntelligenceDefaultAuditTimeoutSeconds, target.AuditTimeoutSeconds)
		require.Equal(t, "auto", target.AuditProtocol)
		require.Equal(t, []string{"iq", "fingerprint"}, target.AuditSections)
		require.Equal(t, "gpt-6.3-astra", target.Model)
		require.Equal(t, "Codex", target.GroupName)
	})

	t.Run("reject invalid values", func(t *testing.T) {
		badInterval := 10
		badProtocol := "grpc"
		badSections := []string{"pelican", "unknown"}
		badBaseline := 120.0
		for _, in := range []IntelligenceProbeTargetInput{
			{GroupID: 5, Model: "gpt-6.3-astra", IntervalSeconds: &badInterval},
			{GroupID: 5, Model: "gpt-6.3-astra", AuditProtocol: &badProtocol},
			{GroupID: 5, Model: "gpt-6.3-astra", AuditSections: &badSections},
			{GroupID: 5, Model: "gpt-6.3-astra", BaselineIQScore: &badBaseline},
		} {
			_, err := svc.CreateTarget(context.Background(), in)
			require.Error(t, err)
		}
	})

	t.Run("duplicate returns friendly error", func(t *testing.T) {
		repo.failCreate = ErrIntelligenceTargetExists
		_, err := svc.CreateTarget(context.Background(), IntelligenceProbeTargetInput{GroupID: 5, Model: "duplicate"})
		require.ErrorIs(t, err, ErrIntelligenceTargetExists)
		require.Contains(t, err.Error(), "该分组下已存在相同模型的检测目标")
		repo.failCreate = nil
	})
}

func TestIntelligenceTargetUpdateAndScheduleReset(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	svc := newTestIntelligenceService(repo)
	svc.groupRepo = &fakeIntelligenceGroupRepo{group: &Group{ID: 5, Name: "Codex", Platform: PlatformOpenAI, Status: StatusActive}}
	created, err := svc.CreateTarget(context.Background(), IntelligenceProbeTargetInput{GroupID: 5, Model: "gpt-6.3-astra"})
	require.NoError(t, err)

	baseline := 91.5
	disabled := false
	updated, err := svc.UpdateTarget(context.Background(), created.ID, IntelligenceProbeTargetInput{
		Enabled:         &disabled,
		BaselineIQScore: &baseline,
	})
	require.NoError(t, err)
	require.False(t, updated.Enabled)
	require.NotNil(t, updated.BaselineIQScore)
	require.InDelta(t, 91.5, *updated.BaselineIQScore, 1e-9)

	updated, err = svc.UpdateTarget(context.Background(), created.ID, IntelligenceProbeTargetInput{ClearBaseline: true})
	require.NoError(t, err)
	require.Nil(t, updated.BaselineIQScore)

	require.Error(t, svc.ResetTargetSchedule(context.Background(), created.ID, "audit"))

	enabled := true
	updated, err = svc.UpdateTarget(context.Background(), created.ID, IntelligenceProbeTargetInput{Enabled: &enabled})
	require.NoError(t, err)
	require.True(t, updated.Enabled)
	require.NoError(t, svc.ResetTargetSchedule(context.Background(), created.ID, "audit"))
	updated, _ = repo.GetIntelligenceTarget(context.Background(), created.ID)
	require.True(t, updated.NextAuditAt.Equal(svc.clock()))
	require.Error(t, svc.ResetTargetSchedule(context.Background(), created.ID, "bogus"))
}

func TestIntelligenceGetStatusAggregatesMetrics(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	svc := newTestIntelligenceService(repo)
	now := svc.clock()
	target := IntelligenceProbeTarget{
		ID: 1, GroupID: 5, GroupName: "Codex", GroupPlatform: PlatformOpenAI, Model: "gpt-6.3-astra",
		Enabled: true, IntervalSeconds: 600, AnimationEnabled: true, AnimationIntervalSeconds: 3600,
		AuditEnabled: true, AuditIntervalSeconds: 86400, AuditSections: []string{"iq", "fingerprint"},
		AuditProtocol: "auto", AuditTimeoutSeconds: 360,
	}
	repo.targets = []IntelligenceProbeTarget{target}
	pass := intelligenceRun(1, IntelligenceOutcomePass, 4000, 900, now)
	wrong := intelligenceRun(2, IntelligenceOutcomeWrong, 5000, 1100, now.Add(time.Minute))
	repo.runs[1] = []IntelligenceProbeRun{wrong, pass}
	repo.dayStats[1] = IntelligenceProbeDayStats{Total: 10, Passed: 9}
	repo.cacheRates[5] = IntelligenceCacheRate{Requests: 20, CacheRead: 5, Denominator: 10}
	repo.animationMeta[1] = &IntelligenceArtifactMeta{ID: 8, RunID: 9, Outcome: IntelligenceOutcomePass}

	status, err := svc.GetStatus(context.Background())
	require.NoError(t, err)
	require.Len(t, status.Items, 1)
	require.Equal(t, "https://chanshui.cc", status.ChanshuiBaseURL)
	require.False(t, status.GatewayConfigured)
	item := status.Items[0]
	require.Equal(t, 2, item.Probe.Total)
	require.Equal(t, 1, item.Probe.Passed)
	require.Equal(t, IntelligenceStateObserving, item.Probe.State)
	require.NotNil(t, item.Probe.CacheRate24h)
	require.InDelta(t, 0.5, *item.Probe.CacheRate24h, 1e-9)
	require.NotNil(t, item.Animation)
	require.Equal(t, int64(8), item.Animation.ID)

	svc.gatewayBaseURLOverride = "https://sub2api.example/"
	status, err = svc.GetStatus(context.Background())
	require.NoError(t, err)
	require.True(t, status.GatewayConfigured)
	require.Equal(t, "https://sub2api.example", status.GatewayBaseURL)
}

func intelligenceRun(id int64, outcome string, durationMs, firstTokenMs int, at time.Time) IntelligenceProbeRun {
	ttft := firstTokenMs
	return IntelligenceProbeRun{
		ID: id, TargetID: 1, GroupID: 5, Model: "gpt-6.3-astra", Kind: IntelligenceProbeKindReasoning,
		Outcome: outcome, DurationMs: durationMs, FirstTokenMs: &ttft, CreatedAt: at,
	}
}

func TestIntelligenceProbeIdentityAndKey(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	userRepo := &fakeIntelligenceUserRepo{getErr: ErrUserNotFound}
	apiKeyRepo := &fakeIntelligenceAPIKeyRepo{}
	apiKeyRepo.onCreate = func(key *APIKey) {
		repo.probeKeys[*key.GroupID] = key.Key
		if key.ExpiresAt != nil {
			repo.probeKeyExpiries[*key.GroupID] = *key.ExpiresAt
		}
	}
	svc := NewIntelligenceService(repo, userRepo, apiKeyRepo, &fakeIntelligenceGroupRepo{}, nil, "http://127.0.0.1:1")

	key, err := svc.EnsureProbeAPIKey(context.Background(), 5)
	require.NoError(t, err)
	require.Regexp(t, "^sk-intel-[0-9a-f]{48}$", key)
	require.NotNil(t, userRepo.createdUser)
	require.Equal(t, IntelligenceProbeUserEmail, userRepo.createdUser.Email)
	require.Equal(t, IntelligenceProbeUsername, userRepo.createdUser.Username)
	require.Equal(t, IntelligenceProbeUserMarker, userRepo.createdUser.Notes)
	require.Equal(t, RoleUser, userRepo.createdUser.Role)
	require.Equal(t, StatusActive, userRepo.createdUser.Status)
	require.NotNil(t, apiKeyRepo.created)
	require.Equal(t, intelligenceProbeKeyName(5), apiKeyRepo.created.Name)
	require.NotNil(t, apiKeyRepo.created.GroupID)
	require.Equal(t, int64(5), *apiKeyRepo.created.GroupID)

	again, err := svc.EnsureProbeAPIKey(context.Background(), 5)
	require.NoError(t, err)
	require.Equal(t, key, again)
	require.Equal(t, 1, len(repo.probeKeys))

	credential := &APIKey{
		Name: intelligenceProbeKeyName(5),
		User: &User{Email: IntelligenceProbeUserEmail, Username: IntelligenceProbeUsername},
	}
	require.True(t, IsIntelligenceProbeCredential(credential, key))
	require.False(t, IsIntelligenceProbeCredential(credential, "sk-other-key"))
	require.False(t, IsIntelligenceProbeCredential(&APIKey{Name: "normal", User: credential.User}, key))
	require.False(t, IsIntelligenceProbeCredential(credential, "xsk-intel-x"))

	reservedEmailUser := &User{ID: 3, Email: IntelligenceProbeUserEmail, Username: "attacker", Notes: ""}
	svcConflict := NewIntelligenceService(repo, &fakeIntelligenceUserRepo{user: reservedEmailUser}, apiKeyRepo, &fakeIntelligenceGroupRepo{}, nil, "http://127.0.0.1:1")
	_, err = svcConflict.EnsureProbeAPIKey(context.Background(), 6)
	require.Error(t, err)
}

func TestIntelligenceSubmitAudit(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	repo.probeKeys[5] = "sk-intel-existing"
	repo.probeKeyExpiries[5] = time.Now().Add(24 * time.Hour)
	svc := newTestIntelligenceService(repo)
	svc.gatewayBaseURLOverride = "https://sub2api.example"
	svc.groupRepo = &fakeIntelligenceGroupRepo{group: &Group{ID: 5, Name: "Codex", Platform: PlatformOpenAI, Status: StatusActive}}
	var received map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/v1/audits", r.URL.Path)
		require.NoError(t, json.NewDecoder(r.Body).Decode(&received))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = fmt.Fprint(w, `{"id":"audit-9","poll_url":"/api/v1/audits/audit-9","status":"queued","expires_at":1999999999}`)
	}))
	defer srv.Close()
	svc.chanshui = &chanshuiAuditClient{baseURL: srv.URL, client: srv.Client()}

	target := IntelligenceProbeTarget{
		ID: 1, GroupID: 5, GroupPlatform: PlatformOpenAI, Model: "gpt-6.3-astra",
		AuditSections: []string{"iq", "fingerprint"}, AuditProtocol: "auto",
		AuditTimeoutSeconds: 360, AuditIntervalSeconds: 86400,
	}
	job, cooldown, err := svc.SubmitAudit(context.Background(), target)
	require.NoError(t, err)
	require.Zero(t, cooldown)
	require.NotNil(t, job)
	require.Equal(t, "audit-9", job.AuditID)
	require.Equal(t, IntelligenceAuditStatusQueued, job.Status)
	require.Equal(t, "https://sub2api.example", received["base_url"])
	require.Equal(t, "sk-intel-existing", received["api_key"])
	require.Equal(t, "chat", received["protocol"])
	require.Equal(t, []any{"iq", "fingerprint"}, received["sections"])
	require.NotEmpty(t, repo.markedAudit)
	require.NotEmpty(t, repo.createdJobs)
}

func TestIntelligenceSubmitAuditRateLimitAndMissingGateway(t *testing.T) {
	t.Run("429 returns cooldown and schedules short retry", func(t *testing.T) {
		repo := newFakeIntelligenceRepo()
		repo.probeKeys[5] = "sk-intel-existing"
		repo.probeKeyExpiries[5] = time.Now().Add(24 * time.Hour)
		svc := newTestIntelligenceService(repo)
		svc.gatewayBaseURLOverride = "https://sub2api.example"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "45")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = fmt.Fprint(w, `{"error":"公共检测每分钟 1 次"}`)
		}))
		defer srv.Close()
		svc.chanshui = &chanshuiAuditClient{baseURL: srv.URL, client: srv.Client()}
		target := IntelligenceProbeTarget{
			ID: 1, GroupID: 5, GroupPlatform: PlatformOpenAI, Model: "gpt-6.3-astra",
			AuditSections: []string{"iq"}, AuditProtocol: "chat", AuditTimeoutSeconds: 360, AuditIntervalSeconds: 86400,
		}
		job, cooldown, err := svc.SubmitAudit(context.Background(), target)
		require.NoError(t, err)
		require.Equal(t, 45*time.Second, cooldown)
		require.Equal(t, IntelligenceAuditStatusError, job.Status)
		require.Empty(t, repo.insertedResults)
		require.NotEmpty(t, repo.markedAudit)
		require.True(t, repo.markedAudit[len(repo.markedAudit)-1].After(svc.clock()))
	})

	t.Run("missing gateway records audit error", func(t *testing.T) {
		repo := newFakeIntelligenceRepo()
		svc := newTestIntelligenceService(repo)
		target := IntelligenceProbeTarget{
			ID: 1, GroupID: 5, GroupPlatform: PlatformOpenAI, Model: "gpt-6.3-astra",
			AuditSections: []string{"iq"}, AuditProtocol: "chat", AuditTimeoutSeconds: 360, AuditIntervalSeconds: 86400,
		}
		job, _, err := svc.SubmitAudit(context.Background(), target)
		require.NoError(t, err)
		require.Equal(t, IntelligenceAuditStatusError, job.Status)
		require.Len(t, repo.insertedResults, 1)
		require.Equal(t, IntelligenceDecisionError, repo.insertedResults[0].DecisionStatus)
		require.Contains(t, repo.insertedResults[0].ErrorMessage, "未配置站点地址")
	})
}

func TestIntelligencePollAuditJobSetsBaselineAndDecision(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	target := IntelligenceProbeTarget{
		ID: 1, GroupID: 5, GroupPlatform: PlatformOpenAI, Model: "claude-opus-4.6",
		AuditSections: []string{"iq", "fingerprint"}, AuditProtocol: "auto", AuditTimeoutSeconds: 360,
	}
	repo.targets = []IntelligenceProbeTarget{target}
	repo.auditIQs[1] = []int{95, 93}
	svc := newTestIntelligenceService(repo)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/v1/audits/audit-3", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{
			"id":"audit-3","status":"done",
			"verdict":{
				"scoring_version":"v11",
				"iq":{"score":80,"complete":true},
				"fingerprint":{"top_model":"claude-opus-4-6","top_prob":0.99,"confidence_reached":true},
				"total":{"score":70},
				"integrity":{"score":90,"coverage":100}
			},
			"probes":[{"id":"iq","status":"done"},{"id":"fingerprint","status":"done"}]
		}`)
	}))
	defer srv.Close()
	svc.chanshui = &chanshuiAuditClient{baseURL: srv.URL, client: srv.Client()}

	job := IntelligenceAuditJob{
		ID: 4, TargetID: 1, GroupID: 5, Model: target.Model, ServiceURL: srv.URL,
		AuditID: "audit-3", Status: IntelligenceAuditStatusRunning, ExpiresAt: svc.clock().Add(time.Hour).Unix(),
	}
	repo.createdJobs = []*IntelligenceAuditJob{&job}
	require.NoError(t, svc.PollAuditJob(context.Background(), job))
	require.Equal(t, IntelligenceAuditStatusDone, job.Status)
	require.Len(t, repo.insertedResults, 1)
	result := repo.insertedResults[0]
	require.NotNil(t, result.IQScore)
	require.Equal(t, 80, *result.IQScore)
	require.Equal(t, IntelligenceFingerprintMatch, result.FingerprintState)
	require.Equal(t, IntelligenceDecisionDegraded, result.DecisionStatus)
	require.InDelta(t, 95.0, repo.baselineUpdates[1], 1e-9)
}

func TestIntelligencePollAuditJobUnknownOnMissingAudit(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	target := IntelligenceProbeTarget{ID: 1, GroupID: 5, Model: "gpt-6.3-astra"}
	repo.targets = []IntelligenceProbeTarget{target}
	svc := newTestIntelligenceService(repo)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, `{"error":"检测不存在或已过期"}`)
	}))
	defer srv.Close()
	svc.chanshui = &chanshuiAuditClient{baseURL: srv.URL, client: srv.Client()}
	job := IntelligenceAuditJob{ID: 5, TargetID: 1, GroupID: 5, Model: target.Model, ServiceURL: srv.URL, AuditID: "missing", Status: IntelligenceAuditStatusRunning, ExpiresAt: svc.clock().Add(time.Hour).Unix()}
	repo.createdJobs = []*IntelligenceAuditJob{&job}
	require.NoError(t, svc.PollAuditJob(context.Background(), job))
	require.Equal(t, IntelligenceAuditStatusUnknown, job.Status)
	require.Len(t, repo.insertedResults, 1)
	require.Equal(t, IntelligenceDecisionError, repo.insertedResults[0].DecisionStatus)
}

func TestEnsureProbeUserErrors(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	userRepo := &fakeIntelligenceUserRepo{getErr: errors.New("db down")}
	svc := NewIntelligenceService(repo, userRepo, &fakeIntelligenceAPIKeyRepo{}, &fakeIntelligenceGroupRepo{}, nil, "http://127.0.0.1:1")
	_, err := svc.EnsureProbeUser(context.Background())
	require.Error(t, err)
}

func TestIntelligenceRunnerSubmitsAtMostOneAuditPerMinute(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	repo.auditJobs = map[int64]*IntelligenceAuditJob{}
	repo.probeKeys[5] = "sk-intel-existing"
	repo.probeKeyExpiries[5] = time.Now().Add(24 * time.Hour)
	target := IntelligenceProbeTarget{
		ID: 1, GroupID: 5, GroupPlatform: PlatformOpenAI, Model: "gpt-6.3-astra",
		Enabled: true, AuditEnabled: true, AuditIntervalSeconds: 86400,
		AuditSections: []string{"iq", "fingerprint"}, AuditProtocol: "auto", AuditTimeoutSeconds: 360,
	}
	repo.targets = []IntelligenceProbeTarget{target}
	svc := newTestIntelligenceService(repo)
	svc.gatewayBaseURLOverride = "https://sub2api.example"
	var submissions int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			submissions++
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = fmt.Fprintf(w, `{"id":"audit-%d","poll_url":"/api/v1/audits/audit-%d","status":"queued","expires_at":1999999999}`, submissions, submissions)
	}))
	defer srv.Close()
	svc.chanshui = &chanshuiAuditClient{baseURL: srv.URL, client: srv.Client()}

	now := svc.clock()
	runner := NewIntelligenceRunnerService(svc)
	runner.now = func() time.Time { return now }
	runner.RunOnce(context.Background())
	require.Equal(t, 1, len(repo.createdJobs))
	require.Equal(t, 1, submissions)

	// A second cycle within 60 seconds must not submit another audit.
	now = now.Add(30 * time.Second)
	runner.now = func() time.Time { return now }
	runner.RunOnce(context.Background())
	require.Equal(t, 1, len(repo.createdJobs))
	require.Equal(t, 1, submissions)

	// After the global gap, another audit can be submitted (the first job is
	// now done, so the in-flight guard no longer blocks).
	if job := repo.auditJobs[1]; job != nil {
		done := now
		job.Status = IntelligenceAuditStatusDone
		job.CompletedAt = &done
	}
	now = now.Add(31 * time.Second)
	runner.now = func() time.Time { return now }
	runner.RunOnce(context.Background())
	require.Equal(t, 2, len(repo.createdJobs))
	require.Equal(t, 2, submissions)
}

func TestIntelligenceRunQuestionPromptFallback(t *testing.T) {
	question := generateIntelligenceDetectionQuestions(time.Now().UnixNano(), 1)[0]
	require.Equal(t, "小明有 3 个盒子", intelligenceRunQuestionPrompt(IntelligenceProbeRun{QuestionPrompt: "小明有 3 个盒子"}))
	require.NotEmpty(t, intelligenceRunQuestionPrompt(IntelligenceProbeRun{QuestionPrompt: question.Prompt}))
	require.NotContains(t, intelligenceRunQuestionPrompt(IntelligenceProbeRun{QuestionPrompt: question.Prompt}), "[URL]")
	require.Contains(t, intelligenceRunQuestionPrompt(IntelligenceProbeRun{QuestionID: "123:q02"}), "这个数是多少")
	require.Equal(t, intelligenceAnimationPrompt, intelligenceRunQuestionPrompt(IntelligenceProbeRun{QuestionID: "pelican"}))
	require.Empty(t, intelligenceRunQuestionPrompt(IntelligenceProbeRun{QuestionID: "unknown"}))
}

func TestIntelligenceListTargetRuns(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	now := time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC)
	repo.targets = []IntelligenceProbeTarget{{ID: 1, GroupID: 5, Model: "gpt-6.3-astra"}}
	repo.runs[1] = []IntelligenceProbeRun{
		{ID: 2, TargetID: 1, GroupID: 5, Model: "gpt-6.3-astra", Kind: IntelligenceProbeKindReasoning, QuestionID: "123:q02", Outcome: IntelligenceOutcomeWrong, ExpectedAnswer: "10", AnswerText: "12", RawResponse: "最终答案：12", DurationMs: 5000, CreatedAt: now},
		{ID: 3, TargetID: 1, GroupID: 5, Model: "gpt-6.3-astra", Kind: IntelligenceProbeKindAnimation, QuestionID: "pelican", Outcome: IntelligenceOutcomeError, ErrorKind: "timeout", ErrorMessage: "探测请求超时", QuestionPrompt: intelligenceAnimationPrompt, CreatedAt: now.Add(time.Minute)},
	}
	svc := newTestIntelligenceService(repo)

	details, err := svc.ListTargetRuns(context.Background(), 1, "reasoning", 20)
	require.NoError(t, err)
	require.Len(t, details, 1)
	require.Equal(t, int64(2), details[0].ID)
	require.Equal(t, "10", details[0].ExpectedAnswer)
	require.Equal(t, "12", details[0].AnswerText)
	require.Equal(t, "最终答案：12", details[0].RawResponse)
	require.Contains(t, details[0].QuestionPrompt, "这个数是多少")

	_, err = svc.ListTargetRuns(context.Background(), 1, "bogus", 20)
	require.Error(t, err)
	_, err = svc.ListTargetRuns(context.Background(), 999, "reasoning", 20)
	require.Error(t, err)
}

func TestIntelligenceGetStatusIncludesLatestQuestionAndAnimationRun(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	svc := newTestIntelligenceService(repo)
	now := svc.clock()
	repo.targets = []IntelligenceProbeTarget{{ID: 1, GroupID: 5, GroupName: "Codex", GroupPlatform: PlatformOpenAI, Model: "gpt-6.3-astra", Enabled: true, AnimationEnabled: true}}
	repo.runs[1] = []IntelligenceProbeRun{
		{ID: 1, TargetID: 1, GroupID: 5, Model: "gpt-6.3-astra", Kind: IntelligenceProbeKindReasoning, QuestionID: "1:q01", Outcome: IntelligenceOutcomePass, DurationMs: 4000, FirstTokenMs: intPtrIntelligence(900), CreatedAt: now},
		{ID: 2, TargetID: 1, GroupID: 5, Model: "gpt-6.3-astra", Kind: IntelligenceProbeKindAnimation, QuestionID: "pelican", Outcome: IntelligenceOutcomeError, ErrorKind: "timeout", ErrorMessage: "探测请求超时", DurationMs: 240000, CreatedAt: now.Add(time.Minute)},
	}
	status, err := svc.GetStatus(context.Background())
	require.NoError(t, err)
	require.Len(t, status.Items, 1)
	require.Contains(t, status.Items[0].Probe.LatestQuestion, "小明有 3 个盒子")
	require.NotNil(t, status.Items[0].AnimationRun)
	require.Equal(t, IntelligenceOutcomeError, status.Items[0].AnimationRun.Outcome)
	require.Equal(t, "timeout", status.Items[0].AnimationRun.ErrorKind)
}

func intPtrIntelligence(v int) *int { return &v }

func TestIntelligenceResetAnimationDisabled(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	svc := newTestIntelligenceService(repo)
	repo.targets = []IntelligenceProbeTarget{{ID: 1, GroupID: 5, Model: "gpt-6.3-astra", Enabled: true, AnimationEnabled: false}}
	err := svc.ResetTargetSchedule(context.Background(), 1, "animation")
	require.Error(t, err)
	require.Contains(t, err.Error(), "动画题")
}
