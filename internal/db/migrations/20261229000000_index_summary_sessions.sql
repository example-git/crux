-- +goose Up
CREATE INDEX idx_messages_summary_sessions ON messages(session_id) WHERE is_summary_message = 1;

-- +goose Down
DROP INDEX idx_messages_summary_sessions;
