-- +goose Up
CREATE TABLE webhook_subscriptions (
    project_id UUID PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
    id UUID UNIQUE NOT NULL DEFAULT gen_random_uuid(),
    endpoint TEXT NOT NULL
);

CREATE TABLE webhook_events (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    subscription_id UUID NOT NULL REFERENCES webhook_subscriptions(id) ON DELETE CASCADE,
    execution_id UUID,
    UNIQUE (subscription_id, execution_id),
    kind TEXT NOT NULL,
    resource TEXT NOT NULL,
    summary TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    next_attempt TIMESTAMPTZ DEFAULT clock_timestamp(),
    attempts INTEGER[] NOT NULL DEFAULT '{}'
);
CREATE INDEX webhook_due ON webhook_events(next_attempt) WHERE next_attempt IS NOT NULL;
CREATE INDEX webhook_history ON webhook_events(subscription_id, created_at DESC);

-- +goose StatementBegin
CREATE FUNCTION enqueue_failure() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.outcome = 'failed' AND OLD.outcome <> NEW.outcome
        AND (NEW.action LIKE 'worker.deploy:%' OR NEW.action = 'worker.activate'
             OR NEW.action LIKE 'container.create:%' OR NEW.action LIKE 'container.update:%') THEN
        INSERT INTO webhook_events(subscription_id,kind,resource,summary)
        SELECT id,'deployment.failed',
            CASE WHEN NEW.action = 'worker.activate' THEN NEW.idempotency_key ELSE NEW.action END,
            '部署在 ' || NEW.phase || ' 阶段失败'
        FROM webhook_subscriptions WHERE project_id = NEW.project_id;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER notify_failure AFTER UPDATE OF outcome ON operations
FOR EACH ROW EXECUTE FUNCTION enqueue_failure();

-- +goose Down
DROP TRIGGER notify_failure ON operations;
DROP FUNCTION enqueue_failure();
DROP TABLE webhook_events;
DROP TABLE webhook_subscriptions;
