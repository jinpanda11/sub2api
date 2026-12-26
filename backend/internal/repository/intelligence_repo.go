package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

type intelligenceRepository struct {
	db *sql.DB
}

func NewIntelligenceRepository(db *sql.DB) service.IntelligenceRepository {
	return &intelligenceRepository{db: db}
}

const intelligenceTargetSelect = `
	SELECT t.id, t.group_id, COALESCE(g.name, ''), COALESCE(g.platform, ''), t.model,
		t.enabled, t.interval_seconds, t.animation_enabled, t.animation_interval_seconds,
		t.audit_enabled, t.audit_interval_seconds, t.audit_sections, t.audit_protocol,
		t.audit_timeout_seconds, t.baseline_iq_score,
		t.last_probe_at, t.next_probe_at, t.last_animation_at, t.next_animation_at,
		t.last_audit_at, t.next_audit_at, t.created_at, t.updated_at
	FROM intelligence_probe_targets t
	LEFT JOIN groups g ON g.id = t.group_id`

type intelligenceTargetScanner interface {
	Scan(dest ...any) error
}

func scanIntelligenceTarget(row intelligenceTargetScanner) (*service.IntelligenceProbeTarget, error) {
	target := &service.IntelligenceProbeTarget{}
	var sectionsRaw []byte
	var baseline sql.NullFloat64
	var lastProbe, lastAnimation, lastAudit sql.NullTime
	if err := row.Scan(
		&target.ID, &target.GroupID, &target.GroupName, &target.GroupPlatform, &target.Model,
		&target.Enabled, &target.IntervalSeconds, &target.AnimationEnabled, &target.AnimationIntervalSeconds,
		&target.AuditEnabled, &target.AuditIntervalSeconds, &sectionsRaw, &target.AuditProtocol,
		&target.AuditTimeoutSeconds, &baseline,
		&lastProbe, &target.NextProbeAt, &lastAnimation, &target.NextAnimationAt,
		&lastAudit, &target.NextAuditAt, &target.CreatedAt, &target.UpdatedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrIntelligenceTargetNotFound
		}
		return nil, err
	}
	if baseline.Valid {
		v := baseline.Float64
		target.BaselineIQScore = &v
	}
	if lastProbe.Valid {
		v := lastProbe.Time
		target.LastProbeAt = &v
	}
	if lastAnimation.Valid {
		v := lastAnimation.Time
		target.LastAnimationAt = &v
	}
	if lastAudit.Valid {
		v := lastAudit.Time
		target.LastAuditAt = &v
	}
	target.AuditSections = decodeStringSlice(sectionsRaw)
	if len(target.AuditSections) == 0 {
		target.AuditSections = []string{"iq", "fingerprint"}
	}
	return target, nil
}

