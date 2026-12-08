-- Add per-group OpenAI acceleration-tier allowlists and disabled-tier handling.
-- Default to priority and downgrade requests that select a disallowed tier.
-- Backfill ultrafast only when creating the allowlist, preserving later edits.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = current_schema()
          AND table_name = 'groups'
          AND column_name = 'openai_fast_allowed_tiers'
    ) THEN
        ALTER TABLE groups
            ADD COLUMN openai_fast_allowed_tiers JSONB NOT NULL DEFAULT '["priority"]'::jsonb;
        UPDATE groups
            SET openai_fast_allowed_tiers = '["priority","ultrafast"]'::jsonb
            WHERE openai_fast_policy = 'force_ultrafast';
    END IF;
END $$;

ALTER TABLE groups
    ADD COLUMN IF NOT EXISTS openai_fast_disallowed_action VARCHAR(20) NOT NULL DEFAULT 'downgrade';

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'groups_openai_fast_disallowed_action_check'
    ) THEN
        ALTER TABLE groups
            ADD CONSTRAINT groups_openai_fast_disallowed_action_check
            CHECK (openai_fast_disallowed_action IN ('block', 'downgrade', 'filter'));
    END IF;
END $$;

COMMENT ON COLUMN groups.openai_fast_allowed_tiers IS
    'OpenAI acceleration tiers allowed for this group (priority / ultrafast). Defaults to priority and does not affect standard requests.';
COMMENT ON COLUMN groups.openai_fast_disallowed_action IS
    'Action for a disallowed group tier: downgrade to priority or standard, block the request, or filter the tier and use standard mode.';
