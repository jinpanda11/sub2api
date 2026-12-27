-- 动画题短退避重试的持久化标记。
--
-- 动画题 timeout 失败后安排一次 90 秒短退避重试（而不是等待整个 animation_interval_seconds）。
-- 此前用"最近一条 run 是否 timeout"推导会粘住：第二次及以后的 timeout 都不再短退避。
-- 改为在目标行上持久化 animation_retry_pending：调度短退避时置 true，任何一次动画探测
-- 执行完成后清零（无论结果），重启后语义一致。手动触发/配置更新也会清除残留标记。

ALTER TABLE intelligence_probe_targets
    ADD COLUMN IF NOT EXISTS animation_retry_pending BOOLEAN NOT NULL DEFAULT FALSE;

COMMENT ON COLUMN intelligence_probe_targets.animation_retry_pending IS
    '下一次动画探测是否为 timeout 后的短退避重试（执行完成或手动触发后清零）';