func decodeStringSlice(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

func encodeStringSlice(values []string) []byte {
	if values == nil {
		values = []string{}
	}
	raw, _ := json.Marshal(values)
	return raw
}

func (r *intelligenceRepository) ListIntelligenceTargets(ctx context.Context) ([]service.IntelligenceProbeTarget, error) {
	rows, err := r.db.QueryContext(ctx, intelligenceTargetSelect+` ORDER BY g.sort_order ASC NULLS LAST, t.group_id ASC, t.id ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	targets := make([]service.IntelligenceProbeTarget, 0)
	for rows.Next() {
		target, scanErr := scanIntelligenceTarget(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		targets = append(targets, *target)
	}
	return targets, rows.Err()
}

func (r *intelligenceRepository) GetIntelligenceTarget(ctx context.Context, id int64) (*service.IntelligenceProbeTarget, error) {
	row := r.db.QueryRowContext(ctx, intelligenceTargetSelect+` WHERE t.id = $1`, id)
	return scanIntelligenceTarget(row)
}

func (r *intelligenceRepository) CreateIntelligenceTarget(ctx context.Context, target *service.IntelligenceProbeTarget) error {
	if target == nil {
		return errors.New("target is required")
	}
	row := r.db.QueryRowContext(ctx, `
		INSERT INTO intelligence_probe_targets (
			group_id, model, enabled, interval_seconds, animation_enabled, animation_interval_seconds,
			audit_enabled, audit_interval_seconds, audit_sections, audit_protocol, audit_timeout_seconds,
			baseline_iq_score, next_probe_at, next_animation_at, next_audit_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb,$10,$11,$12,$13,$14,$15)
		RETURNING id, created_at, updated_at`,
		target.GroupID, target.Model, target.Enabled, target.IntervalSeconds,
		target.AnimationEnabled, target.AnimationIntervalSeconds, target.AuditEnabled,
		target.AuditIntervalSeconds, string(encodeStringSlice(target.AuditSections)),
		target.AuditProtocol, target.AuditTimeoutSeconds, target.BaselineIQScore,
		target.NextProbeAt, target.NextAnimationAt, target.NextAuditAt,
	)
	if err := row.Scan(&target.ID, &target.CreatedAt, &target.UpdatedAt); err != nil {
		if isUniqueConstraintViolation(err) {
			return service.ErrIntelligenceTargetExists
		}
		return err
	}
	return nil
}

func (r *intelligenceRepository) UpdateIntelligenceTarget(ctx context.Context, target *service.IntelligenceProbeTarget) error {
	if target == nil {
		return errors.New("target is required")
	}
	res, err := r.db.ExecContext(ctx, `
		UPDATE intelligence_probe_targets SET
			model = $2, enabled = $3, interval_seconds = $4,
			animation_enabled = $5, animation_interval_seconds = $6,
			audit_enabled = $7, audit_interval_seconds = $8, audit_sections = $9::jsonb,
			audit_protocol = $10, audit_timeout_seconds = $11, baseline_iq_score = $12,
			next_probe_at = $13, next_animation_at = $14, next_audit_at = $15,
			updated_at = clock_timestamp()
		WHERE id = $1`,
		target.ID, target.Model, target.Enabled, target.IntervalSeconds,
		target.AnimationEnabled, target.AnimationIntervalSeconds, target.AuditEnabled,
		target.AuditIntervalSeconds, string(encodeStringSlice(target.AuditSections)),
		target.AuditProtocol, target.AuditTimeoutSeconds, target.BaselineIQScore,
		target.NextProbeAt, target.NextAnimationAt, target.NextAuditAt,
	)
	if err != nil {
		if isUniqueConstraintViolation(err) {
			return service.ErrIntelligenceTargetExists
		}
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrIntelligenceTargetNotFound
	}
	return nil
}

func (r *intelligenceRepository) DeleteIntelligenceTarget(ctx context.Context, id int64) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM intelligence_probe_targets WHERE id = $1`, id)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrIntelligenceTargetNotFound
	}
	return nil
}

func (r *intelligenceRepository) listDueTargets(ctx context.Context, column string, now time.Time, limit int) ([]service.IntelligenceProbeTarget, error) {
	if limit <= 0 {
		limit = 50
	}
	query := intelligenceTargetSelect + ` WHERE t.enabled = true AND t.` + column + ` <= $1`
	if column == "next_animation_at" {
		query += ` AND t.animation_enabled = true`
	}
	if column == "next_audit_at" {
		query += ` AND t.audit_enabled = true AND NOT EXISTS (
			SELECT 1 FROM intelligence_audit_jobs j
			WHERE j.target_id = t.id AND j.status IN ('submitting', 'queued', 'running')
		)`
	}
	query += ` ORDER BY t.` + column + ` ASC, t.id ASC LIMIT $2`
	rows, err := r.db.QueryContext(ctx, query, now, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]service.IntelligenceProbeTarget, 0)
	for rows.Next() {
		target, scanErr := scanIntelligenceTarget(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, *target)
	}
	return out, rows.Err()
}

func (r *intelligenceRepository) ListDueIntelligenceProbeTargets(ctx context.Context, now time.Time, limit int) ([]service.IntelligenceProbeTarget, error) {
	return r.listDueTargets(ctx, "next_probe_at", now, limit)
}

func (r *intelligenceRepository) ListDueIntelligenceAnimationTargets(ctx context.Context, now time.Time, limit int) ([]service.IntelligenceProbeTarget, error) {
	return r.listDueTargets(ctx, "next_animation_at", now, limit)
}

func (r *intelligenceRepository) ListDueIntelligenceAuditTargets(ctx context.Context, now time.Time, limit int) ([]service.IntelligenceProbeTarget, error) {
	return r.listDueTargets(ctx, "next_audit_at", now, limit)
}

func (r *intelligenceRepository) MarkIntelligenceProbeRun(ctx context.Context, targetID int64, runAt, nextAt time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE intelligence_probe_targets
		SET last_probe_at = $2, next_probe_at = $3, updated_at = clock_timestamp()
		WHERE id = $1`, targetID, runAt, nextAt)
	return err
}

func (r *intelligenceRepository) MarkIntelligenceAnimationRun(ctx context.Context, targetID int64, runAt, nextAt time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE intelligence_probe_targets
		SET last_animation_at = $2, next_animation_at = $3, updated_at = clock_timestamp()
		WHERE id = $1`, targetID, runAt, nextAt)
	return err
}

