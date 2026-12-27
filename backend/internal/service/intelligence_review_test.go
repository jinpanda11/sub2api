package service

import (
	"sort"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type fakeIntelligenceInvalidator struct {
	keys []string
}

func (f *fakeIntelligenceInvalidator) InvalidateAuthCacheByKey(_ context.Context, key string) {
	f.keys = append(f.keys, key)
}

func (f *fakeIntelligenceInvalidator) InvalidateAuthCacheByUserID(context.Context, int64) {}

func (f *fakeIntelligenceInvalidator) InvalidateAuthCacheByGroupID(context.Context, int64) {}

func TestIntelligenceProbeKeyExpires(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	apiKeyRepo := &fakeIntelligenceAPIKeyRepo{}
	svc := NewIntelligenceService(repo, &fakeIntelligenceUserRepo{}, apiKeyRepo, &fakeIntelligenceGroupRepo{}, nil, "http://127.0.0.1:1")
	svc.now = func() time.Time { return time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC) }

	_, err := svc.EnsureProbeAPIKey(context.Background(), 5)
	require.NoError(t, err)
	require.NotNil(t, apiKeyRepo.created)
	require.NotNil(t, apiKeyRepo.created.ExpiresAt)
	require.True(t, apiKeyRepo.created.ExpiresAt.Equal(svc.clock().Add(intelligenceProbeKeyTTL)))
}

func TestIntelligenceUpdateTargetModelChangeResetsScheduleAndBaseline(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	svc := newTestIntelligenceService(repo)
	svc.groupRepo = &fakeIntelligenceGroupRepo{group: &Group{ID: 5, Name: "Codex", Platform: PlatformOpenAI, Status: StatusActive}}
	created, err := svc.CreateTarget(context.Background(), IntelligenceProbeTargetInput{GroupID: 5, Model: "gpt-old"})
	require.NoError(t, err)

	oldNext := svc.clock().Add(5 * time.Hour)
	require.NoError(t, repo.UpdateIntelligenceTargetSchedule(context.Background(), created.ID, &oldNext, &oldNext, &oldNext))
	baseline := 90.0
	_, err = svc.UpdateTarget(context.Background(), created.ID, IntelligenceProbeTargetInput{BaselineIQScore: &baseline})
	require.NoError(t, err)

	sections := []string{"iq"}
	updated, err := svc.UpdateTarget(context.Background(), created.ID, IntelligenceProbeTargetInput{AuditSections: &sections})
	require.NoError(t, err)
	require.True(t, updated.NextProbeAt.Equal(oldNext), "config-only update must not overwrite schedule")
	require.True(t, updated.NextAnimationAt.Equal(oldNext))
	require.True(t, updated.NextAuditAt.Equal(oldNext))

	lastRun := svc.clock().Add(-time.Hour)
	repo.targets[0].LastProbeAt = &lastRun
	repo.targets[0].LastAnimationAt = &lastRun
	repo.targets[0].LastAuditAt = &lastRun

	updated, err = svc.UpdateTarget(context.Background(), created.ID, IntelligenceProbeTargetInput{Model: "gpt-new"})
	require.NoError(t, err)
	require.Equal(t, "gpt-new", updated.Model)
	require.Nil(t, updated.BaselineIQScore)
	require.True(t, updated.NextProbeAt.Equal(svc.clock()))
	require.True(t, updated.NextAnimationAt.Equal(svc.clock()))
	require.True(t, updated.NextAuditAt.Equal(svc.clock()))
	require.Nil(t, updated.LastProbeAt)
	require.Nil(t, updated.LastAnimationAt)
	require.Nil(t, updated.LastAuditAt)
}

func TestIntelligenceDeleteTargetDisablesProbeKeyWhenGroupBecomesEmpty(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	repo.probeKeys[5] = "sk-intel-group-5"
	repo.probeKeyExpiries[5] = time.Now().Add(24 * time.Hour)
	repo.targets = []IntelligenceProbeTarget{
		{ID: 1, GroupID: 5, Model: "a"},
		{ID: 2, GroupID: 5, Model: "b"},
	}
	svc := newTestIntelligenceService(repo)
	invalidator := &fakeIntelligenceInvalidator{}
	svc.SetAPIKeyCacheInvalidator(invalidator)

	require.NoError(t, svc.DeleteTarget(context.Background(), 1))
	require.False(t, repo.disabledGroups[5])
	require.Empty(t, invalidator.keys)
	require.NoError(t, svc.DeleteTarget(context.Background(), 2))
	require.True(t, repo.disabledGroups[5])
	require.Equal(t, []string{"sk-intel-group-5"}, invalidator.keys)
}

