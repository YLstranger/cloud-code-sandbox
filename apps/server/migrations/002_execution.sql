-- +goose Up
CREATE TABLE runners (
    id text PRIMARY KEY,
    capacity integer NOT NULL CHECK (capacity > 0),
    last_seen_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE TABLE runs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    idempotency_key text NOT NULL,
    request_hash bytea NOT NULL,
    UNIQUE (owner_id, idempotency_key),
    -- Keep the lineage even when the original snapshot expires.
    retry_of_run_id uuid,
    snapshot jsonb,
    output_limit int NOT NULL CHECK (output_limit > 0),
    status text NOT NULL DEFAULT 'queued' CHECK (status IN
        ('queued', 'starting', 'running', 'succeeded', 'failed', 'cancelled', 'timed_out', 'lost')),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    started_at timestamptz,
    finished_at timestamptz,
    exit_code integer,
    reason text NOT NULL DEFAULT '',
    cancel_requested boolean NOT NULL DEFAULT false,
    truncated boolean NOT NULL DEFAULT false,
    output_incomplete boolean NOT NULL DEFAULT false,
    last_seq bigint NOT NULL DEFAULT 1,
    last_chunk bigint NOT NULL DEFAULT 0,
    output_bytes integer NOT NULL DEFAULT 0 CHECK (output_bytes BETWEEN 0 AND output_limit),
    runner_id text REFERENCES runners(id),
    lease_token uuid,
    lease_until timestamptz,
    recovering boolean NOT NULL DEFAULT false,
    sandbox_id text NOT NULL DEFAULT '',
    -- Queued runs own no execution resources. A claim reserves capacity until cleanup.
    cleaned boolean NOT NULL DEFAULT true,
    CHECK ((finished_at IS NULL) = (status IN ('queued', 'starting', 'running'))),
    CHECK (cleaned OR (runner_id IS NOT NULL AND lease_token IS NOT NULL AND lease_until IS NOT NULL)),
    CHECK (snapshot IS NOT NULL OR (finished_at IS NOT NULL AND cleaned))
);

CREATE INDEX runs_history ON runs (workspace_id, created_at DESC, id DESC) WHERE snapshot IS NOT NULL;
CREATE INDEX runs_queue ON runs (created_at, id) WHERE status = 'queued';
CREATE INDEX runs_active_owner ON runs (owner_id) WHERE NOT cleaned;
CREATE INDEX runs_active_node ON runs (runner_id, lease_until) WHERE NOT cleaned;
CREATE INDEX runs_retention ON runs (finished_at) WHERE cleaned AND snapshot IS NOT NULL;

CREATE TABLE run_events (
    run_id uuid NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
    seq bigint NOT NULL,
    type text NOT NULL CHECK (type IN ('stdout', 'stderr', 'status')),
    data text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    chunk bigint,
    PRIMARY KEY (run_id, seq),
    UNIQUE (run_id, chunk),
    CHECK ((type = 'status') = (chunk IS NULL))
);

-- +goose Down
DROP TABLE run_events;
DROP TABLE runs;
DROP TABLE runners;