func (r *intelligenceRepository) MarkIntelligenceAuditAttempt(ctx context.Context, targetID int64, runAt, nextAt time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE intelligence_probe_targets
		SET last_audit_at = $2, next_audit_at = $3, updated_at = clock_timestamp()
		WHERE id = $1`, targetID, runAt, nextAt)
	return err
}

func (r *intelligenceRepository) InsertIntelligenceProbeRun(ctx context.Context, run *service.IntelligenceProbeRun) (int64, error) {
	if run == nil {
		return 0, errors.New("run is required")
	}
	var id int64
	var createdAt time.Time
	err := r.db.QueryRowContext(ctx, `
		INSERT INTO intelligence_probe_runs (
			target_id, group_id, model, kind, question_id, question_prompt, outcome, error_kind, error_message,
			answer_text, expected_answer, raw_response, first_token_ms, duration_ms
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		RETURNING id, created_at`,
		run.TargetID, run.GroupID, run.Model, run.Kind, run.QuestionID, run.QuestionPrompt, run.Outcome,
		run.ErrorKind, run.ErrorMessage, run.AnswerText, run.ExpectedAnswer, run.RawResponse,
		run.FirstTokenMs, run.DurationMs,
	).Scan(&id, &createdAt)
	if err != nil {
		return 0, err
	}
	run.ID = id
	run.CreatedAt = createdAt
	return id, nil
}

func (r *intelligenceRepository) InsertIntelligenceProbeArtifact(ctx context.Context, artifact *service.IntelligenceProbeArtifact) error {
	if artifact == nil {
		return errors.New("artifact is required")
	}
	return r.db.QueryRowContext(ctx, `
		INSERT INTO intelligence_probe_artifacts (run_id, target_id, html, html_bytes, has_svg, has_animation)
		VALUES ($1,$2,$3,$4,$5,$6)
		ON CONFLICT (run_id) DO NOTHING
		RETURNING id, created_at`,
		artifact.RunID, artifact.TargetID, artifact.HTML, artifact.HTMLBytes, artifact.HasSVG, artifact.HasAnimation,
	).Scan(&artifact.ID, &artifact.CreatedAt)
}

func (r *intelligenceRepository) GetIntelligenceArtifact(ctx context.Context, id int64) (*service.IntelligenceProbeArtifact, error) {
	artifact := &service.IntelligenceProbeArtifact{}
	err := r.db.QueryRowContext(ctx, `
		SELECT id, run_id, target_id, html, html_bytes, has_svg, has_animation, created_at
		FROM intelligence_probe_artifacts WHERE id = $1`, id,
	).Scan(&artifact.ID, &artifact.RunID, &artifact.TargetID, &artifact.HTML, &artifact.HTMLBytes, &artifact.HasSVG, &artifact.HasAnimation, &artifact.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, service.ErrIntelligenceArtifactNotFound
	}
	return artifact, err
}

func scanIntelligenceProbeRun(row interface{ Scan(...any) error }) (*service.IntelligenceProbeRun, error) {
	run := &service.IntelligenceProbeRun{}
	var firstToken sql.NullInt64
	if err := row.Scan(
		&run.ID, &run.TargetID, &run.GroupID, &run.Model, &run.Kind, &run.QuestionID, &run.QuestionPrompt,
		&run.Outcome, &run.ErrorKind, &run.ErrorMessage, &run.AnswerText, &run.ExpectedAnswer,
		&run.RawResponse, &firstToken, &run.DurationMs, &run.CreatedAt,
	); err != nil {
		return nil, err
	}
	if firstToken.Valid {
		v := int(firstToken.Int64)
		run.FirstTokenMs = &v
	}
	return run, nil
}

func (r *intelligenceRepository) ListRecentIntelligenceProbeRuns(ctx context.Context, targetID int64, kind string, limit int) ([]service.IntelligenceProbeRun, error) {
	if limit <= 0 {
		limit = service.IntelligenceRecentWindow
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, target_id, group_id, model, kind, question_id, question_prompt, outcome, error_kind, error_message,
			answer_text, expected_answer, raw_response, first_token_ms, duration_ms, created_at
		FROM intelligence_probe_runs
		WHERE target_id = $1 AND kind = $2
		ORDER BY created_at DESC, id DESC
		LIMIT $3`, targetID, kind, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]service.IntelligenceProbeRun, 0, limit)
	for rows.Next() {
		run, scanErr := scanIntelligenceProbeRun(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, *run)
	}
	return out, rows.Err()
}