func TestIntelligenceArtifactRenderToken(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	base := time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC)
	svc := newTestIntelligenceService(repo)
	svc.now = func() time.Time { return base }
	repo.targets = []IntelligenceProbeTarget{{ID: 1, GroupID: 5, Model: "m"}}
	repo.artifacts[8] = &IntelligenceProbeArtifact{
		ID: 8, TargetID: 1, RunID: 2, Model: "m", HTML: "<svg><script>requestAnimationFrame(()=>{})</script></svg>",
	}

	artifact, err := svc.GetArtifact(context.Background(), 8)
	require.NoError(t, err)
	require.Contains(t, artifact.HTML, "Content-Security-Policy")
	require.Contains(t, artifact.RenderURL, "/api/v1/intelligence/artifacts/8/render?token=")
	token := strings.SplitN(artifact.RenderURL, "token=", 2)[1]

	resolved, err := svc.ResolveArtifactRender(context.Background(), 8, token)
	require.NoError(t, err)
	require.Contains(t, resolved.HTML, "requestAnimationFrame")

	tampered := token[:len(token)-1] + "0"
	if tampered == token {
		tampered = token[:len(token)-1] + "1"
	}
	_, err = svc.ResolveArtifactRender(context.Background(), 8, tampered)
	require.ErrorIs(t, err, ErrIntelligenceRenderTokenInvalid)

	_, err = svc.ResolveArtifactRender(context.Background(), 9, token)
	require.ErrorIs(t, err, ErrIntelligenceRenderTokenInvalid)

	svc.now = func() time.Time { return base.Add(intelligenceArtifactRenderTokenTTL + time.Second) }
	_, err = svc.ResolveArtifactRender(context.Background(), 8, token)
	require.ErrorIs(t, err, ErrIntelligenceRenderTokenInvalid)
}

func TestIntelligenceSubmitAuditDoneImmediatelyPolls(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	repo.probeKeys[5] = "sk-intel-existing"
	repo.probeKeyExpiries[5] = time.Now().Add(24 * time.Hour)
	svc := newTestIntelligenceService(repo)
	svc.gatewayBaseURLOverride = "https://sub2api.example"
	var polls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodPost:
			w.WriteHeader(http.StatusAccepted)
			_, _ = fmt.Fprint(w, `{"id":"audit-done","poll_url":"/api/v1/audits/audit-done","status":"done","expires_at":1999999999}`)
		case http.MethodGet:
			polls++
			_, _ = fmt.Fprint(w, `{"id":"audit-done","status":"done","verdict":{"iq":{"score":90,"complete":true},"fingerprint":{"top_model":"gpt-6.3-astra","top_prob":0.99,"confidence_reached":true}},"probes":[{"id":"iq","status":"done"},{"id":"fingerprint","status":"done"}]}`)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()
	svc.chanshui = &chanshuiAuditClient{baseURL: srv.URL, client: srv.Client()}

	target := IntelligenceProbeTarget{
		ID: 1, GroupID: 5, GroupPlatform: PlatformOpenAI, Model: "gpt-6.3-astra",
		AuditSections: []string{"iq", "fingerprint"}, AuditProtocol: "auto",
		AuditTimeoutSeconds: 360, AuditIntervalSeconds: 86400,
	}
	repo.targets = []IntelligenceProbeTarget{target}
	job, cooldown, err := svc.SubmitAudit(context.Background(), target)
	require.NoError(t, err)
	require.Zero(t, cooldown)
	require.NotNil(t, job)
	require.Equal(t, IntelligenceAuditStatusDone, job.Status)
	require.Equal(t, 1, polls)
	require.Len(t, repo.insertedResults, 1)
	require.Equal(t, 90, *repo.insertedResults[0].IQScore)
}

func TestIntelligenceSubmitAuditTransientCooldownAndBackoff(t *testing.T) {
	t.Run("503 sets cooldown and short retry", func(t *testing.T) {
		repo := newFakeIntelligenceRepo()
		repo.probeKeys[5] = "sk-intel-existing"
		repo.probeKeyExpiries[5] = time.Now().Add(24 * time.Hour)
		svc := newTestIntelligenceService(repo)
		svc.gatewayBaseURLOverride = "https://sub2api.example"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprint(w, `{"error":{"message":"busy"}}`)
		}))
		defer srv.Close()
		svc.chanshui = &chanshuiAuditClient{baseURL: srv.URL, client: srv.Client()}
		target := IntelligenceProbeTarget{
			ID: 1, GroupID: 5, GroupPlatform: PlatformOpenAI, Model: "gpt-6.3-astra",
			AuditSections: []string{"iq"}, AuditProtocol: "chat", AuditTimeoutSeconds: 360, AuditIntervalSeconds: 86400,
		}
		repo.targets = []IntelligenceProbeTarget{target}
		job, cooldown, err := svc.SubmitAudit(context.Background(), target)
		require.NoError(t, err)
		require.Equal(t, 30*time.Second, cooldown)
		require.Equal(t, IntelligenceAuditStatusError, job.Status)
		require.Empty(t, repo.insertedResults)
		require.NotEmpty(t, repo.markedAudit)
		require.True(t, repo.markedAudit[len(repo.markedAudit)-1].Equal(svc.clock().Add(30*time.Second)))
	})

	t.Run("consecutive 5xx failures back off and record at threshold", func(t *testing.T) {
		repo := newFakeIntelligenceRepo()
		repo.probeKeys[5] = "sk-intel-existing"
		repo.probeKeyExpiries[5] = time.Now().Add(24 * time.Hour)
		svc := newTestIntelligenceService(repo)
		svc.now = func() time.Time { return time.Now().UTC() }
		svc.gatewayBaseURLOverride = "https://sub2api.example"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprint(w, `{"error":"boom"}`)
		}))
		defer srv.Close()
		svc.chanshui = &chanshuiAuditClient{baseURL: srv.URL, client: srv.Client()}
		target := IntelligenceProbeTarget{
			ID: 1, GroupID: 5, GroupPlatform: PlatformOpenAI, Model: "gpt-6.3-astra",
			AuditSections: []string{"iq"}, AuditProtocol: "chat", AuditTimeoutSeconds: 360, AuditIntervalSeconds: 86400,
		}
		repo.targets = []IntelligenceProbeTarget{target}

		backoffs := []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute}
		for i, backoff := range backoffs {
			job, cooldown, err := svc.SubmitAudit(context.Background(), target)
			require.NoError(t, err)
			require.Zero(t, cooldown)
			require.Equal(t, IntelligenceAuditStatusError, job.Status)
			require.WithinDuration(t, svc.clock().Add(backoff), repo.markedAudit[len(repo.markedAudit)-1], 2*time.Second)
			if i == 2 {
				require.Len(t, repo.insertedResults, 1)
			} else {
				require.Empty(t, repo.insertedResults)
			}
		}
		require.Len(t, repo.createdJobs, 3)
	})
}

