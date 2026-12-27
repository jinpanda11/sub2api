//go:build unit

package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type fakeModelDiagnoser struct {
	diag ModelAvailabilityDiagnosis
}

func (f *fakeModelDiagnoser) DiagnoseModelAvailabilityForPlatform(_ context.Context, _ *int64, _ string, _ string) ModelAvailabilityDiagnosis {
	return f.diag
}

func newPrecheckService(repo *fakeIntelligenceRepo, group *Group) *IntelligenceService {
	svc := NewIntelligenceService(repo, &fakeIntelligenceUserRepo{}, &fakeIntelligenceAPIKeyRepo{},
		&fakeIntelligenceGroupRepo{group: group}, nil, "http://127.0.0.1:1")
	svc.now = func() time.Time { return time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC) }
	return svc
}

func precheckGroup() *Group {
	return &Group{ID: 5, Name: "Codex", Platform: PlatformOpenAI, Status: StatusActive}
}

// TestCreateTargetPrecheckRejections covers allowlist / protocol / account-model
// support checks added for the "all audit probes error with upstream 404" issue.
func TestCreateTargetPrecheckRejections(t *testing.T) {
	ctx := context.Background()

	t.Run("allowlist miss rejected", func(t *testing.T) {
		repo := newFakeIntelligenceRepo()
		group := precheckGroup()
		group.ModelAllowlist = GroupModelAllowlist{Enabled: true, Models: []string{"allowed-model"}}
		svc := newPrecheckService(repo, group)
		_, err := svc.CreateTarget(ctx, IntelligenceProbeTargetInput{GroupID: 5, Model: "gpt-x"})
		require.Error(t, err)
		require.Contains(t, err.Error(), "白名单")
		require.Empty(t, repo.targets)
	})

	t.Run("protocol mismatch rejected", func(t *testing.T) {
		repo := newFakeIntelligenceRepo()
		svc := newPrecheckService(repo, precheckGroup())
		anthropic := "anthropic"
		_, err := svc.CreateTarget(ctx, IntelligenceProbeTargetInput{GroupID: 5, Model: "gpt-x", AuditProtocol: &anthropic})
		require.Error(t, err)
		require.Contains(t, err.Error(), "协议")
	})

	t.Run("account model unsupported rejected", func(t *testing.T) {
		repo := newFakeIntelligenceRepo()
		svc := newPrecheckService(repo, precheckGroup())
		svc.SetModelAvailabilityDiagnoser(&fakeModelDiagnoser{diag: ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: false}})
		_, err := svc.CreateTarget(ctx, IntelligenceProbeTargetInput{GroupID: 5, Model: "gpt-x"})
		require.Error(t, err)
		require.Contains(t, err.Error(), "model_mapping")
	})

	t.Run("no accounts in pool only logs on create", func(t *testing.T) {
		repo := newFakeIntelligenceRepo()
		svc := newPrecheckService(repo, precheckGroup())
		svc.SetModelAvailabilityDiagnoser(&fakeModelDiagnoser{diag: ModelAvailabilityDiagnosis{HasAccountsInPool: false, HasModelSupport: false}})
		created, err := svc.CreateTarget(ctx, IntelligenceProbeTargetInput{GroupID: 5, Model: "gpt-x"})
		require.NoError(t, err)
		require.Equal(t, "gpt-x", created.Model)
	})

	t.Run("valid target passes", func(t *testing.T) {
		repo := newFakeIntelligenceRepo()
		svc := newPrecheckService(repo, precheckGroup())
		svc.SetModelAvailabilityDiagnoser(&fakeModelDiagnoser{diag: ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}})
		created, err := svc.CreateTarget(ctx, IntelligenceProbeTargetInput{GroupID: 5, Model: "gpt-x"})
		require.NoError(t, err)
		require.Equal(t, int64(5), created.GroupID)
		require.Len(t, repo.targets, 1)
	})
}