func (r *intelligenceRepository) GetLatestIntelligenceProbeRun(ctx context.Context, targetID int64, kind string) (*service.IntelligenceProbeRun, error) {
	row := r.db.QueryRowContext(ctx, `
		SELECT id, target_id, group_id, model, kind, question_id, question_prompt, outcome, error_kind, error_message,
			answer_text, expected_answer, raw_response, first_token_ms, duration_ms, created_at
		FROM intelligence_probe_runs
		WHERE target_id = $1 AND kind = $2
		ORDER BY created_at DESC, id DESC
		LIMIT 1`, targetID, kind)
	run, err := scanIntelligenceProbeRun(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return run, err
}

func (r *intelligenceRepository) CountIntelligenceProbeDayStats(ctx context.Context, targetID int64, kind string, since time.Time) (service.IntelligenceProbeDayStats, error) {
	var stats service.IntelligenceProbeDayStats
	err := r.db.QueryRowContext(ctx, `
		SELECT COUNT(*), COUNT(*) FILTER (WHERE outcome = 'pass')
		FROM intelligence_probe_runs
		WHERE target_id = $1 AND kind = $2 AND created_at >= $3`, targetID, kind, since,
	).Scan(&stats.Total, &stats.Passed)
	return stats, err
}

func (r *intelligenceRepository) GetLatestIntelligenceAnimationArtifact(ctx context.Context, targetID int64) (*service.IntelligenceArtifactMeta, error) {
	meta := &service.IntelligenceArtifactMeta{}
	err := r.db.QueryRowContext(ctx, `
		SELECT a.id, a.run_id, a.created_at, r.outcome, a.has_svg, a.has_animation
		FROM intelligence_probe_artifacts a
		JOIN intelligence_probe_runs r ON r.id = a.run_id
		WHERE a.target_id = $1
		ORDER BY a.created_at DESC, a.id DESC
		LIMIT 1`, targetID,
	).Scan(&meta.ID, &meta.RunID, &meta.CreatedAt, &meta.Outcome, &meta.HasSVG, &meta.HasAnimation)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return meta, err
}

func (r *intelligenceRepository) CacheRatesIntelligence24h(ctx context.Context, groupIDs []int64, since time.Time, excludeUserID int64) (map[int64]service.IntelligenceCacheRate, error) {
	out := map[int64]service.IntelligenceCacheRate{}
	if len(groupIDs) == 0 {
		return out, nil
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT ul.group_id,
			COUNT(*),
			COALESCE(SUM(ul.cache_read_tokens), 0),
			COALESCE(SUM(ul.input_tokens + ul.cache_creation_tokens + ul.cache_read_tokens), 0)
		FROM usage_logs ul
		WHERE ul.group_id = ANY($1)
			AND ul.created_at >= $2
			AND ($3 = 0 OR ul.user_id <> $3)
		GROUP BY ul.group_id`, pq.Array(groupIDs), since, excludeUserID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var groupID int64
		var rate service.IntelligenceCacheRate
		if scanErr := rows.Scan(&groupID, &rate.Requests, &rate.CacheRead, &rate.Denominator); scanErr != nil {
			return nil, scanErr
		}
		out[groupID] = rate
	}
	return out, rows.Err()
}

func (r *intelligenceRepository) PruneIntelligenceData(ctx context.Context, before time.Time) error {
	if _, err := r.db.ExecContext(ctx, `DELETE FROM intelligence_probe_runs WHERE created_at < $1`, before); err != nil {
		return err
	}
	if _, err := r.db.ExecContext(ctx, `
		DELETE FROM intelligence_audit_results WHERE created_at < $1`, before); err != nil {
		return err
	}
	if _, err := r.db.ExecContext(ctx, `
		DELETE FROM intelligence_audit_jobs WHERE completed_at IS NOT NULL AND completed_at < $1`, before); err != nil {
		return err
	}
	return nil
}

func (r *intelligenceRepository) FindIntelligenceProbeAPIKey(ctx context.Context, groupID int64) (int64, string, bool, error) {
	var id int64
	var key string
	err := r.db.QueryRowContext(ctx, `
		SELECT k.id, k.key
		FROM api_keys k
		JOIN users u ON u.id = k.user_id
		WHERE u.email = $1 AND u.username = $2 AND u.notes = $3
			AND k.group_id = $4 AND k.name = $5
			AND k.status = 'active' AND k.deleted_at IS NULL
		ORDER BY k.id DESC
		LIMIT 1`,
		service.IntelligenceProbeUserEmail,
		service.IntelligenceProbeUsername,
		service.IntelligenceProbeUserMarker,
		groupID,
		probeKeyName(groupID),
	).Scan(&id, &key)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", false, nil
	}
	if err != nil {
		return 0, "", false, err
	}
	return id, key, true, nil
}

func probeKeyName(groupID int64) string {
	return fmt.Sprintf("%sg%d", service.IntelligenceProbeKeyNamePrefix, groupID)
}

func (r *intelligenceRepository) CreateIntelligenceAuditJob(ctx context.Context, job *service.IntelligenceAuditJob) error {
	if job == nil {
		return errors.New("audit job is required")
	}
	err := r.db.QueryRowContext(ctx, `
		INSERT INTO intelligence_audit_jobs (target_id, group_id, model, service_url, status)
		VALUES ($1,$2,$3,$4,$5)
		RETURNING id, created_at, updated_at`,
		job.TargetID, job.GroupID, job.Model, job.ServiceURL, job.Status,
	).Scan(&job.ID, &job.CreatedAt, &job.UpdatedAt)
	return err
}

func (r *intelligenceRepository) UpdateIntelligenceAuditJobSubmitted(ctx context.Context, id int64, auditID, pollURL, status string, expiresAt int64, keyFingerprint string) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE intelligence_audit_jobs
		SET audit_id = $2, poll_url = $3, status = $4, expires_at = $5,
			key_fingerprint = $6, error_message = '', updated_at = clock_timestamp()
		WHERE id = $1`, id, auditID, pollURL, status, expiresAt, keyFingerprint)
	return err
}

func (r *intelligenceRepository) UpdateIntelligenceAuditJobStatus(ctx context.Context, id int64, status, errorMessage string) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE intelligence_audit_jobs
		SET status = $2, error_message = $3, updated_at = clock_timestamp()
		WHERE id = $1`, id, status, errorMessage)
	return err
}

func (r *intelligenceRepository) FinishIntelligenceAuditJob(ctx context.Context, id int64, status, errorMessage string, completedAt time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE intelligence_audit_jobs
		SET status = $2, error_message = $3, completed_at = $4, updated_at = clock_timestamp()
		WHERE id = $1`, id, status, errorMessage, completedAt)
	return err
}

