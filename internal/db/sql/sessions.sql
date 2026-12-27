-- name: CreateSession :one
INSERT INTO sessions (
    id,
    parent_session_id,
    forked_from_session_id,
    title,
    message_count,
    prompt_tokens,
    completion_tokens,
    cost,
    summary_message_id,
    mode,
    plan,
    updated_at,
    created_at
) VALUES (
    ?,
    ?,
    ?,
    ?,
    ?,
    ?,
    ?,
    ?,
    null,
    'default',
    '',
    strftime('%s', 'now'),
    strftime('%s', 'now')
) RETURNING *;

-- name: GetSessionByID :one
SELECT *
FROM sessions
WHERE id = ? LIMIT 1;

-- name: GetLastSession :one
SELECT *
FROM sessions
WHERE archived = 0
ORDER BY updated_at DESC
LIMIT 1;

-- name: ListSessions :many
SELECT *
FROM sessions
WHERE parent_session_id is NULL AND archived = 0
ORDER BY updated_at DESC;

-- name: ListArchivedSessions :many
SELECT *
FROM sessions
WHERE parent_session_id is NULL AND archived = 1
ORDER BY updated_at DESC;

-- name: ListChildSessions :many
SELECT *
FROM sessions
WHERE parent_session_id = ?
ORDER BY created_at ASC, id ASC;

-- name: SetSessionArchived :one
UPDATE sessions
SET archived = ?
WHERE id = ?
RETURNING *;

-- name: UpdateSession :one
UPDATE sessions
SET
    title = ?,
    prompt_tokens = ?,
    completion_tokens = ?,
    summary_message_id = ?,
    summary_cut_message_id = ?,
    prev_summary_message_id = ?,
    prev_summary_cut_message_id = ?,
    cost = ?,
    todos = ?,
    estimated_usage = ?,
    unseen_local_tokens = ?,
    model = ?,
    provider = ?
WHERE id = ?
RETURNING *;

-- name: SetSessionPlanState :exec
UPDATE sessions
SET
    mode = ?,
    plan = ?,
    updated_at = strftime('%s', 'now')
WHERE id = ?;

-- name: SetSessionAnalysisEffort :exec
UPDATE sessions
SET
    analysis_effort = ?,
    updated_at = strftime('%s', 'now')
WHERE id = ?;

-- name: UpdateSessionTitleAndCost :exec
UPDATE sessions
SET
    title = ?,
    cost = cost + ?,
    updated_at = strftime('%s', 'now')
WHERE id = ?;

-- name: UpdateSessionCompaction :one
UPDATE sessions
SET
    prev_summary_message_id = summary_message_id,
    prev_summary_cut_message_id = summary_cut_message_id,
    summary_message_id = ?,
    summary_cut_message_id = ?,
    prompt_tokens = ?,
    completion_tokens = ?,
    cost = ?,
    estimated_usage = ?,
    unseen_local_tokens = 0
WHERE id = ?
RETURNING *;


-- name: RenameSession :exec
UPDATE sessions
SET
    title = ?
WHERE id = ?;

-- name: DeleteSession :exec
DELETE FROM sessions
WHERE id = ?;