func TestIntelligencePollAuditJobIgnoresOldModel(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	target := IntelligenceProbeTarget{ID: 1, GroupID: 5, Model: "gpt-new"}
	repo.targets = []IntelligenceProbeTarget{target}
	svc := newTestIntelligenceService(repo)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"id":"audit-old","status":"done","verdict":{"iq":{"score":90,"complete":true}},"probes":[]}`)
	}))
	defer srv.Close()
	svc.chanshui = &chanshuiAuditClient{baseURL: srv.URL, client: srv.Client()}
	job := IntelligenceAuditJob{
		ID: 4, TargetID: 1, GroupID: 5, Model: "gpt-old", ServiceURL: srv.URL,
		AuditID: "audit-old", Status: IntelligenceAuditStatusRunning, ExpiresAt: svc.clock().Add(time.Hour).Unix(),
	}
	repo.createdJobs = []*IntelligenceAuditJob{&job}
	require.NoError(t, svc.PollAuditJob(context.Background(), job))
	require.Equal(t, IntelligenceAuditStatusUnknown, job.Status)
	require.Empty(t, repo.insertedResults)
}

func TestIntelligencePollAuditJobOldModelFailuresDoNotPolluteNewModel(t *testing.T) {
	t.Run("404 old model task does not record new model error", func(t *testing.T) {
		repo := newFakeIntelligenceRepo()
		target := IntelligenceProbeTarget{ID: 1, GroupID: 5, Model: "gpt-new"}
		repo.targets = []IntelligenceProbeTarget{target}
		svc := newTestIntelligenceService(repo)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = fmt.Fprint(w, `{"error":"gone"}`)
		}))
		defer srv.Close()
		svc.chanshui = &chanshuiAuditClient{baseURL: srv.URL, client: srv.Client()}
		job := IntelligenceAuditJob{
			ID: 6, TargetID: 1, GroupID: 5, Model: "gpt-old", ServiceURL: srv.URL,
			AuditID: "audit-old", Status: IntelligenceAuditStatusRunning, ExpiresAt: svc.clock().Add(time.Hour).Unix(),
		}
		repo.createdJobs = []*IntelligenceAuditJob{&job}
		require.NoError(t, svc.PollAuditJob(context.Background(), job))
		require.Equal(t, IntelligenceAuditStatusUnknown, job.Status)
		require.Empty(t, repo.insertedResults)
	})

	t.Run("stale submitting old model task is finished quietly", func(t *testing.T) {
		repo := newFakeIntelligenceRepo()
		target := IntelligenceProbeTarget{ID: 1, GroupID: 5, Model: "gpt-new"}
		repo.targets = []IntelligenceProbeTarget{target}
		svc := newTestIntelligenceService(repo)
		job := IntelligenceAuditJob{
			ID: 7, TargetID: 1, GroupID: 5, Model: "gpt-old", Status: IntelligenceAuditStatusSubmitting,
			CreatedAt: svc.clock().Add(-10 * time.Minute),
		}
		repo.createdJobs = []*IntelligenceAuditJob{&job}
		require.NoError(t, svc.PollAuditJob(context.Background(), job))
		require.Equal(t, IntelligenceAuditStatusUnknown, job.Status)
		require.Empty(t, repo.insertedResults)
	})
}

func TestIntelligencePollAuditJobDoesNotUpdateBaselineWhenInsertFails(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	target := IntelligenceProbeTarget{ID: 1, GroupID: 5, Model: "claude-opus-4.6"}
	repo.targets = []IntelligenceProbeTarget{target}
	repo.auditIQs[1] = []int{95, 93}
	repo.insertResultErr = errors.New("insert failed")
	svc := newTestIntelligenceService(repo)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"id":"audit-3","status":"done","verdict":{"iq":{"score":80,"complete":true},"fingerprint":{"top_model":"claude-opus-4-6","top_prob":0.99,"confidence_reached":true}},"probes":[{"id":"iq","status":"done"},{"id":"fingerprint","status":"done"}]}`)
	}))
	defer srv.Close()
	svc.chanshui = &chanshuiAuditClient{baseURL: srv.URL, client: srv.Client()}
	job := IntelligenceAuditJob{
		ID: 4, TargetID: 1, GroupID: 5, Model: target.Model, ServiceURL: srv.URL,
		AuditID: "audit-3", Status: IntelligenceAuditStatusRunning, ExpiresAt: svc.clock().Add(time.Hour).Unix(),
	}
	repo.createdJobs = []*IntelligenceAuditJob{&job}
	err := svc.PollAuditJob(context.Background(), job)
	require.Error(t, err)
	require.Empty(t, repo.baselineUpdates)
	require.Empty(t, repo.insertedResults)
}

