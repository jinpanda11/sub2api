-- Smart routing: ordered route groups for an API key, with group_id kept as the primary group.
ALTER TABLE api_keys ADD COLUMN IF NOT EXISTS smart_routing_enabled BOOLEAN NOT NULL DEFAULT FALSE;

COMMENT ON COLUMN api_keys.smart_routing_enabled IS 'Whether smart routing across ordered route groups is enabled';

CREATE TABLE IF NOT EXISTS api_key_route_groups (
    id          BIGSERIAL PRIMARY KEY,
    api_key_id  BIGINT NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE,
    group_id    BIGINT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    priority    INT NOT NULL DEFAULT 0,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (api_key_id, group_id)
);

CREATE INDEX IF NOT EXISTS idx_api_key_route_groups_api_key_priority ON api_key_route_groups(api_key_id, priority);
CREATE INDEX IF NOT EXISTS idx_api_key_route_groups_group_id ON api_key_route_groups(group_id);
