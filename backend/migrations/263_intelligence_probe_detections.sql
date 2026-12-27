-- 推理检测改为"一次检测做 N 道题"：新增检测聚合表，并把单题明细挂到检测下。
--
-- intelligence_probe_detections 一次检测一行（X/50 的聚合），intelligence_probe_runs
-- 增加 detection_id 外键指向检测；删除目标或清理保留期时级联删除，保证聚合与明细一致。

CREATE TABLE IF NOT EXISTS intelligence_probe_detections (
    id BIGSERIAL PRIMARY KEY,
    target_id BIGINT NOT NULL REFERENCES intelligence_probe_targets(id) ON DELETE CASCADE,
    group_id BIGINT NOT NULL,
    model TEXT NOT NULL DEFAULT '',
    kind TEXT NOT NULL DEFAULT 'reasoning',
    seed BIGINT NOT NULL DEFAULT 0,
    question_count INT NOT NULL DEFAULT 0,
    correct_count INT NOT NULL DEFAULT 0,
    wrong_count INT NOT NULL DEFAULT 0,
    error_count INT NOT NULL DEFAULT 0,
    duration_ms BIGINT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    completed_at TIMESTAMPTZ NULL
);

CREATE INDEX IF NOT EXISTS idx_ipd_target_created
    ON intelligence_probe_detections(target_id, created_at DESC);

ALTER TABLE intelligence_probe_runs
    ADD COLUMN IF NOT EXISTS detection_id BIGINT NULL
    REFERENCES intelligence_probe_detections(id) ON DELETE CASCADE;

CREATE INDEX IF NOT EXISTS idx_ipr_detection
    ON intelligence_probe_runs(detection_id)
    WHERE detection_id IS NOT NULL;

COMMENT ON TABLE intelligence_probe_detections IS '推理检测聚合：一次检测一批题目及答对数量（correct_count/question_count）';
COMMENT ON COLUMN intelligence_probe_runs.detection_id IS '所属检测轮 ID；NULL 表示检测表上线前的历史单题记录';