func TestIntelligencePollAuditJobRollsBackWhenBaselineUpdateFails(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	target := IntelligenceProbeTarget{ID: 1, GroupID: 5, Model: "claude-opus-4.6"}
	repo.targets = []IntelligenceProbeTarget{target}
	repo.auditIQs[1] = []int{95, 93}
	repo.updateBaselineErr = errors.New("baseline update failed")
	svc := newTestIntelligenceService(repo)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"id":"audit-3","status":"done","verdict":{"iq":{"score":80,"complete":true},"fingerprint":{"top_model":"claude-opus-4-6","top_prob":0.99,"confidence_reached":true}},"probes":[{"id":"iq","status":"done"},{"id":"fingerprint","status":"done"}]}`)
	}))
	defer srv.Close()
	svc.chanshui = &chanshuiAuditClient{baseURL: srv.URL, client: srv.Client()}
	job := IntelligenceAuditJob{
		ID: 4, TargetID: 1, GroupID: 5, Model: target.Model, ServiceURL: srv.URL,
		AuditID: "audit-3", Status: IntelligenceAuditStatusRunning, ExpiresAt: svc.clock().Add(time.Hour).Unix(),
	}
	repo.createdJobs = []*IntelligenceAuditJob{&job}
	err := svc.PollAuditJob(context.Background(), job)
	require.Error(t, err)
	require.Empty(t, repo.insertedResults)
	require.Empty(t, repo.baselineUpdates)
}

func TestIntelligenceGetStatusForUserFiltersAndSanitizes(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	base := time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC)
	user := &User{ID: 7, Role: RoleUser, AllowedGroups: []int64{6}}
	userRepo := &fakeIntelligenceUserRepo{users: map[int64]*User{7: user}}
	groupRepo := &fakeIntelligenceGroupRepo{activeGroups: []Group{
		{ID: 5, Name: "public", Platform: PlatformOpenAI, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard},
		{ID: 6, Name: "exclusive", Platform: PlatformOpenAI, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, IsExclusive: true},
		{ID: 7, Name: "sub", Platform: PlatformOpenAI, Status: StatusActive, SubscriptionType: SubscriptionTypeSubscription},
	}}
	subRepo := &fakeIntelligenceUserSubRepo{subs: []UserSubscription{
		{UserID: 7, GroupID: 7, Status: SubscriptionStatusActive, ExpiresAt: base.Add(time.Hour)},
	}}
	svc := NewIntelligenceService(repo, userRepo, &fakeIntelligenceAPIKeyRepo{}, groupRepo, nil, "http://127.0.0.1:1")
	svc.now = func() time.Time { return base }
	svc.SetUserSubscriptionRepo(subRepo)
	svc.gatewayBaseURLOverride = "https://gateway.internal"
	baseline := 90.0
	repo.targets = []IntelligenceProbeTarget{
		{
			ID: 1, GroupID: 5, Model: "m", Enabled: true, AuditSections: []string{"iq"}, AuditProtocol: "auto",
			AuditTimeoutSeconds: 360, BaselineIQScore: &baseline, NextProbeAt: base.Add(time.Hour),
			NextAnimationAt: base.Add(time.Hour), NextAuditAt: base.Add(time.Hour),
		},
		{ID: 2, GroupID: 6, Model: "m", Enabled: true},
		{ID: 3, GroupID: 7, Model: "m", Enabled: true},
		{ID: 4, GroupID: 8, Model: "m", Enabled: true},
	}
	repo.runs[1] = []IntelligenceProbeRun{
		{ID: 1, TargetID: 1, GroupID: 5, Model: "m", Kind: IntelligenceProbeKindReasoning, Outcome: IntelligenceOutcomePass, DurationMs: 1000, CreatedAt: base},
	}
	repo.auditResults[1] = &IntelligenceAuditResult{
		ID: 1, TargetID: 1, GroupID: 5, Model: "m", AuditID: "audit-secret", Status: IntelligenceAuditStatusDone,
		DecisionStatus: IntelligenceDecisionNormal, DecisionReason: "IQ 92，基线 90.0",
		Probes: []IntelligenceAuditProbe{{ID: "iq", Status: "done"}},
	}
	repo.auditJobs[1] = &IntelligenceAuditJob{
		ID: 1, TargetID: 1, GroupID: 5, Model: "m", ServiceURL: "https://chanshui.internal",
		PollURL: "/internal/poll", AuditID: "audit-secret", Status: IntelligenceAuditStatusDone,
	}
	repo.artifacts[9] = &IntelligenceProbeArtifact{ID: 9, TargetID: 1, HTML: "<svg></svg>"}

	status, err := svc.GetStatusForUser(context.Background(), 7)
	require.NoError(t, err)
	require.Len(t, status.Items, 3)
	require.Empty(t, status.ChanshuiBaseURL)
	require.Empty(t, status.GatewayBaseURL)
	require.False(t, status.GatewayConfigured)
	for _, item := range status.Items {
		require.Nil(t, item.Target.AuditSections)
		require.Empty(t, item.Target.AuditProtocol)
		require.Zero(t, item.Target.AuditTimeoutSeconds)
		require.Nil(t, item.Target.BaselineIQScore)
		require.True(t, item.Target.NextProbeAt.IsZero())
		require.True(t, item.Target.NextAnimationAt.IsZero())
		require.True(t, item.Target.NextAuditAt.IsZero())
		require.NotNil(t, item.Audit)
		require.Nil(t, item.Audit.BaselineIQScore)
		if item.Audit.Latest != nil {
			require.Empty(t, item.Audit.Latest.AuditID)
			require.NotContains(t, item.Audit.Latest.DecisionReason, "90")
			require.Empty(t, item.Audit.Latest.Probes)
			require.Empty(t, item.Audit.Latest.ErrorMessage)
		}
		if item.Audit.Job != nil {
			require.Zero(t, item.Audit.Job.ID)
			require.Empty(t, item.Audit.Job.ServiceURL)
			require.Empty(t, item.Audit.Job.PollURL)
			require.Empty(t, item.Audit.Job.AuditID)
			require.Empty(t, item.Audit.Job.ErrorMessage)
			require.Zero(t, item.Audit.Job.ExpiresAt)
		}
	}
	first := status.Items[0]
	require.Equal(t, int64(5), first.Target.GroupID)
	require.NotNil(t, first.Audit.Job)
	require.Zero(t, first.Audit.Job.ID)
	require.Empty(t, first.Audit.Job.ServiceURL)
	require.Empty(t, first.Audit.Latest.AuditID)
	require.NotContains(t, first.Audit.Latest.DecisionReason, "90")

	// Accessible target runs/artifact work; inaccessible group is hidden.
	details, err := svc.ListTargetRunsForUser(context.Background(), 7, 1, "reasoning", 10)
	require.NoError(t, err)
	require.Len(t, details, 1)
	_, err = svc.ListTargetRunsForUser(context.Background(), 7, 4, "reasoning", 10)
	require.ErrorIs(t, err, ErrIntelligenceTargetNotFound)
	_, err = svc.GetArtifactForUser(context.Background(), 7, 9)
	require.NoError(t, err)
	repo.artifacts[10] = &IntelligenceProbeArtifact{ID: 10, TargetID: 4, HTML: "<svg></svg>"}
	_, err = svc.GetArtifactForUser(context.Background(), 7, 10)
	require.ErrorIs(t, err, ErrIntelligenceArtifactNotFound)

	// Expired subscription hides the subscription group.
	subRepo.subs[0].ExpiresAt = base.Add(-time.Hour)
	status, err = svc.GetStatusForUser(context.Background(), 7)
	require.NoError(t, err)
	require.Len(t, status.Items, 2)

	// Admin path still returns full metadata.
	adminUser := &User{ID: 8, Role: RoleAdmin}
	userRepo.users[8] = adminUser
	adminStatus, err := svc.GetStatusForUser(context.Background(), 8)
	require.NoError(t, err)
	require.Len(t, adminStatus.Items, 4)
	require.Equal(t, "https://gateway.internal", adminStatus.GatewayBaseURL)
	require.Equal(t, []string{"iq"}, adminStatus.Items[0].Target.AuditSections)
}

func TestIntelligenceGetArtifactForUserHidesOldModelArtifact(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	user := &User{ID: 7, Role: RoleUser}
	userRepo := &fakeIntelligenceUserRepo{users: map[int64]*User{7: user}}
	groupRepo := &fakeIntelligenceGroupRepo{activeGroups: []Group{
		{ID: 5, Name: "public", Platform: PlatformOpenAI, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard},
	}}
	svc := NewIntelligenceService(repo, userRepo, &fakeIntelligenceAPIKeyRepo{}, groupRepo, nil, "http://127.0.0.1:1")
	repo.targets = []IntelligenceProbeTarget{{ID: 1, GroupID: 5, Model: "m-new"}}
	repo.artifacts[9] = &IntelligenceProbeArtifact{ID: 9, TargetID: 1, Model: "m-new", HTML: "<svg></svg>"}
	repo.artifacts[10] = &IntelligenceProbeArtifact{ID: 10, TargetID: 1, Model: "m-old", HTML: "<svg></svg>"}

	_, err := svc.GetArtifactForUser(context.Background(), 7, 9)
	require.NoError(t, err)
	_, err = svc.GetArtifactForUser(context.Background(), 7, 10)
	require.ErrorIs(t, err, ErrIntelligenceArtifactNotFound)
}

func TestIntelligenceGetStatusReturnsRepositoryError(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	repo.targets = []IntelligenceProbeTarget{{ID: 1, GroupID: 5, Model: "m"}}
	repo.statusErr = errors.New("db down")
	svc := newTestIntelligenceService(repo)
	_, err := svc.GetStatus(context.Background())
	require.Error(t, err)
}

type blockingIntelligenceRepo struct {
	*fakeIntelligenceRepo
	started  chan struct{}
	canceled chan struct{}
}

func (r *blockingIntelligenceRepo) ListActiveIntelligenceAuditJobs(ctx context.Context) ([]IntelligenceAuditJob, error) {
	close(r.started)
	<-ctx.Done()
	close(r.canceled)
	return nil, ctx.Err()
}

func TestIntelligenceRunnerStopCancelsInFlightCycle(t *testing.T) {
	repo := &blockingIntelligenceRepo{
		fakeIntelligenceRepo: newFakeIntelligenceRepo(),
		started:              make(chan struct{}),
		canceled:             make(chan struct{}),
	}
	svc := NewIntelligenceService(repo, &fakeIntelligenceUserRepo{}, &fakeIntelligenceAPIKeyRepo{}, &fakeIntelligenceGroupRepo{}, nil, "http://127.0.0.1:1")
	runner := NewIntelligenceRunnerService(svc)
	runner.Start()
	select {
	case <-repo.started:
	case <-time.After(2 * time.Second):
		t.Fatal("runner cycle did not start")
	}
	stopped := make(chan struct{})
	go func() {
		runner.Stop()
		close(stopped)
	}()
	select {
	case <-repo.canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight runner cycle context was not canceled")
	}
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("runner stop did not finish")
	}
}

func TestIntelligenceProbeTargetMarshalOmitsZeroNextSchedule(t *testing.T) {
	data, err := json.Marshal(IntelligenceProbeTarget{ID: 1, Model: "m"})
	require.NoError(t, err)
	require.NotContains(t, string(data), "next_probe_at")
	require.NotContains(t, string(data), "next_animation_at")
	require.NotContains(t, string(data), "next_audit_at")
	require.Contains(t, string(data), `"id":1`)

	now := time.Now().UTC()
	data, err = json.Marshal(IntelligenceProbeTarget{ID: 1, NextProbeAt: now, NextAnimationAt: now, NextAuditAt: now})
	require.NoError(t, err)
	require.Contains(t, string(data), "next_probe_at")
	require.Contains(t, string(data), "next_animation_at")
	require.Contains(t, string(data), "next_audit_at")
}

type intelligenceSettingRepoStub struct {
	values map[string]string
}

func (r *intelligenceSettingRepoStub) Get(context.Context, string) (*Setting, error) {
	return nil, errors.New("unused")
}

func (r *intelligenceSettingRepoStub) GetValue(_ context.Context, key string) (string, error) {
	if value, ok := r.values[key]; ok {
		return value, nil
	}
	return "", errors.New("not found")
}

func (r *intelligenceSettingRepoStub) Set(_ context.Context, key, value string) error {
	r.values[key] = value
	return nil
}

func (r *intelligenceSettingRepoStub) GetMultiple(context.Context, []string) (map[string]string, error) {
	return r.values, nil
}

func (r *intelligenceSettingRepoStub) SetMultiple(_ context.Context, values map[string]string) error {
	for key, value := range values {
		r.values[key] = value
	}
	return nil
}

func (r *intelligenceSettingRepoStub) GetAll(context.Context) (map[string]string, error) {
	return r.values, nil
}

func (r *intelligenceSettingRepoStub) Delete(_ context.Context, key string) error {
	delete(r.values, key)
	return nil
}

func TestIntelligenceAuditBaseURLSettingIsSeparateFromSiteURL(t *testing.T) {
	settingRepo := &intelligenceSettingRepoStub{values: map[string]string{
		SettingKeyFrontendURL: "https://site.example/",
	}}
	settingSvc := NewSettingService(settingRepo, &config.Config{})
	svc := NewIntelligenceService(newFakeIntelligenceRepo(), &fakeIntelligenceUserRepo{}, &fakeIntelligenceAPIKeyRepo{}, &fakeIntelligenceGroupRepo{}, settingSvc, "http://127.0.0.1:1")
	svc.SetAllowedAuditOrigins([]string{"https://audit.example"})

	settings := svc.GetSettings(context.Background())
	require.Empty(t, settings.AuditBaseURL)
	require.Equal(t, "https://site.example", settings.EffectiveAuditBaseURL)
	require.Equal(t, "https://site.example", settings.SiteURL)

	updated, err := svc.UpdateSettings(context.Background(), "https://audit.example/")
	require.NoError(t, err)
	require.Equal(t, "https://audit.example", updated.AuditBaseURL)
	require.Equal(t, "https://audit.example", updated.EffectiveAuditBaseURL)
	require.Equal(t, "https://site.example", updated.SiteURL)
	require.Equal(t, "https://site.example/", settingSvc.GetFrontendURL(context.Background()), "password reset site URL must stay unchanged")

	_, err = svc.UpdateSettings(context.Background(), "not-a-url")
	require.Error(t, err)
	_, err = svc.UpdateSettings(context.Background(), "https://evil.example")
	require.Error(t, err)
	_, err = svc.UpdateSettings(context.Background(), "http://audit.example")
	require.Error(t, err)

	updated, err = svc.UpdateSettings(context.Background(), "")
	require.NoError(t, err)
	require.Empty(t, updated.AuditBaseURL)
	require.Equal(t, "https://site.example", updated.EffectiveAuditBaseURL)
}

func TestIntelligenceSubmitAuditUsesDedicatedAuditBaseURL(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	repo.probeKeys[5] = "sk-intel-existing"
	repo.probeKeyExpiries[5] = time.Now().Add(24 * time.Hour)
	settingRepo := &intelligenceSettingRepoStub{values: map[string]string{
		SettingKeyFrontendURL:              "https://site.example/",
		SettingKeyIntelligenceAuditBaseURL: "https://audit.example",
	}}
	settingSvc := NewSettingService(settingRepo, &config.Config{})
	svc := NewIntelligenceService(repo, &fakeIntelligenceUserRepo{}, &fakeIntelligenceAPIKeyRepo{}, &fakeIntelligenceGroupRepo{group: &Group{ID: 5, Name: "Codex", Platform: PlatformOpenAI, Status: StatusActive}}, settingSvc, "http://127.0.0.1:1")
	svc.SetAllowedAuditOrigins([]string{"https://audit.example"})
	var received map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, json.NewDecoder(r.Body).Decode(&received))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = fmt.Fprint(w, `{"id":"audit-base","poll_url":"/api/v1/audits/audit-base","status":"queued","expires_at":1999999999}`)
	}))
	defer srv.Close()
	svc.chanshui = &chanshuiAuditClient{baseURL: srv.URL, client: srv.Client()}
	target := IntelligenceProbeTarget{
		ID: 1, GroupID: 5, GroupPlatform: PlatformOpenAI, Model: "gpt-6.3-astra",
		AuditSections: []string{"iq"}, AuditProtocol: "chat", AuditTimeoutSeconds: 360, AuditIntervalSeconds: 86400,
	}
	repo.targets = []IntelligenceProbeTarget{target}
	_, _, err := svc.SubmitAudit(context.Background(), target)
	require.NoError(t, err)
	require.Equal(t, "https://audit.example", received["base_url"])
}

func (r *fakeIntelligenceRepo) MarkIntelligenceAnimationRun(ctx context.Context, targetID int64, runAt, nextAt time.Time, retryPending bool) error {
	r.markedAnimationNext = append(r.markedAnimationNext, nextAt)
	r.markedAnimationRetry = append(r.markedAnimationRetry, retryPending)
	// 模拟生产行为：把短退避标记持久化到目标行，后续 RunAnimationProbe 可见。
	for i := range r.targets {
		if r.targets[i].ID == targetID {
			r.targets[i].AnimationRetryPending = retryPending
			break
		}
	}
	return nil
}

func (r *fakeIntelligenceRepo) InsertIntelligenceProbeRun(ctx context.Context, run *IntelligenceProbeRun) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := int64(1000 + len(r.runs[run.TargetID]) + 1)
	run.ID = id
	run.CreatedAt = time.Now()
	r.runs[run.TargetID] = append([]IntelligenceProbeRun{*run}, r.runs[run.TargetID]...)
	return id, nil
}

func (r *fakeIntelligenceRepo) CreateIntelligenceDetection(ctx context.Context, detection *IntelligenceDetection) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if detection == nil {
		return 0, errors.New("detection is required")
	}
	r.nextID++
	id := r.nextID
	detection.ID = id
	stored := *detection
	r.detections[id] = &stored
	r.detectionOrder = append(r.detectionOrder, id)
	return id, nil
}

func (r *fakeIntelligenceRepo) FinishIntelligenceDetection(ctx context.Context, id int64, correct, wrong, errs int, durationMs int64, completedAt time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	det, ok := r.detections[id]
	if !ok {
		return errors.New("detection not found")
	}
	det.CorrectCount = correct
	det.WrongCount = wrong
	det.ErrorCount = errs
	det.DurationMs = durationMs
	det.CompletedAt = &completedAt
	return nil
}

func (r *fakeIntelligenceRepo) ListRecentIntelligenceDetections(ctx context.Context, targetIDs []int64, kind string, limitPerTarget int) (map[int64][]IntelligenceDetection, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[int64][]IntelligenceDetection{}
	// 模拟真实仓储的新旧优先顺序：倒序遍历创建序。
	for i := len(r.detectionOrder) - 1; i >= 0; i-- {
		id := r.detectionOrder[i]
		det := r.detections[id]
		if det == nil || det.Kind != kind || det.CompletedAt == nil {
			continue
		}
		if len(out[det.TargetID]) >= limitPerTarget {
			continue
		}
		out[det.TargetID] = append(out[det.TargetID], *det)
	}
	return out, nil
}

func (r *fakeIntelligenceRepo) ListTargetDetections(ctx context.Context, targetID int64, kind string, limit int) ([]IntelligenceDetection, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]IntelligenceDetection, 0)
	for i := len(r.detectionOrder) - 1; i >= 0 && len(out) < limit; i-- {
		det := r.detections[r.detectionOrder[i]]
		if det == nil || det.TargetID != targetID || det.Kind != kind || det.CompletedAt == nil {
			continue
		}
		out = append(out, *det)
	}
	return out, nil
}

func (r *fakeIntelligenceRepo) ListIntelligenceProbeRunsByDetection(ctx context.Context, detectionID int64, limit int) ([]IntelligenceProbeRun, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]IntelligenceProbeRun, 0)
	for _, runs := range r.runs {
		for _, run := range runs {
			if run.DetectionID == detectionID {
				out = append(out, run)
				if limit > 0 && len(out) >= limit {
					return out, nil
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (r *fakeIntelligenceRepo) InsertIntelligenceProbeArtifact(ctx context.Context, artifact *IntelligenceProbeArtifact) error {
	artifact.ID = int64(len(r.artifacts) + 1)
	artifact.CreatedAt = time.Now()
	copy := *artifact
	r.artifacts[artifact.ID] = &copy
	return nil
}

func TestIntelligenceRunAnimationProbeRejectsStaticSVG(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	repo.probeKeys[5] = "sk-intel-existing"
	repo.probeKeyExpiries[5] = time.Now().Add(24 * time.Hour)
	svc := newTestIntelligenceService(repo)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"<svg xmlns=\"http://www.w3.org/2000/svg\"><circle cx=\"10\" cy=\"10\" r=\"5\"/></svg>"}}]}`)
	}))
	defer srv.Close()
	svc.probeClient = NewIntelligenceProbeHTTPClient(srv.URL)
	target := IntelligenceProbeTarget{
		ID: 1, GroupID: 5, GroupPlatform: PlatformOpenAI, Model: "gpt-6.3-astra",
		AnimationIntervalSeconds: 3600,
	}
	svc.RunAnimationProbe(context.Background(), target)
	require.Len(t, repo.runs[1], 1)
	require.Equal(t, IntelligenceOutcomeError, repo.runs[1][0].Outcome)
	require.Equal(t, "invalid_artifact", repo.runs[1][0].ErrorKind)
	require.Contains(t, repo.runs[1][0].ErrorMessage, "静态")
	require.Empty(t, repo.artifacts)
}

