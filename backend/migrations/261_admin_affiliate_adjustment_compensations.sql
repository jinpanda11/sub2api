-- 管理员余额调整后的返利入账/追回补偿任务队列。
--
-- 背景：UpdateUserBalance 先原子调整余额并落库调整记录（adjustmentID），再执行
-- 返利入账（add）或追回（clawback）。返利步骤失败时余额调整不可回滚，且不能返回
-- 错误诱发管理员重试（重试会再次 AdjustBalance）。因此失败时写入本表，由后台
-- runner 定期幂等重放；返利操作本身以 adjustmentID 幂等（admin_recharge_lots 唯一索引
-- / advisory lock + event_key 唯一索引）。
--
-- adjustment_id = 0 表示调整记录（redeem_codes）创建失败、无法关联批次的降级任务。

CREATE TABLE IF NOT EXISTS admin_affiliate_adjustment_compensations (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    adjustment_id BIGINT NOT NULL DEFAULT 0,
    kind VARCHAR(16) NOT NULL CHECK (kind IN ('accrue', 'clawback')),
    amount DECIMAL(20,8) NOT NULL,
    status VARCHAR(16) NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'done', 'failed')),
    attempts INT NOT NULL DEFAULT 0,
    last_error TEXT NOT NULL DEFAULT '',
    next_retry_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 同一 adjustmentID 同一类型只排队一次（adjustment_id=0 的降级任务不参与唯一约束）。
CREATE UNIQUE INDEX IF NOT EXISTS idx_aaac_adjustment_kind
    ON admin_affiliate_adjustment_compensations(adjustment_id, kind)
    WHERE adjustment_id > 0;

CREATE INDEX IF NOT EXISTS idx_aaac_pending_due
    ON admin_affiliate_adjustment_compensations(next_retry_at, id)
    WHERE status = 'pending';