func scanIntelligenceAuditJob(row interface{ Scan(...any) error }) (*service.IntelligenceAuditJob, error) {
	job := &service.IntelligenceAuditJob{}
	var completed sql.NullTime
	if err := row.Scan(
		&job.ID, &job.TargetID, &job.GroupID, &job.Model, &job.ServiceURL,
		&job.AuditID, &job.PollURL, &job.Status, &job.ErrorMessage,
		&job.ExpiresAt, &job.KeyFingerprint, &job.CreatedAt, &job.UpdatedAt, &completed,
	); err != nil {
		return nil, err
	}
	if completed.Valid {
		v := completed.Time
		job.CompletedAt = &v
	}
	return job, nil
}

func (r *intelligenceRepository) ListActiveIntelligenceAuditJobs(ctx context.Context) ([]service.IntelligenceAuditJob, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, target_id, group_id, model, service_url, audit_id, poll_url, status, error_message,
			expires_at, key_fingerprint, created_at, updated_at, completed_at
		FROM intelligence_audit_jobs
		WHERE status IN ('submitting', 'queued', 'running')
		ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	jobs := make([]service.IntelligenceAuditJob, 0)
	for rows.Next() {
		job, scanErr := scanIntelligenceAuditJob(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		jobs = append(jobs, *job)
	}
	return jobs, rows.Err()
}

func (r *intelligenceRepository) GetLatestIntelligenceAuditJob(ctx context.Context, targetID int64) (*service.IntelligenceAuditJob, error) {
	row := r.db.QueryRowContext(ctx, `
		SELECT id, target_id, group_id, model, service_url, audit_id, poll_url, status, error_message,
			expires_at, key_fingerprint, created_at, updated_at, completed_at
		FROM intelligence_audit_jobs
		WHERE target_id = $1
		ORDER BY created_at DESC, id DESC
		LIMIT 1`, targetID)
	job, err := scanIntelligenceAuditJob(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return job, err
}

func scanIntelligenceAuditResult(row interface{ Scan(...any) error }) (*service.IntelligenceAuditResult, error) {
	result := &service.IntelligenceAuditResult{}
	var iqScore, totalScore, integrityScore sql.NullInt64
	var fingerprintProb, integrityCoverage sql.NullFloat64
	var probesRaw []byte
	if err := row.Scan(
		&result.ID, &result.TargetID, &result.GroupID, &result.Model, &result.AuditID,
		&result.Status, &iqScore, &result.IQComplete, &result.FingerprintTopModel,
		&result.FingerprintState, &fingerprintProb, &totalScore, &integrityScore,
		&integrityCoverage, &result.ScoringVersion, &result.DecisionStatus,
		&result.DecisionReason, &result.ErrorMessage, &probesRaw, &result.CreatedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	if iqScore.Valid {
		v := int(iqScore.Int64)
		result.IQScore = &v
	}
	if totalScore.Valid {
		v := int(totalScore.Int64)
		result.TotalScore = &v
	}
	if integrityScore.Valid {
		v := int(integrityScore.Int64)
		result.IntegrityScore = &v
	}
	if fingerprintProb.Valid {
		v := fingerprintProb.Float64
		result.FingerprintProb = &v
	}
	if integrityCoverage.Valid {
		v := integrityCoverage.Float64
		result.IntegrityCoverage = &v
	}
	if len(probesRaw) > 0 {
		_ = json.Unmarshal(probesRaw, &result.Probes)
	}
	if result.Probes == nil {
		result.Probes = []service.IntelligenceAuditProbe{}
	}
	return result, nil
}

func (r *intelligenceRepository) InsertIntelligenceAuditResult(ctx context.Context, result *service.IntelligenceAuditResult) error {
	if result == nil {
		return errors.New("audit result is required")
	}
	if result.Probes == nil {
		result.Probes = []service.IntelligenceAuditProbe{}
	}
	probesRaw, _ := json.Marshal(result.Probes)
	err := r.db.QueryRowContext(ctx, `
		INSERT INTO intelligence_audit_results (
			target_id, group_id, model, audit_id, status, iq_score, iq_complete,
			fingerprint_top_model, fingerprint_state, fingerprint_prob,
			total_score, integrity_score, integrity_coverage, scoring_version,
			decision_status, decision_reason, error_message, probes
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18::jsonb)
		ON CONFLICT (audit_id) DO NOTHING
		RETURNING id, created_at`,
		result.TargetID, result.GroupID, result.Model, result.AuditID, result.Status,
		result.IQScore, result.IQComplete, result.FingerprintTopModel, result.FingerprintState,
		result.FingerprintProb, result.TotalScore, result.IntegrityScore, result.IntegrityCoverage,
		result.ScoringVersion, result.DecisionStatus, result.DecisionReason, result.ErrorMessage, string(probesRaw),
	).Scan(&result.ID, &result.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

func (r *intelligenceRepository) GetLatestIntelligenceAuditResult(ctx context.Context, targetID int64) (*service.IntelligenceAuditResult, error) {
	row := r.db.QueryRowContext(ctx, `
		SELECT id, target_id, group_id, model, audit_id, status, iq_score, iq_complete,
			fingerprint_top_model, fingerprint_state, fingerprint_prob, total_score,
			integrity_score, integrity_coverage, scoring_version, decision_status,
			decision_reason, error_message, probes, created_at
		FROM intelligence_audit_results
		WHERE target_id = $1
		ORDER BY created_at DESC, id DESC
		LIMIT 1`, targetID)
	result, err := scanIntelligenceAuditResult(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return result, err
}

func (r *intelligenceRepository) ListIntelligenceAuditIQScores(ctx context.Context, targetID int64, limit int) ([]int, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT iq_score FROM intelligence_audit_results
		WHERE target_id = $1 AND iq_complete = true AND iq_score IS NOT NULL
		ORDER BY created_at DESC, id DESC
		LIMIT $2`, targetID, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]int, 0, limit)
	for rows.Next() {
		var score int
		if err := rows.Scan(&score); err != nil {
			return nil, err
		}
		out = append(out, score)
	}
	return out, rows.Err()
}

func (r *intelligenceRepository) UpdateIntelligenceBaselineIQ(ctx context.Context, targetID int64, baseline float64) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE intelligence_probe_targets
		SET baseline_iq_score = $2, updated_at = clock_timestamp()
		WHERE id = $1`, targetID, baseline)
	return err
}