func TestIntelligenceAuditBaseURLValidationAndNormalization(t *testing.T) {
	settingRepo := &intelligenceSettingRepoStub{values: map[string]string{
		SettingKeyFrontendURL: "https://site.example/",
	}}
	settingSvc := NewSettingService(settingRepo, &config.Config{})
	svc := NewIntelligenceService(newFakeIntelligenceRepo(), &fakeIntelligenceUserRepo{}, &fakeIntelligenceAPIKeyRepo{}, &fakeIntelligenceGroupRepo{}, settingSvc, "http://127.0.0.1:1")
	svc.SetAllowedAuditOrigins([]string{"https://audit.example:443", "http://localhost:8080"})
	ctx := context.Background()

	updated, err := svc.UpdateSettings(ctx, "https://audit.example/")
	require.NoError(t, err)
	require.Equal(t, "https://audit.example", updated.AuditBaseURL)

	for _, bad := range []string{
		"https://user:pass@audit.example",
		"https://audit.example/?q=1",
		"https://audit.example/#frag",
		"http://audit.example",
		"http://10.0.0.1",
		"https://100.64.0.1",
		"https://198.51.100.1",
		"https://203.0.113.1",
		"https://192.0.2.1",
		"https://[2001:db8::1]",
		"https://evil.example",
	} {
		_, err := svc.UpdateSettings(ctx, bad)
		require.Error(t, err, bad)
	}

	updated, err = svc.UpdateSettings(ctx, "http://localhost:8080/audit")
	require.NoError(t, err)
	require.Equal(t, "http://localhost:8080/audit", updated.AuditBaseURL)

	updated, err = svc.UpdateSettings(ctx, "https://site.example./path")
	require.NoError(t, err)
	require.Equal(t, "https://site.example./path", updated.AuditBaseURL)
}

