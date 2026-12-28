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
		t.last_audit_at, t.next_audit_at, t.animation_retry_pending, t.created_at, t.updated_at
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
		&lastAudit, &target.NextAuditAt, &target.AnimationRetryPending, &target.CreatedAt, &target.UpdatedAt,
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

func (r *intelligenceRepository) UpdateIntelligenceTargetWithSchedule(ctx context.Context, target *service.IntelligenceProbeTarget, nextProbe, nextAnimation, nextAudit *time.Time, resetHistory bool) error {
	if target == nil {
		return errors.New("target is required")
	}
	res, err := r.db.ExecContext(ctx, `
		UPDATE intelligence_probe_targets SET
			model = $2, enabled = $3, interval_seconds = $4,
			animation_enabled = $5, animation_interval_seconds = $6,
			audit_enabled = $7, audit_interval_seconds = $8, audit_sections = $9::jsonb,
			audit_protocol = $10, audit_timeout_seconds = $11, baseline_iq_score = $12,
			next_probe_at = COALESCE($13::timestamptz, next_probe_at),
			next_animation_at = COALESCE($14::timestamptz, next_animation_at),
			next_audit_at = COALESCE($15::timestamptz, next_audit_at),
			last_probe_at = CASE WHEN $16::boolean THEN NULL ELSE last_probe_at END,
			last_animation_at = CASE WHEN $16::boolean THEN NULL ELSE last_animation_at END,
			last_audit_at = CASE WHEN $16::boolean THEN NULL ELSE last_audit_at END,
			animation_retry_pending = false,
			updated_at = clock_timestamp()
		WHERE id = $1`,
		target.ID, target.Model, target.Enabled, target.IntervalSeconds,
		target.AnimationEnabled, target.AnimationIntervalSeconds, target.AuditEnabled,
		target.AuditIntervalSeconds, string(encodeStringSlice(target.AuditSections)),
		target.AuditProtocol, target.AuditTimeoutSeconds, target.BaselineIQScore,
		nullableTimeArg(nextProbe), nullableTimeArg(nextAnimation), nullableTimeArg(nextAudit), resetHistory,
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

func (r *intelligenceRepository) UpdateIntelligenceTargetSchedule(ctx context.Context, targetID int64, nextProbe, nextAnimation, nextAudit *time.Time) error {
	res, err := r.db.ExecContext(ctx, `
		UPDATE intelligence_probe_targets SET
			next_probe_at = COALESCE($2::timestamptz, next_probe_at),
			next_animation_at = COALESCE($3::timestamptz, next_animation_at),
			next_audit_at = COALESCE($4::timestamptz, next_audit_at),
			animation_retry_pending = false,
			updated_at = clock_timestamp()
		WHERE id = $1`, targetID, nullableTimeArg(nextProbe), nullableTimeArg(nextAnimation), nullableTimeArg(nextAudit))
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

func nullableTimeArg(value *time.Time) any {
	if value == nil {
		return nil
	}
	return *value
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

func (r *intelligenceRepository) DeleteIntelligenceTargetAndDisableProbeKeys(ctx context.Context, id int64) ([]string, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var groupID int64
	err = tx.QueryRowContext(ctx, `SELECT group_id FROM intelligence_probe_targets WHERE id = $1`, id).Scan(&groupID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, service.ErrIntelligenceTargetNotFound
	}
	if err != nil {
		return nil, err
	}

	// Lock all targets in the group so concurrent deletion of the last two
	// targets serializes and still disables the probe keys.
	lockRows, err := tx.QueryContext(ctx, `SELECT id FROM intelligence_probe_targets WHERE group_id = $1 ORDER BY id FOR UPDATE`, groupID)
	if err != nil {
		return nil, err
	}
	for lockRows.Next() {
	}
	if err := lockRows.Err(); err != nil {
		_ = lockRows.Close()
		return nil, err
	}
	_ = lockRows.Close()

	res, err := tx.ExecContext(ctx, `DELETE FROM intelligence_probe_targets WHERE id = $1`, id)
	if err != nil {
		return nil, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		return nil, service.ErrIntelligenceTargetNotFound
	}

	var remaining int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM intelligence_probe_targets WHERE group_id = $1`, groupID).Scan(&remaining); err != nil {
		return nil, err
	}
	keys := []string{}
	if remaining == 0 {
		rows, err := tx.QueryContext(ctx, `
			UPDATE api_keys k
			SET status = 'disabled', updated_at = NOW()
			FROM users u
			WHERE k.user_id = u.id
				AND LOWER(u.email) = LOWER($1) AND LOWER(u.username) = LOWER($2) AND u.notes = $3
				AND k.group_id = $4
				AND k.status = 'active' AND k.deleted_at IS NULL
			RETURNING k.key`,
			service.IntelligenceProbeUserEmail,
			service.IntelligenceProbeUsername,
			service.IntelligenceProbeUserMarker,
			groupID,
		)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var key string
			if scanErr := rows.Scan(&key); scanErr != nil {
				_ = rows.Close()
				return nil, scanErr
			}
			keys = append(keys, key)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return keys, nil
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
			WHERE j.target_id = t.id AND j.model = t.model
				AND j.status IN ('submitting', 'queued', 'running')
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

func (r *intelligenceRepository) MarkIntelligenceAnimationRun(ctx context.Context, targetID int64, runAt, nextAt time.Time, retryPending bool) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE intelligence_probe_targets
		SET last_animation_at = $2, next_animation_at = $3,
			animation_retry_pending = $4, updated_at = clock_timestamp()
		WHERE id = $1`, targetID, runAt, nextAt, retryPending)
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
			answer_text, expected_answer, raw_response, first_token_ms, duration_ms, detection_id
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,NULLIF($15, 0))
		RETURNING id, created_at`,
		run.TargetID, run.GroupID, run.Model, run.Kind, run.QuestionID, run.QuestionPrompt, run.Outcome,
		run.ErrorKind, run.ErrorMessage, run.AnswerText, run.ExpectedAnswer, run.RawResponse,
		run.FirstTokenMs, run.DurationMs, run.DetectionID,
	).Scan(&id, &createdAt)
	if err != nil {
		return 0, err
	}
	run.ID = id
	run.CreatedAt = createdAt
	return id, nil
}

// ListIntelligenceProbeRunsByDetection returns the per-question detail rows of
// one detection round, newest first.
func (r *intelligenceRepository) ListIntelligenceProbeRunsByDetection(ctx context.Context, detectionID int64, limit int) ([]service.IntelligenceProbeRun, error) {
	if limit <= 0 {
		limit = service.IntelligenceDetectionQuestionCount
	}
	if limit > 200 {
		limit = 200
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT r.id, r.target_id, r.group_id, r.model, r.kind, r.question_id, r.question_prompt, r.outcome, r.error_kind, r.error_message,
			r.answer_text, r.expected_answer, r.raw_response, r.first_token_ms, r.duration_ms, r.detection_id, r.created_at
		FROM intelligence_probe_runs r
		JOIN intelligence_probe_targets t ON t.id = r.target_id AND r.model = t.model
		WHERE r.detection_id = $1
		ORDER BY r.id ASC
		LIMIT $2`, detectionID, limit)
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

// scanIntelligenceDetection reads one detection row.
func scanIntelligenceDetection(row interface{ Scan(...any) error }) (*service.IntelligenceDetection, error) {
	detection := &service.IntelligenceDetection{}
	var completed sql.NullTime
	if err := row.Scan(
		&detection.ID, &detection.TargetID, &detection.GroupID, &detection.Model, &detection.Kind,
		&detection.Seed, &detection.QuestionCount, &detection.CorrectCount, &detection.WrongCount,
		&detection.ErrorCount, &detection.DurationMs, &detection.CreatedAt, &completed,
	); err != nil {
		return nil, err
	}
	if completed.Valid {
		v := completed.Time
		detection.CompletedAt = &v
	}
	return detection, nil
}

// CreateIntelligenceDetection inserts a detection header row and returns its id.
func (r *intelligenceRepository) CreateIntelligenceDetection(ctx context.Context, detection *service.IntelligenceDetection) (int64, error) {
	if detection == nil {
		return 0, errors.New("detection is required")
	}
	var id int64
	err := r.db.QueryRowContext(ctx, `
		INSERT INTO intelligence_probe_detections (target_id, group_id, model, kind, seed, question_count)
		VALUES ($1,$2,$3,$4,$5,$6)
		RETURNING id`,
		detection.TargetID, detection.GroupID, detection.Model, detection.Kind, detection.Seed, detection.QuestionCount,
	).Scan(&id)
	if err != nil {
		return 0, err
	}
	detection.ID = id
	return id, nil
}

// FinishIntelligenceDetection writes the aggregate tally of a detection round.
func (r *intelligenceRepository) FinishIntelligenceDetection(ctx context.Context, id int64, correct, wrong, errs int, durationMs int64, completedAt time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE intelligence_probe_detections
		SET correct_count = $2, wrong_count = $3, error_count = $4, duration_ms = $5,
			completed_at = $6
		WHERE id = $1`, id, correct, wrong, errs, durationMs, completedAt)
	return err
}

// ListRecentIntelligenceDetections returns up to limitPerTarget newest
// detections per target, ordered newest-first within each target.
func (r *intelligenceRepository) ListRecentIntelligenceDetections(ctx context.Context, targetIDs []int64, kind string, limitPerTarget int) (map[int64][]service.IntelligenceDetection, error) {
	out := map[int64][]service.IntelligenceDetection{}
	if len(targetIDs) == 0 {
		return out, nil
	}
	if limitPerTarget <= 0 || limitPerTarget > 50 {
		limitPerTarget = service.IntelligenceRecentDetections
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, target_id, group_id, model, kind, seed, question_count,
			correct_count, wrong_count, error_count, duration_ms, created_at, completed_at
		FROM (
			SELECT d.*, row_number() OVER (PARTITION BY d.target_id ORDER BY d.created_at DESC, d.id DESC) AS rn
			FROM intelligence_probe_detections d
			JOIN intelligence_probe_targets t ON t.id = d.target_id AND d.model = t.model
			WHERE d.target_id = ANY($1) AND d.kind = $2 AND d.completed_at IS NOT NULL
		) ranked
		WHERE rn <= $3
		ORDER BY target_id, created_at DESC, id DESC`, pq.Array(targetIDs), kind, limitPerTarget)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		detection, scanErr := scanIntelligenceDetection(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out[detection.TargetID] = append(out[detection.TargetID], *detection)
	}
	return out, rows.Err()
}

// ListTargetDetections returns detections of one target, newest first.
func (r *intelligenceRepository) ListTargetDetections(ctx context.Context, targetID int64, kind string, limit int) ([]service.IntelligenceDetection, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT d.id, d.target_id, d.group_id, d.model, d.kind, d.seed, d.question_count,
			d.correct_count, d.wrong_count, d.error_count, d.duration_ms, d.created_at, d.completed_at
		FROM intelligence_probe_detections d
		JOIN intelligence_probe_targets t ON t.id = d.target_id AND d.model = t.model
		WHERE d.target_id = $1 AND d.kind = $2 AND d.completed_at IS NOT NULL
		ORDER BY d.created_at DESC, d.id DESC
		LIMIT $3`, targetID, kind, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]service.IntelligenceDetection, 0, limit)
	for rows.Next() {
		detection, scanErr := scanIntelligenceDetection(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, *detection)
	}
	return out, rows.Err()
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
		SELECT a.id, a.run_id, a.target_id, r.model, a.html, a.html_bytes, a.has_svg, a.has_animation, a.created_at
		FROM intelligence_probe_artifacts a
		JOIN intelligence_probe_runs r ON r.id = a.run_id
		WHERE a.id = $1`, id,
	).Scan(&artifact.ID, &artifact.RunID, &artifact.TargetID, &artifact.Model, &artifact.HTML, &artifact.HTMLBytes, &artifact.HasSVG, &artifact.HasAnimation, &artifact.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, service.ErrIntelligenceArtifactNotFound
	}
	return artifact, err
}

