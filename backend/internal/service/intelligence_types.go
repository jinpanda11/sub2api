package service

import (
	"context"
	"encoding/json"
	"time"
)

const (
	// IntelligenceProbeUserEmail is the reserved internal user that owns
	// intelligence probe API keys. It is hidden from the admin user list.
	IntelligenceProbeUserEmail = "intelligence-probe@sub2api.invalid"
	// IntelligenceProbeUsername is the reserved username for the probe user.
	IntelligenceProbeUsername = "__intelligence_probe__"
	// IntelligenceProbeUserMarker is written to the probe user's Notes field so
	// only the deliberately-created system account can be recognized as probe
	// owner. Registration cannot set Notes.
	IntelligenceProbeUserMarker = "intelligence-probe-system"
	// IntelligenceProbeKeyPrefix prefixes every internal probe API key.
	IntelligenceProbeKeyPrefix = "sk-intel-"
	// IntelligenceProbeKeyNamePrefix prefixes internal probe API key names.
	IntelligenceProbeKeyNamePrefix = "__intelligence_probe__:"

	IntelligenceDefaultIntervalSeconds          = 600
	IntelligenceMinIntervalSeconds              = 60
	IntelligenceMaxIntervalSeconds              = 86400
	IntelligenceDefaultAnimationIntervalSeconds = 3600
	IntelligenceMinAnimationIntervalSeconds     = 300
	IntelligenceMaxAnimationIntervalSeconds     = 604800
	IntelligenceDefaultAuditIntervalSeconds     = 86400
	IntelligenceMinAuditIntervalSeconds         = 300
	IntelligenceMaxAuditIntervalSeconds         = 2592000
	IntelligenceDefaultAuditTimeoutSeconds      = 360
	IntelligenceMinAuditTimeoutSeconds          = 10
	IntelligenceMaxAuditTimeoutSeconds          = 600

	IntelligenceRecentWindow = 50
	// IntelligenceDetectionQuestionCount 是一次推理检测的题数（一次检测做 50 道题）。
	IntelligenceDetectionQuestionCount = 50
	IntelligenceDayWindow              = 24 * time.Hour
	IntelligenceMinObserveRuns         = 10
	IntelligenceConsecutiveFailures    = 5
	IntelligenceStableRate             = 0.98
	IntelligenceFluctuatingRate        = 0.90
	IntelligenceSlowProbeMs            = 30000
	IntelligenceBaselineSamples        = 3
	IntelligenceBaselineDropPoints     = 10.0
	IntelligenceBaselineDropRatio      = 0.85

	IntelligenceProbeKindReasoning = "reasoning"
	IntelligenceProbeKindAnimation = "animation"

	IntelligenceOutcomePass  = "pass"
	IntelligenceOutcomeWrong = "wrong"
	IntelligenceOutcomeError = "error"

	IntelligenceStateObserving    = "observing"
	IntelligenceStateStable       = "stable"
	IntelligenceStateFluctuating  = "fluctuating"
	IntelligenceStateRisky        = "risky"
	IntelligenceStateRequestError = "request_error"

	IntelligenceAuditStatusSubmitting = "submitting"
	IntelligenceAuditStatusQueued     = "queued"
	IntelligenceAuditStatusRunning    = "running"
	IntelligenceAuditStatusDone       = "done"
	IntelligenceAuditStatusPartial    = "partial"
	IntelligenceAuditStatusUnknown    = "unknown"
	IntelligenceAuditStatusError      = "error"

	IntelligenceFingerprintUnknown      = "unknown"
	IntelligenceFingerprintMatch        = "match"
	IntelligenceFingerprintMismatch     = "mismatch"
	IntelligenceFingerprintInconclusive = "inconclusive"

	IntelligenceDecisionNormal     = "normal"
	IntelligenceDecisionObserving  = "observing"
	IntelligenceDecisionDegraded   = "degraded"
	IntelligenceDecisionWatered    = "watered"
	IntelligenceDecisionIncomplete = "incomplete"
	IntelligenceDecisionError      = "error"

	IntelligenceDefaultChanshuiBaseURL = "https://chanshui.cc"
	IntelligenceChanshuiBaseURLEnv     = "INTELLIGENCE_CHANSHUI_URL"
	IntelligenceDefaultAuditSections   = "iq,fingerprint"
)

