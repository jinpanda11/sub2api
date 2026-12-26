SET LOCAL lock_timeout = '5s';

-- Intelligence status targets: one row per (group, model) probe target.
CREATE TABLE IF NOT EXISTS intelligence_probe_targets (
    id                        BIGSERIAL PRIMARY KEY,
    group_id                  BIGINT       NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    model                     VARCHAR(160) NOT NULL,
    enabled                   BOOLEAN      NOT NULL DEFAULT true,
    interval_seconds          INTEGER      NOT NULL DEFAULT 600 CHECK (interval_seconds BETWEEN 60 AND 86400),
    animation_enabled         BOOLEAN      NOT NULL DEFAULT true,
    animation_interval_seconds INTEGER     NOT NULL DEFAULT 3600 CHECK (animation_interval_seconds BETWEEN 300 AND 604800),
    audit_enabled             BOOLEAN      NOT NULL DEFAULT true,
    audit_interval_seconds    INTEGER      NOT NULL DEFAULT 86400 CHECK (audit_interval_seconds BETWEEN 300 AND 2592000),
    audit_sections            JSONB        NOT NULL DEFAULT '["iq","fingerprint"]'::jsonb,
    audit_protocol            VARCHAR(16)  NOT NULL DEFAULT 'auto' CHECK (audit_protocol IN ('auto', 'chat', 'anthropic', 'openai')),
    audit_timeout_seconds     INTEGER      NOT NULL DEFAULT 360 CHECK (audit_timeout_seconds BETWEEN 10 AND 600),
    baseline_iq_score         DOUBLE PRECISION,
    last_probe_at             TIMESTAMPTZ,
    next_probe_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    last_animation_at         TIMESTAMPTZ,
    next_animation_at         TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    last_audit_at             TIMESTAMPTZ,
    next_audit_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    created_at                TIMESTAMPTZ  NOT NULL DEFAULT clock_timestamp(),
    updated_at                TIMESTAMPTZ  NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT intelligence_probe_targets_group_model_unique UNIQUE (group_id, model)
);

CREATE INDEX IF NOT EXISTS idx_intelligence_probe_targets_probe_due
    ON intelligence_probe_targets (next_probe_at, id)
    WHERE enabled = true;

CREATE INDEX IF NOT EXISTS idx_intelligence_probe_targets_animation_due
    ON intelligence_probe_targets (next_animation_at, id)
    WHERE enabled = true AND animation_enabled = true;

CREATE INDEX IF NOT EXISTS idx_intelligence_probe_targets_audit_due
    ON intelligence_probe_targets (next_audit_at, id)
    WHERE enabled = true AND audit_enabled = true;

CREATE INDEX IF NOT EXISTS idx_intelligence_probe_targets_group_id
    ON intelligence_probe_targets (group_id);

-- One row per lightweight probe attempt (reasoning or animation).
CREATE TABLE IF NOT EXISTS intelligence_probe_runs (
    id              BIGSERIAL PRIMARY KEY,
    target_id       BIGINT       NOT NULL REFERENCES intelligence_probe_targets(id) ON DELETE CASCADE,
    group_id        BIGINT       NOT NULL,
    model           VARCHAR(160) NOT NULL,
    kind            VARCHAR(16)  NOT NULL CHECK (kind IN ('reasoning', 'animation')),
    question_id     VARCHAR(64)  NOT NULL DEFAULT '',
    outcome         VARCHAR(16)  NOT NULL CHECK (outcome IN ('pass', 'wrong', 'error')),
    error_kind      VARCHAR(32)  NOT NULL DEFAULT '',
    error_message   TEXT         NOT NULL DEFAULT '',
    answer_text     TEXT         NOT NULL DEFAULT '',
    expected_answer VARCHAR(255) NOT NULL DEFAULT '',
    raw_response    TEXT         NOT NULL DEFAULT '',
    first_token_ms  INTEGER,
    duration_ms     INTEGER      NOT NULL DEFAULT 0,
    created_at      TIMESTAMPTZ  NOT NULL DEFAULT clock_timestamp()
);