func scanIntelligenceProbeRun(row interface{ Scan(...any) error }) (*service.IntelligenceProbeRun, error) {
	run := &service.IntelligenceProbeRun{}
	var firstToken sql.NullInt64
	var detectionID sql.NullInt64
	if err := row.Scan(
		&run.ID, &run.TargetID, &run.GroupID, &run.Model, &run.Kind, &run.QuestionID, &run.QuestionPrompt,
		&run.Outcome, &run.ErrorKind, &run.ErrorMessage, &run.AnswerText, &run.ExpectedAnswer,
		&run.RawResponse, &firstToken, &run.DurationMs, &detectionID, &run.CreatedAt,
	); err != nil {
		return nil, err
	}
	if firstToken.Valid {
		v := int(firstToken.Int64)
		run.FirstTokenMs = &v
	}
	// detection_id 可为 NULL（检测表上线前的历史行）：NULL 映射为 0。
	if detectionID.Valid {
		run.DetectionID = detectionID.Int64
	}
	return run, nil
}

func (r *intelligenceRepository) ListRecentIntelligenceProbeRuns(ctx context.Context, targetID int64, kind string, limit int) ([]service.IntelligenceProbeRun, error) {
	if limit <= 0 {
		limit = service.IntelligenceRecentWindow
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT r.id, r.target_id, r.group_id, r.model, r.kind, r.question_id, r.question_prompt, r.outcome, r.error_kind, r.error_message,
			r.answer_text, r.expected_answer, r.raw_response, r.first_token_ms, r.duration_ms, r.detection_id, r.created_at
		FROM intelligence_probe_runs r
		JOIN intelligence_probe_targets t ON t.id = r.target_id AND r.model = t.model
		WHERE r.target_id = $1 AND r.kind = $2
		ORDER BY r.created_at DESC, r.id DESC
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
		SELECT r.id, r.target_id, r.group_id, r.model, r.kind, r.question_id, r.question_prompt, r.outcome, r.error_kind, r.error_message,
			r.answer_text, r.expected_answer, r.raw_response, r.first_token_ms, r.duration_ms, r.detection_id, r.created_at
		FROM intelligence_probe_runs r
		JOIN intelligence_probe_targets t ON t.id = r.target_id AND r.model = t.model
		WHERE r.target_id = $1 AND r.kind = $2
		ORDER BY r.created_at DESC, r.id DESC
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
		SELECT COUNT(*), COUNT(*) FILTER (WHERE r.outcome = 'pass')
		FROM intelligence_probe_runs r
		JOIN intelligence_probe_targets t ON t.id = r.target_id AND r.model = t.model
		WHERE r.target_id = $1 AND r.kind = $2 AND r.created_at >= $3`, targetID, kind, since,
	).Scan(&stats.Total, &stats.Passed)
	return stats, err
}

func (r *intelligenceRepository) GetLatestIntelligenceAnimationArtifact(ctx context.Context, targetID int64) (*service.IntelligenceArtifactMeta, error) {
	meta := &service.IntelligenceArtifactMeta{}
	err := r.db.QueryRowContext(ctx, `
		SELECT a.id, a.run_id, a.created_at, r.outcome, a.has_svg, a.has_animation
		FROM intelligence_probe_artifacts a
		JOIN intelligence_probe_runs r ON r.id = a.run_id
		JOIN intelligence_probe_targets t ON t.id = a.target_id AND r.model = t.model
		WHERE a.target_id = $1
		ORDER BY a.created_at DESC, a.id DESC
		LIMIT 1`, targetID,
	).Scan(&meta.ID, &meta.RunID, &meta.CreatedAt, &meta.Outcome, &meta.HasSVG, &meta.HasAnimation)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return meta, err
}

func (r *intelligenceRepository) ListIntelligenceStatusProbeRuns(ctx context.Context, targetIDs []int64, kind string, limit int) (map[int64][]service.IntelligenceProbeRun, error) {
	out := map[int64][]service.IntelligenceProbeRun{}
	if len(targetIDs) == 0 {
		return out, nil
	}
	if limit <= 0 {
		limit = service.IntelligenceRecentWindow
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, target_id, group_id, model, kind, question_id, question_prompt, outcome, error_kind, error_message,
			first_token_ms, duration_ms, detection_id, created_at
		FROM (
			SELECT r.id, r.target_id, r.group_id, r.model, r.kind, r.question_id, r.question_prompt, r.outcome,
				r.error_kind, r.error_message, r.first_token_ms, r.duration_ms, r.detection_id, r.created_at,
				ROW_NUMBER() OVER (PARTITION BY r.target_id ORDER BY r.created_at DESC, r.id DESC) AS rn
			FROM intelligence_probe_runs r
			JOIN intelligence_probe_targets t ON t.id = r.target_id AND r.model = t.model
			WHERE r.target_id = ANY($1) AND r.kind = $2
		) ranked
		WHERE rn <= $3
		ORDER BY target_id ASC, created_at DESC, id DESC`, pq.Array(targetIDs), kind, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		run := service.IntelligenceProbeRun{}
		var firstToken sql.NullInt64
		var detectionID sql.NullInt64
		if scanErr := rows.Scan(
			&run.ID, &run.TargetID, &run.GroupID, &run.Model, &run.Kind, &run.QuestionID, &run.QuestionPrompt,
			&run.Outcome, &run.ErrorKind, &run.ErrorMessage, &firstToken, &run.DurationMs, &detectionID, &run.CreatedAt,
		); scanErr != nil {
			return nil, scanErr
		}
		if firstToken.Valid {
			v := int(firstToken.Int64)
			run.FirstTokenMs = &v
		}
		if detectionID.Valid {
			run.DetectionID = detectionID.Int64
		}
		out[run.TargetID] = append(out[run.TargetID], run)
	}
	return out, rows.Err()
}