// TestUpdateTargetRefreshesGroupPlatformAndPrechecks verifies UpdateTarget
// reloads the group (refreshing stale GroupName/GroupPlatform) and applies the
// same prechecks as CreateTarget.
func TestUpdateTargetRefreshesGroupPlatformAndPrechecks(t *testing.T) {
	ctx := context.Background()
	repo := newFakeIntelligenceRepo()
	repo.targets = []IntelligenceProbeTarget{{
		ID: 1, GroupID: 5, GroupName: "stale", GroupPlatform: "anthropic",
		Model: "gpt-x", Enabled: true, AnimationEnabled: true, AnimationIntervalSeconds: 3600,
		AuditEnabled: true, AuditIntervalSeconds: 86400, AuditSections: []string{"iq"},
		AuditProtocol: "auto", AuditTimeoutSeconds: 360, IntervalSeconds: 600,
	}}
	group := precheckGroup() // platform openai, allowlist off
	svc := newPrecheckService(repo, group)

	updated, err := svc.UpdateTarget(ctx, 1, IntelligenceProbeTargetInput{})
	require.NoError(t, err)
	require.Equal(t, PlatformOpenAI, updated.GroupPlatform, "stale platform must be refreshed from the group")
	require.Equal(t, group.Name, updated.GroupName)

	// Now enable an allowlist that excludes the model: update must be rejected.
	group.ModelAllowlist = GroupModelAllowlist{Enabled: true, Models: []string{"other-model"}}
	_, err = svc.UpdateTarget(ctx, 1, IntelligenceProbeTargetInput{Model: "gpt-x"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "白名单")
}

// TestSubmitAuditPrecheckFailuresDoNotCallChanshui ensures a failing precheck
// records a readable audit error without submitting to chanshui, while a
// passing precheck submits normally.
func TestSubmitAuditPrecheckFailuresDoNotCallChanshui(t *testing.T) {
	ctx := context.Background()
	newTarget := func() IntelligenceProbeTarget {
		return IntelligenceProbeTarget{
			ID: 1, GroupID: 5, GroupPlatform: PlatformOpenAI, Model: "gpt-x",
			AuditSections: []string{"iq"}, AuditProtocol: "chat", AuditTimeoutSeconds: 360, AuditIntervalSeconds: 86400,
		}
	}

	runCase := func(t *testing.T, name string, group *Group, diagnoser ModelAvailabilityDiagnoser, wantSubmits int, wantMessageContains string) {
		t.Run(name, func(t *testing.T) {
			repo := newFakeIntelligenceRepo()
			repo.probeKeys[5] = "sk-intel-existing"
			repo.probeKeyExpiries[5] = time.Now().Add(24 * time.Hour)
			svc := newPrecheckService(repo, group)
			if diagnoser != nil {
				svc.SetModelAvailabilityDiagnoser(diagnoser)
			}
			svc.gatewayBaseURLOverride = "https://sub2api.example"
			var submits int
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				submits++
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusAccepted)
				_, _ = fmt.Fprint(w, `{"id":"audit-x","poll_url":"/api/v1/audits/audit-x","status":"queued","expires_at":1999999999}`)
			}))
			defer srv.Close()
			svc.chanshui = &chanshuiAuditClient{baseURL: srv.URL, client: srv.Client()}
			target := newTarget()
			repo.targets = []IntelligenceProbeTarget{target}

			job, _, err := svc.SubmitAudit(ctx, target)
			require.NoError(t, err)
			require.NotNil(t, job)
			require.Equal(t, wantSubmits, submits, "chanshui submissions")
			if wantMessageContains == "" {
				require.Empty(t, repo.insertedResults, "successful submission must not record an error result")
				require.Equal(t, IntelligenceAuditStatusQueued, job.Status)
				return
			}
			require.Equal(t, IntelligenceAuditStatusError, job.Status)
			require.Len(t, repo.insertedResults, 1)
			require.Contains(t, repo.insertedResults[0].ErrorMessage, wantMessageContains)
			require.Nil(t, repo.insertedResults[0].IQScore)
		})
	}

	runCase(t, "allowlist miss", &Group{ID: 5, Name: "Codex", Platform: PlatformOpenAI, Status: StatusActive,
		ModelAllowlist: GroupModelAllowlist{Enabled: true, Models: []string{"other"}}}, nil, 0, "白名单")
	runCase(t, "group disabled", &Group{ID: 5, Name: "Codex", Platform: PlatformOpenAI, Status: "disabled"}, nil, 0, "分组不存在或已停用")
	runCase(t, "no accounts in pool", precheckGroup(),
		&fakeModelDiagnoser{diag: ModelAvailabilityDiagnosis{HasAccountsInPool: false}}, 0, "没有可用账号")
	runCase(t, "model unsupported by accounts", precheckGroup(),
		&fakeModelDiagnoser{diag: ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: false}}, 0, "model_mapping")
	runCase(t, "precheck passes submits", precheckGroup(),
		&fakeModelDiagnoser{diag: ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}}, 1, "")
}

// TestEnsureProbeAPIKeyHonorsAuditMargin locks the minRemaining plumbing used
// by SubmitAudit (audit timeout + margin): a key expiring inside that window is
// rotated even though it is still active.
func TestEnsureProbeAPIKeyHonorsAuditMargin(t *testing.T) {
	ctx := context.Background()
	repo := newFakeIntelligenceRepo()
	svc := newTestIntelligenceService(repo)

	repo.probeKeys[5] = "sk-intel-old"
	repo.probeKeyExpiries[5] = svc.clock().Add(20 * time.Minute)
	key, err := svc.EnsureProbeAPIKey(ctx, 5, 21*time.Minute)
	require.NoError(t, err)
	require.NotEqual(t, "sk-intel-old", key, "key expiring inside the required window must be rotated")
	require.Regexp(t, `^sk-intel-[0-9a-f]{48}$`, key)

	repo.probeKeys[5] = "sk-intel-ok"
	repo.probeKeyExpiries[5] = svc.clock().Add(25 * time.Minute)
	key, err = svc.EnsureProbeAPIKey(ctx, 5, 21*time.Minute)
	require.NoError(t, err)
	require.Equal(t, "sk-intel-ok", key, "key with sufficient remaining lifetime must be reused")
}
