-- 操作键永久保留，副本元数据和最终回执同事务提交。
BEGIN;

CREATE TABLE IF NOT EXISTS node_copy_tasks (
    actor_id text NOT NULL,
    operation_id uuid NOT NULL,
    request_hash text NOT NULL,
    source_library_id bigint NOT NULL,
    target_library_id bigint NOT NULL,
    source_node_id bigint NOT NULL,
    parent_id bigint NOT NULL,
    display_name text NOT NULL DEFAULT '',
    state text NOT NULL DEFAULT 'running' CHECK (state IN ('running', 'completed', 'failed')),
    total_files integer NOT NULL DEFAULT 0,
    completed_files integer NOT NULL DEFAULT 0,
    total_bytes bigint NOT NULL DEFAULT 0,
    transferred_bytes bigint NOT NULL DEFAULT 0,
    result jsonb,
    error_message text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    PRIMARY KEY (actor_id, operation_id)
);
CREATE INDEX IF NOT EXISTS ix_node_copy_tasks_actor_created ON node_copy_tasks (actor_id, created_at DESC);
COMMIT;