func (r *intelligenceRepository) CountIntelligenceProbeDayStatsBatch(ctx context.Context, targetIDs []int64, kind string, since time.Time) (map[int64]service.IntelligenceProbeDayStats, error) {
	out := map[int64]service.IntelligenceProbeDayStats{}
	if len(targetIDs) == 0 {
		return out, nil
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT r.target_id, COUNT(*), COUNT(*) FILTER (WHERE r.outcome = 'pass')
		FROM intelligence_probe_runs r
		JOIN intelligence_probe_targets t ON t.id = r.target_id AND r.model = t.model
		WHERE r.target_id = ANY($1) AND r.kind = $2 AND r.created_at >= $3
		GROUP BY r.target_id`, pq.Array(targetIDs), kind, since)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var targetID int64
		var stats service.IntelligenceProbeDayStats
		if scanErr := rows.Scan(&targetID, &stats.Total, &stats.Passed); scanErr != nil {
			return nil, scanErr
		}
		out[targetID] = stats
	}
	return out, rows.Err()
}

func (r *intelligenceRepository) GetLatestIntelligenceAnimationArtifacts(ctx context.Context, targetIDs []int64) (map[int64]*service.IntelligenceArtifactMeta, error) {
	out := map[int64]*service.IntelligenceArtifactMeta{}
	if len(targetIDs) == 0 {
		return out, nil
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT DISTINCT ON (a.target_id)
			a.target_id, a.id, a.run_id, a.created_at, r.outcome, a.has_svg, a.has_animation
		FROM intelligence_probe_artifacts a
		JOIN intelligence_probe_runs r ON r.id = a.run_id
		JOIN intelligence_probe_targets t ON t.id = a.target_id AND r.model = t.model
		WHERE a.target_id = ANY($1)
		ORDER BY a.target_id, a.created_at DESC, a.id DESC`, pq.Array(targetIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var targetID int64
		meta := &service.IntelligenceArtifactMeta{}
		if scanErr := rows.Scan(&targetID, &meta.ID, &meta.RunID, &meta.CreatedAt, &meta.Outcome, &meta.HasSVG, &meta.HasAnimation); scanErr != nil {
			return nil, scanErr
		}
		out[targetID] = meta
	}
	return out, rows.Err()
}

func (r *intelligenceRepository) GetLatestIntelligenceProbeRuns(ctx context.Context, targetIDs []int64, kind string) (map[int64]*service.IntelligenceProbeRun, error) {
	out := map[int64]*service.IntelligenceProbeRun{}
	if len(targetIDs) == 0 {
		return out, nil
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT DISTINCT ON (r.target_id)
			r.id, r.target_id, r.group_id, r.model, r.kind, r.question_id, r.question_prompt, r.outcome,
			r.error_kind, r.error_message, r.first_token_ms, r.duration_ms, r.detection_id, r.created_at
		FROM intelligence_probe_runs r
		JOIN intelligence_probe_targets t ON t.id = r.target_id AND r.model = t.model
		WHERE r.target_id = ANY($1) AND r.kind = $2
		ORDER BY r.target_id, r.created_at DESC, r.id DESC`, pq.Array(targetIDs), kind)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		run := &service.IntelligenceProbeRun{}
		var firstToken sql.NullInt64
		var detectionID sql.NullInt64
		if scanErr := rows.Scan(
			&run.ID, &run.TargetID, &run.GroupID, &run.Model, &run.Kind, &run.QuestionID, &run.QuestionPrompt,
			&run.Outcome, &run.ErrorKind, &run.ErrorMessage, &firstToken, &run.DurationMs, &detectionID, &run.CreatedAt,
		); scanErr != nil {
			return nil, scanErr
		}
		if firstToken.Valid {
			v := int(firstToken.Int64)
			run.FirstTokenMs = &v
		}
		if detectionID.Valid {
			run.DetectionID = detectionID.Int64
		}
		out[run.TargetID] = run
	}
	return out, rows.Err()
}

func (r *intelligenceRepository) GetLatestIntelligenceAuditResults(ctx context.Context, targetIDs []int64) (map[int64]*service.IntelligenceAuditResult, error) {
	out := map[int64]*service.IntelligenceAuditResult{}
	if len(targetIDs) == 0 {
		return out, nil
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT DISTINCT ON (ar.target_id)
			ar.id, ar.target_id, ar.group_id, ar.model, ar.audit_id, ar.status, ar.iq_score, ar.iq_complete,
			ar.fingerprint_top_model, ar.fingerprint_state, ar.fingerprint_prob, ar.total_score,
			ar.integrity_score, ar.integrity_coverage, ar.scoring_version, ar.decision_status,
			ar.decision_reason, ar.error_message, ar.probes, ar.created_at
		FROM intelligence_audit_results ar
		JOIN intelligence_probe_targets t ON t.id = ar.target_id AND ar.model = t.model
		WHERE ar.target_id = ANY($1)
		ORDER BY ar.target_id, ar.created_at DESC, ar.id DESC`, pq.Array(targetIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		result, scanErr := scanIntelligenceAuditResult(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		if result != nil {
			out[result.TargetID] = result
		}
	}
	return out, rows.Err()
}

func (r *intelligenceRepository) GetLatestIntelligenceAuditJobs(ctx context.Context, targetIDs []int64) (map[int64]*service.IntelligenceAuditJob, error) {
	out := map[int64]*service.IntelligenceAuditJob{}
	if len(targetIDs) == 0 {
		return out, nil
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT DISTINCT ON (j.target_id)
			j.id, j.target_id, j.group_id, j.model, j.service_url, j.audit_id, j.poll_url, j.status, j.error_message,
			j.expires_at, j.key_fingerprint, j.created_at, j.updated_at, j.completed_at
		FROM intelligence_audit_jobs j
		JOIN intelligence_probe_targets t ON t.id = j.target_id AND j.model = t.model
		WHERE j.target_id = ANY($1)
		ORDER BY j.target_id, j.created_at DESC, j.id DESC`, pq.Array(targetIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		job, scanErr := scanIntelligenceAuditJob(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		if job != nil {
			out[job.TargetID] = job
		}
	}
	return out, rows.Err()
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
	// 超过 24 小时仍未收敛的活跃审计任务视为失效，避免永久占用轮询批次。
	if _, err := r.db.ExecContext(ctx, `
		UPDATE intelligence_audit_jobs
		SET status = 'unknown', error_message = '审计任务长时间未完成，已标记为未知',
			completed_at = clock_timestamp(), updated_at = clock_timestamp()
		WHERE completed_at IS NULL
			AND status IN ('submitting', 'queued', 'running')
			AND created_at < NOW() - INTERVAL '24 hours'`); err != nil {
		return err
	}
	if _, err := r.db.ExecContext(ctx, `DELETE FROM intelligence_probe_detections WHERE created_at < $1`, before); err != nil {
		return err
	}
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

// DisableExpiredIntelligenceProbeKeys marks expired internal probe API keys as
// disabled so they no longer linger as "active" rows; called periodically by
// the intelligence runner. Only touches keys owned by the reserved probe user.
func (r *intelligenceRepository) DisableExpiredIntelligenceProbeKeys(ctx context.Context) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `
		UPDATE api_keys k
		SET status = 'disabled', updated_at = NOW()
		FROM users u
		WHERE k.user_id = u.id
			AND LOWER(u.email) = LOWER($1) AND LOWER(u.username) = LOWER($2) AND u.notes = $3
			AND k.status = 'active' AND k.deleted_at IS NULL
			AND k.expires_at IS NOT NULL AND k.expires_at <= NOW()
		RETURNING k.key`,
		service.IntelligenceProbeUserEmail,
		service.IntelligenceProbeUsername,
		service.IntelligenceProbeUserMarker)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	keys := make([]string, 0)
	for rows.Next() {
		var key string
		if scanErr := rows.Scan(&key); scanErr != nil {
			return nil, scanErr
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}

func (r *intelligenceRepository) FindIntelligenceProbeAPIKey(ctx context.Context, groupID int64) (id int64, key string, expiresAt time.Time, found bool, err error) {
	err = r.db.QueryRowContext(ctx, `
		SELECT k.id, k.key, k.expires_at
		FROM api_keys k
		JOIN users u ON u.id = k.user_id
		WHERE LOWER(u.email) = LOWER($1) AND LOWER(u.username) = LOWER($2) AND u.notes = $3
			AND k.group_id = $4 AND k.name = $5
			AND k.status = 'active' AND k.deleted_at IS NULL
			AND k.expires_at IS NOT NULL AND k.expires_at > NOW()
		ORDER BY k.id DESC
		LIMIT 1`,
		service.IntelligenceProbeUserEmail,
		service.IntelligenceProbeUsername,
		service.IntelligenceProbeUserMarker,
		groupID,
		probeKeyName(groupID),
	).Scan(&id, &key, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", time.Time{}, false, nil
	}
	if err != nil {
		return 0, "", time.Time{}, false, err
	}
	return id, key, expiresAt, true, nil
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

// HasActiveIntelligenceAuditJob reports whether the target currently has an
// in-flight audit job for the same model, preventing duplicate submission when
// a slow submit overlaps with the next scheduler tick.
func (r *intelligenceRepository) HasActiveIntelligenceAuditJob(ctx context.Context, targetID int64, model string) (bool, error) {
	var exists bool
	err := r.db.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM intelligence_audit_jobs
			WHERE target_id = $1 AND model = $2
				AND status IN ('submitting', 'queued', 'running')
				AND completed_at IS NULL
		)`, targetID, model).Scan(&exists)
	return exists, err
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

func (r *intelligenceRepository) CountRecentIntelligenceAuditFailures(ctx context.Context, targetID int64, since time.Time) (int, error) {
	var count int
	err := r.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM intelligence_audit_jobs j
		JOIN intelligence_probe_targets t ON t.id = j.target_id AND j.model = t.model
		WHERE j.target_id = $1 AND j.status = 'error' AND j.created_at >= $2`, targetID, since).Scan(&count)
	return count, err
}

func (r *intelligenceRepository) GetLatestIntelligenceAuditJob(ctx context.Context, targetID int64) (*service.IntelligenceAuditJob, error) {
	row := r.db.QueryRowContext(ctx, `
		SELECT j.id, j.target_id, j.group_id, j.model, j.service_url, j.audit_id, j.poll_url, j.status, j.error_message,
			j.expires_at, j.key_fingerprint, j.created_at, j.updated_at, j.completed_at
		FROM intelligence_audit_jobs j
		JOIN intelligence_probe_targets t ON t.id = j.target_id AND j.model = t.model
		WHERE j.target_id = $1
		ORDER BY j.created_at DESC, j.id DESC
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

type intelligenceAuditResultQueryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func insertIntelligenceAuditResult(ctx context.Context, q intelligenceAuditResultQueryRower, result *service.IntelligenceAuditResult) error {
	if result == nil {
		return errors.New("audit result is required")
	}
	if result.Probes == nil {
		result.Probes = []service.IntelligenceAuditProbe{}
	}
	probesRaw, _ := json.Marshal(result.Probes)
	err := q.QueryRowContext(ctx, `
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

func (r *intelligenceRepository) InsertIntelligenceAuditResult(ctx context.Context, result *service.IntelligenceAuditResult) error {
	return insertIntelligenceAuditResult(ctx, r.db, result)
}

func (r *intelligenceRepository) SaveIntelligenceAuditResultAndBaseline(ctx context.Context, result *service.IntelligenceAuditResult, baseline *float64) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := insertIntelligenceAuditResult(ctx, tx, result); err != nil {
		return err
	}
	if baseline != nil {
		if _, err := tx.ExecContext(ctx, `
			UPDATE intelligence_probe_targets
			SET baseline_iq_score = $2, updated_at = clock_timestamp()
			WHERE id = $1`, result.TargetID, *baseline); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *intelligenceRepository) GetLatestIntelligenceAuditResult(ctx context.Context, targetID int64) (*service.IntelligenceAuditResult, error) {
	row := r.db.QueryRowContext(ctx, `
		SELECT ar.id, ar.target_id, ar.group_id, ar.model, ar.audit_id, ar.status, ar.iq_score, ar.iq_complete,
			ar.fingerprint_top_model, ar.fingerprint_state, ar.fingerprint_prob, ar.total_score,
			ar.integrity_score, ar.integrity_coverage, ar.scoring_version, ar.decision_status,
			ar.decision_reason, ar.error_message, ar.probes, ar.created_at
		FROM intelligence_audit_results ar
		JOIN intelligence_probe_targets t ON t.id = ar.target_id AND ar.model = t.model
		WHERE ar.target_id = $1
		ORDER BY ar.created_at DESC, ar.id DESC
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
		SELECT ar.iq_score FROM intelligence_audit_results ar
		JOIN intelligence_probe_targets t ON t.id = ar.target_id AND ar.model = t.model
		WHERE ar.target_id = $1 AND ar.iq_complete = true AND ar.iq_score IS NOT NULL
		ORDER BY ar.created_at DESC, ar.id DESC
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