func TestIntelligenceGatewayBaseURLFallsBackWhenStoredValueInvalid(t *testing.T) {
	settingRepo := &intelligenceSettingRepoStub{values: map[string]string{
		SettingKeyFrontendURL:              "https://site.example/",
		SettingKeyIntelligenceAuditBaseURL: "https://evil.example",
	}}
	settingSvc := NewSettingService(settingRepo, &config.Config{})
	svc := NewIntelligenceService(newFakeIntelligenceRepo(), &fakeIntelligenceUserRepo{}, &fakeIntelligenceAPIKeyRepo{}, &fakeIntelligenceGroupRepo{}, settingSvc, "http://127.0.0.1:1")
	require.Equal(t, "https://site.example", svc.gatewayBaseURL(context.Background()))
}

func (r *fakeIntelligenceRepo) MarkIntelligenceProbeRun(ctx context.Context, targetID int64, runAt, nextAt time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.markedProbeRuns == nil {
		r.markedProbeRuns = map[int64]int{}
	}
	r.markedProbeRuns[targetID]++
	return nil
}

func TestIntelligenceRunLightProbeUsesChanshuiQuestion(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	repo.probeKeys[5] = "sk-intel-existing"
	repo.probeKeyExpiries[5] = time.Now().Add(24 * time.Hour)
	svc := newTestIntelligenceService(repo)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"思考完成\n最终答案: definitely-wrong"}}]}`)
	}))
	defer srv.Close()
	svc.probeClient = NewIntelligenceProbeHTTPClient(srv.URL)
	target := IntelligenceProbeTarget{
		ID: 1, GroupID: 5, GroupPlatform: PlatformOpenAI, Model: "gpt-6.3-astra", IntervalSeconds: 600,
	}
	svc.RunLightProbe(context.Background(), target)
	// One detection = the full question batch, every row linked back to it.
	require.Len(t, repo.runs[1], IntelligenceDetectionQuestionCount)
	require.Len(t, repo.detectionOrder, 1)
	det := repo.detections[repo.detectionOrder[0]]
	require.NotNil(t, det.CompletedAt)
	require.Equal(t, IntelligenceDetectionQuestionCount, det.QuestionCount)
	require.Equal(t, det.CorrectCount+det.WrongCount+det.ErrorCount, det.QuestionCount)
	for _, run := range repo.runs[1] {
		require.Equal(t, det.ID, run.DetectionID)
		require.NotEmpty(t, run.QuestionPrompt)
		require.NotEmpty(t, run.ExpectedAnswer)
	}
	// The stubbed upstream always answers wrongly, so every row is 'wrong'.
	for _, run := range repo.runs[1] {
		require.Equal(t, IntelligenceOutcomeWrong, run.Outcome, "kind=%s message=%s raw=%s", run.ErrorKind, run.ErrorMessage, run.RawResponse)
		require.Contains(t, run.QuestionID, fmt.Sprintf("%d:", det.ID))
		require.Contains(t, run.QuestionPrompt, "[")
		require.NotEmpty(t, run.ExpectedAnswer)
	}
	require.Zero(t, det.CorrectCount)
	require.Equal(t, IntelligenceDetectionQuestionCount, det.WrongCount)
}
