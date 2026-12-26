SET LOCAL lock_timeout = '5s';

-- Persist the actual prompt sent for each probe so users can verify what the
-- model was asked; existing rows fall back to the built-in question bank.
ALTER TABLE intelligence_probe_runs
    ADD COLUMN IF NOT EXISTS question_prompt TEXT NOT NULL DEFAULT '';