CREATE INDEX IF NOT EXISTS idx_intelligence_probe_runs_target_kind_created
    ON intelligence_probe_runs (target_id, kind, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_intelligence_probe_runs_group_created
    ON intelligence_probe_runs (group_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_intelligence_probe_runs_created_at
    ON intelligence_probe_runs (created_at);

-- Sanitized animation HTML artifacts, kept separately from the run rows.
CREATE TABLE IF NOT EXISTS intelligence_probe_artifacts (
    id            BIGSERIAL PRIMARY KEY,
    run_id        BIGINT      NOT NULL REFERENCES intelligence_probe_runs(id) ON DELETE CASCADE,
    target_id     BIGINT      NOT NULL REFERENCES intelligence_probe_targets(id) ON DELETE CASCADE,
    html          TEXT        NOT NULL,
    html_bytes    INTEGER     NOT NULL DEFAULT 0,
    has_svg       BOOLEAN     NOT NULL DEFAULT false,
    has_animation BOOLEAN     NOT NULL DEFAULT false,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT intelligence_probe_artifacts_run_id_unique UNIQUE (run_id)
);

CREATE INDEX IF NOT EXISTS idx_intelligence_probe_artifacts_target_created
    ON intelligence_probe_artifacts (target_id, created_at DESC);

-- Chanshui audit lifecycle (submitted -> queued/running -> done/partial, or unknown/error).
CREATE TABLE IF NOT EXISTS intelligence_audit_jobs (
    id              BIGSERIAL PRIMARY KEY,
    target_id       BIGINT       NOT NULL REFERENCES intelligence_probe_targets(id) ON DELETE CASCADE,
    group_id        BIGINT       NOT NULL,
    model           VARCHAR(160) NOT NULL,
    service_url     TEXT         NOT NULL DEFAULT '',
    audit_id        VARCHAR(128) NOT NULL DEFAULT '',
    poll_url        TEXT         NOT NULL DEFAULT '',
    status          VARCHAR(24)  NOT NULL DEFAULT 'submitting'
                    CHECK (status IN ('submitting', 'queued', 'running', 'done', 'partial', 'unknown', 'error')),
    error_message   TEXT         NOT NULL DEFAULT '',
    expires_at      BIGINT       NOT NULL DEFAULT 0,
    key_fingerprint VARCHAR(64)  NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ  NOT NULL DEFAULT clock_timestamp(),
    updated_at      TIMESTAMPTZ  NOT NULL DEFAULT clock_timestamp(),
    completed_at    TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_intelligence_audit_jobs_target_created
    ON intelligence_audit_jobs (target_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_intelligence_audit_jobs_active
    ON intelligence_audit_jobs (status, created_at)
    WHERE status IN ('submitting', 'queued', 'running');

-- Normalized result snapshot from a completed chanshui audit.
CREATE TABLE IF NOT EXISTS intelligence_audit_results (
    id                     BIGSERIAL PRIMARY KEY,
    target_id              BIGINT       NOT NULL REFERENCES intelligence_probe_targets(id) ON DELETE CASCADE,
    group_id               BIGINT       NOT NULL,
    model                  VARCHAR(160) NOT NULL,
    audit_id               VARCHAR(128) NOT NULL,
    status                 VARCHAR(24)  NOT NULL DEFAULT '',
    iq_score               INTEGER,
    iq_complete            BOOLEAN      NOT NULL DEFAULT false,
    fingerprint_top_model  VARCHAR(160) NOT NULL DEFAULT '',
    fingerprint_state      VARCHAR(24)  NOT NULL DEFAULT 'unknown',
    fingerprint_prob       DOUBLE PRECISION,
    total_score            INTEGER,
    integrity_score        INTEGER,
    integrity_coverage     DOUBLE PRECISION,
    scoring_version        VARCHAR(64)  NOT NULL DEFAULT '',
    decision_status        VARCHAR(24)  NOT NULL DEFAULT 'unknown',
    decision_reason        TEXT         NOT NULL DEFAULT '',
    error_message          TEXT         NOT NULL DEFAULT '',
    probes                 JSONB        NOT NULL DEFAULT '[]'::jsonb,
    created_at             TIMESTAMPTZ  NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT intelligence_audit_results_audit_id_unique UNIQUE (audit_id)
);

CREATE INDEX IF NOT EXISTS idx_intelligence_audit_results_target_created
    ON intelligence_audit_results (target_id, created_at DESC);