// IntelligenceProbeTarget is one configured (group, model) probe target.
type IntelligenceProbeTarget struct {
	ID                       int64      `json:"id"`
	GroupID                  int64      `json:"group_id"`
	GroupName                string     `json:"group_name"`
	GroupPlatform            string     `json:"group_platform"`
	Model                    string     `json:"model"`
	Enabled                  bool       `json:"enabled"`
	IntervalSeconds          int        `json:"interval_seconds"`
	AnimationEnabled         bool       `json:"animation_enabled"`
	AnimationIntervalSeconds int        `json:"animation_interval_seconds"`
	AuditEnabled             bool       `json:"audit_enabled"`
	AuditIntervalSeconds     int        `json:"audit_interval_seconds"`
	AuditSections            []string   `json:"audit_sections"`
	AuditProtocol            string     `json:"audit_protocol"`
	AuditTimeoutSeconds      int        `json:"audit_timeout_seconds"`
	BaselineIQScore          *float64   `json:"baseline_iq_score"`
	LastProbeAt              *time.Time `json:"last_probe_at"`
	NextProbeAt              time.Time  `json:"next_probe_at"`
	LastAnimationAt          *time.Time `json:"last_animation_at"`
	NextAnimationAt          time.Time  `json:"next_animation_at"`
	// AnimationRetryPending 标记下一次动画探测是一次短退避重试（上一次 timeout 后
	// 安排的 90s 重试）。持久化在目标行上，重启后语义不丢；执行完成后清零。
	AnimationRetryPending bool       `json:"-"`
	LastAuditAt           *time.Time `json:"last_audit_at"`
	NextAuditAt           time.Time  `json:"next_audit_at"`
	CreatedAt             time.Time  `json:"created_at"`
	UpdatedAt             time.Time  `json:"updated_at"`
}

// MarshalJSON omits zero schedule timestamps (used when the status response is
// sanitized for read-only users) while keeping the normal admin payload intact.
func (t IntelligenceProbeTarget) MarshalJSON() ([]byte, error) {
	type alias IntelligenceProbeTarget
	if t.NextProbeAt.IsZero() && t.NextAnimationAt.IsZero() && t.NextAuditAt.IsZero() {
		return json.Marshal(struct {
			alias
			NextProbeAt     *time.Time `json:"next_probe_at,omitempty"`
			NextAnimationAt *time.Time `json:"next_animation_at,omitempty"`
			NextAuditAt     *time.Time `json:"next_audit_at,omitempty"`
		}{alias: alias(t)})
	}
	return json.Marshal(alias(t))
}

// IntelligenceProbeTargetInput carries admin CRUD input.
type IntelligenceProbeTargetInput struct {
	GroupID                  int64     `json:"group_id"`
	Model                    string    `json:"model"`
	Enabled                  *bool     `json:"enabled"`
	IntervalSeconds          *int      `json:"interval_seconds"`
	AnimationEnabled         *bool     `json:"animation_enabled"`
	AnimationIntervalSeconds *int      `json:"animation_interval_seconds"`
	AuditEnabled             *bool     `json:"audit_enabled"`
	AuditIntervalSeconds     *int      `json:"audit_interval_seconds"`
	AuditSections            *[]string `json:"audit_sections"`
	AuditProtocol            *string   `json:"audit_protocol"`
	AuditTimeoutSeconds      *int      `json:"audit_timeout_seconds"`
	BaselineIQScore          *float64  `json:"baseline_iq_score"`
	ClearBaseline            bool      `json:"clear_baseline"`
}

// IntelligenceProbePoint is the compact chart point returned by the status API.
type IntelligenceProbePoint struct {
	ID           int64     `json:"id"`
	Outcome      string    `json:"outcome"`
	ErrorKind    string    `json:"error_kind,omitempty"`
	ErrorMessage string    `json:"error_message,omitempty"`
	FirstTokenMs *int      `json:"first_token_ms"`
	DurationMs   int       `json:"duration_ms"`
	CreatedAt    time.Time `json:"created_at"`
}

