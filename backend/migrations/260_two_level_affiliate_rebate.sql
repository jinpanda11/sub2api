-- 二级邀请返利与返利追回（clawback）
-- 1) user_affiliate_ledger 增加层级、二级中间邀请人、来源标识与追回幂等键。
-- 2) user_affiliates 增加累计已扣回返利。
-- 3) 管理员充值批次表用于管理员扣减余额时按 FIFO 追回对应返利。

SET LOCAL lock_timeout = '5s';

ALTER TABLE user_affiliate_ledger
    ADD COLUMN IF NOT EXISTS rebate_level SMALLINT NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS via_user_id BIGINT NULL REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS source_type VARCHAR(32) NOT NULL DEFAULT 'legacy',
    ADD COLUMN IF NOT EXISTS source_ref_id BIGINT NULL,
    ADD COLUMN IF NOT EXISTS event_key VARCHAR(128) NULL;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conname = 'chk_ual_rebate_level'
          AND conrelid = 'user_affiliate_ledger'::regclass
    ) THEN
        ALTER TABLE user_affiliate_ledger
            ADD CONSTRAINT chk_ual_rebate_level
            CHECK (action NOT IN ('accrue', 'clawback') OR rebate_level IN (1, 2));
    END IF;
END $$;

COMMENT ON COLUMN user_affiliate_ledger.rebate_level IS '返利层级：1=一级直推，2=二级间接邀请；非 accrue/clawback 流水固定为 1';
COMMENT ON COLUMN user_affiliate_ledger.via_user_id IS '二级返利的中间邀请人 P；一级为 NULL';
COMMENT ON COLUMN user_affiliate_ledger.source_type IS '来源类型：payment_order|redeem_code|admin_balance|legacy；legacy 为升级前历史流水，不参与追回';
COMMENT ON COLUMN user_affiliate_ledger.source_ref_id IS '来源引用 ID：兑换码/管理员余额调整记录等；支付订单使用 source_order_id';
COMMENT ON COLUMN user_affiliate_ledger.event_key IS '追回等事件的幂等键（追回流水使用）';

CREATE INDEX IF NOT EXISTS idx_ual_user_level_time
    ON user_affiliate_ledger(user_id, rebate_level, created_at)
    WHERE action IN ('accrue', 'clawback');

CREATE UNIQUE INDEX IF NOT EXISTS idx_ual_clawback_event_key
    ON user_affiliate_ledger(event_key)
    WHERE action = 'clawback' AND event_key IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_ual_source_ref
    ON user_affiliate_ledger(source_type, source_ref_id, source_user_id)
    WHERE action IN ('accrue', 'clawback') AND source_ref_id IS NOT NULL;

ALTER TABLE user_affiliates
    ADD COLUMN IF NOT EXISTS aff_clawed_back_quota DECIMAL(20,8) NOT NULL DEFAULT 0;

COMMENT ON COLUMN user_affiliates.aff_clawed_back_quota IS '累计已扣回的返利金额（正值累计）';

CREATE TABLE IF NOT EXISTS user_affiliate_admin_recharge_lots (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    adjustment_id BIGINT NOT NULL,
    amount DECIMAL(20,8) NOT NULL,
    remaining_amount DECIMAL(20,8) NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_uaarl_adjustment_id
    ON user_affiliate_admin_recharge_lots(adjustment_id);

CREATE INDEX IF NOT EXISTS idx_uaarl_user_fifo
    ON user_affiliate_admin_recharge_lots(user_id, created_at, id);

COMMENT ON TABLE user_affiliate_admin_recharge_lots IS '管理员充值返利批次，用于管理员扣减余额时按 FIFO 追回返利';
COMMENT ON COLUMN user_affiliate_admin_recharge_lots.adjustment_id IS '对应管理员余额调整记录（redeem_codes.id）';
COMMENT ON COLUMN user_affiliate_admin_recharge_lots.amount IS '该批次原管理员增加余额金额';
COMMENT ON COLUMN user_affiliate_admin_recharge_lots.remaining_amount IS '该批次剩余未被管理员扣减冲回的金额';