// IntelligenceProbeRunDetail is the full run row returned by the read-only
// runs endpoint so users can verify the question, expected answer and answer.
type IntelligenceProbeRunDetail struct {
	ID             int64     `json:"id"`
	TargetID       int64     `json:"target_id"`
	Kind           string    `json:"kind"`
	QuestionID     string    `json:"question_id"`
	QuestionPrompt string    `json:"question_prompt"`
	Outcome        string    `json:"outcome"`
	ErrorKind      string    `json:"error_kind"`
	ErrorMessage   string    `json:"error_message"`
	ExpectedAnswer string    `json:"expected_answer"`
	AnswerText     string    `json:"answer_text"`
	RawResponse    string    `json:"raw_response"`
	FirstTokenMs   *int      `json:"first_token_ms"`
	DurationMs     int       `json:"duration_ms"`
	DetectionID    int64     `json:"detection_id,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

// IntelligenceProbeRun is one recorded lightweight probe attempt.
type IntelligenceProbeRun struct {
	ID             int64     `json:"id"`
	TargetID       int64     `json:"target_id"`
	GroupID        int64     `json:"group_id"`
	Model          string    `json:"model"`
	Kind           string    `json:"kind"`
	QuestionID     string    `json:"question_id"`
	QuestionPrompt string    `json:"question_prompt"`
	Outcome        string    `json:"outcome"`
	ErrorKind      string    `json:"error_kind"`
	ErrorMessage   string    `json:"error_message"`
	AnswerText     string    `json:"answer_text"`
	ExpectedAnswer string    `json:"expected_answer"`
	RawResponse    string    `json:"raw_response"`
	FirstTokenMs   *int      `json:"first_token_ms"`
	DurationMs     int       `json:"duration_ms"`
	DetectionID    int64     `json:"detection_id,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

// IntelligenceDetection aggregates one reasoning detection round: a batch of
// questions asked to the target in a single run, with the answered-correct
// tally (CorrectCount/QuestionCount). Detail rows live in
// intelligence_probe_runs with detection_id linking them back.
type IntelligenceDetection struct {
	ID            int64      `json:"id"`
	TargetID      int64      `json:"target_id"`
	GroupID       int64      `json:"group_id"`
	Model         string     `json:"model"`
	Kind          string     `json:"kind"`
	Seed          int64      `json:"seed"`
	QuestionCount int        `json:"question_count"`
	CorrectCount  int        `json:"correct_count"`
	WrongCount    int        `json:"wrong_count"`
	ErrorCount    int        `json:"error_count"`
	DurationMs    int64      `json:"duration_ms"`
	CreatedAt     time.Time  `json:"created_at"`
	CompletedAt   *time.Time `json:"completed_at,omitempty"`
}

// IntelligenceProbeArtifact is a sanitized animation HTML artifact.
type IntelligenceProbeArtifact struct {
	ID           int64     `json:"id"`
	RunID        int64     `json:"run_id"`
	TargetID     int64     `json:"target_id"`
	Model        string    `json:"-"`
	HTML         string    `json:"html"`
	RenderURL    string    `json:"render_url,omitempty"`
	HTMLBytes    int       `json:"html_bytes"`
	HasSVG       bool      `json:"has_svg"`
	HasAnimation bool      `json:"has_animation"`
	CreatedAt    time.Time `json:"created_at"`
}

// IntelligenceArtifactMeta is the small artifact descriptor embedded in status responses.
type IntelligenceArtifactMeta struct {
	ID           int64     `json:"id"`
	RunID        int64     `json:"run_id"`
	CreatedAt    time.Time `json:"created_at"`
	Outcome      string    `json:"outcome"`
	HasSVG       bool      `json:"has_svg"`
	HasAnimation bool      `json:"has_animation"`
}

// IntelligenceAuditJob tracks one chanshui audit lifecycle.
type IntelligenceAuditJob struct {
	ID             int64      `json:"id"`
	TargetID       int64      `json:"target_id"`
	GroupID        int64      `json:"group_id"`
	Model          string     `json:"model"`
	ServiceURL     string     `json:"service_url"`
	AuditID        string     `json:"audit_id"`
	PollURL        string     `json:"poll_url"`
	Status         string     `json:"status"`
	ErrorMessage   string     `json:"error_message"`
	ExpiresAt      int64      `json:"expires_at"`
	KeyFingerprint string     `json:"-"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
	CompletedAt    *time.Time `json:"completed_at,omitempty"`
}

// IntelligenceAuditProbe is one section entry from a chanshui report.
type IntelligenceAuditProbe struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Ms     int64  `json:"ms,omitempty"`
	Error  string `json:"error,omitempty"`
}

// IntelligenceAuditResult is the normalized snapshot of one completed chanshui audit.
type IntelligenceAuditResult struct {
	ID                  int64                    `json:"id"`
	TargetID            int64                    `json:"target_id"`
	GroupID             int64                    `json:"group_id"`
	Model               string                   `json:"model"`
	AuditID             string                   `json:"audit_id"`
	Status              string                   `json:"status"`
	IQScore             *int                     `json:"iq_score"`
	IQComplete          bool                     `json:"iq_complete"`
	FingerprintTopModel string                   `json:"fingerprint_top_model"`
	FingerprintState    string                   `json:"fingerprint_state"`
	FingerprintProb     *float64                 `json:"fingerprint_prob"`
	TotalScore          *int                     `json:"total_score"`
	IntegrityScore      *int                     `json:"integrity_score"`
	IntegrityCoverage   *float64                 `json:"integrity_coverage"`
	ScoringVersion      string                   `json:"scoring_version"`
	DecisionStatus      string                   `json:"decision_status"`
	DecisionReason      string                   `json:"decision_reason"`
	ErrorMessage        string                   `json:"error_message"`
	Probes              []IntelligenceAuditProbe `json:"probes"`
	CreatedAt           time.Time                `json:"created_at"`
}

// IntelligenceCacheRate is the real-traffic 24h cache rate for one group.
type IntelligenceCacheRate struct {
	Requests    int64
	CacheRead   int64
	Denominator int64
}

// IntelligenceProbeDayStats is the 24h pass-rate aggregate for one target.
type IntelligenceProbeDayStats struct {
	Total  int64
	Passed int64
}

// IntelligenceRepository persists targets, probe runs, artifacts and audit state.
type IntelligenceRepository interface {
	ListIntelligenceTargets(ctx context.Context) ([]IntelligenceProbeTarget, error)
	GetIntelligenceTarget(ctx context.Context, id int64) (*IntelligenceProbeTarget, error)
	CreateIntelligenceTarget(ctx context.Context, target *IntelligenceProbeTarget) error
	UpdateIntelligenceTargetWithSchedule(ctx context.Context, target *IntelligenceProbeTarget, nextProbe, nextAnimation, nextAudit *time.Time, resetHistory bool) error
	UpdateIntelligenceTargetSchedule(ctx context.Context, targetID int64, nextProbe, nextAnimation, nextAudit *time.Time) error
	DeleteIntelligenceTarget(ctx context.Context, id int64) error
	DeleteIntelligenceTargetAndDisableProbeKeys(ctx context.Context, id int64) ([]string, error)

	ListDueIntelligenceProbeTargets(ctx context.Context, now time.Time, limit int) ([]IntelligenceProbeTarget, error)
	ListDueIntelligenceAnimationTargets(ctx context.Context, now time.Time, limit int) ([]IntelligenceProbeTarget, error)
	ListDueIntelligenceAuditTargets(ctx context.Context, now time.Time, limit int) ([]IntelligenceProbeTarget, error)

	MarkIntelligenceProbeRun(ctx context.Context, targetID int64, runAt, nextAt time.Time) error
	MarkIntelligenceAnimationRun(ctx context.Context, targetID int64, runAt, nextAt time.Time, retryPending bool) error
	MarkIntelligenceAuditAttempt(ctx context.Context, targetID int64, runAt, nextAt time.Time) error

	InsertIntelligenceProbeRun(ctx context.Context, run *IntelligenceProbeRun) (int64, error)
	InsertIntelligenceProbeArtifact(ctx context.Context, artifact *IntelligenceProbeArtifact) error
	GetIntelligenceArtifact(ctx context.Context, id int64) (*IntelligenceProbeArtifact, error)
	ListRecentIntelligenceProbeRuns(ctx context.Context, targetID int64, kind string, limit int) ([]IntelligenceProbeRun, error)
	ListIntelligenceProbeRunsByDetection(ctx context.Context, detectionID int64, limit int) ([]IntelligenceProbeRun, error)
	CreateIntelligenceDetection(ctx context.Context, detection *IntelligenceDetection) (int64, error)
	FinishIntelligenceDetection(ctx context.Context, id int64, correct, wrong, errs int, durationMs int64, completedAt time.Time) error
	ListRecentIntelligenceDetections(ctx context.Context, targetIDs []int64, kind string, limitPerTarget int) (map[int64][]IntelligenceDetection, error)
	ListTargetDetections(ctx context.Context, targetID int64, kind string, limit int) ([]IntelligenceDetection, error)
	GetLatestIntelligenceProbeRun(ctx context.Context, targetID int64, kind string) (*IntelligenceProbeRun, error)
	CountIntelligenceProbeDayStats(ctx context.Context, targetID int64, kind string, since time.Time) (IntelligenceProbeDayStats, error)
	GetLatestIntelligenceAnimationArtifact(ctx context.Context, targetID int64) (*IntelligenceArtifactMeta, error)
	ListIntelligenceStatusProbeRuns(ctx context.Context, targetIDs []int64, kind string, limit int) (map[int64][]IntelligenceProbeRun, error)
	CountIntelligenceProbeDayStatsBatch(ctx context.Context, targetIDs []int64, kind string, since time.Time) (map[int64]IntelligenceProbeDayStats, error)
	GetLatestIntelligenceAnimationArtifacts(ctx context.Context, targetIDs []int64) (map[int64]*IntelligenceArtifactMeta, error)
	GetLatestIntelligenceProbeRuns(ctx context.Context, targetIDs []int64, kind string) (map[int64]*IntelligenceProbeRun, error)
	GetLatestIntelligenceAuditResults(ctx context.Context, targetIDs []int64) (map[int64]*IntelligenceAuditResult, error)
	GetLatestIntelligenceAuditJobs(ctx context.Context, targetIDs []int64) (map[int64]*IntelligenceAuditJob, error)
	CacheRatesIntelligence24h(ctx context.Context, groupIDs []int64, since time.Time, excludeUserID int64) (map[int64]IntelligenceCacheRate, error)
	PruneIntelligenceData(ctx context.Context, before time.Time) error

	FindIntelligenceProbeAPIKey(ctx context.Context, groupID int64) (id int64, key string, expiresAt time.Time, found bool, err error)
	DisableExpiredIntelligenceProbeKeys(ctx context.Context) ([]string, error)

	CreateIntelligenceAuditJob(ctx context.Context, job *IntelligenceAuditJob) error
	UpdateIntelligenceAuditJobSubmitted(ctx context.Context, id int64, auditID, pollURL, status string, expiresAt int64, keyFingerprint string) error
	UpdateIntelligenceAuditJobStatus(ctx context.Context, id int64, status, errorMessage string) error
	FinishIntelligenceAuditJob(ctx context.Context, id int64, status, errorMessage string, completedAt time.Time) error
	ListActiveIntelligenceAuditJobs(ctx context.Context) ([]IntelligenceAuditJob, error)
	HasActiveIntelligenceAuditJob(ctx context.Context, targetID int64, model string) (bool, error)
	CountRecentIntelligenceAuditFailures(ctx context.Context, targetID int64, since time.Time) (int, error)
	GetLatestIntelligenceAuditJob(ctx context.Context, targetID int64) (*IntelligenceAuditJob, error)
	InsertIntelligenceAuditResult(ctx context.Context, result *IntelligenceAuditResult) error
	SaveIntelligenceAuditResultAndBaseline(ctx context.Context, result *IntelligenceAuditResult, baseline *float64) error
	GetLatestIntelligenceAuditResult(ctx context.Context, targetID int64) (*IntelligenceAuditResult, error)
	ListIntelligenceAuditIQScores(ctx context.Context, targetID int64, limit int) ([]int, error)
}
