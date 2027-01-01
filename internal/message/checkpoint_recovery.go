package message

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/example-git/crux/internal/db"
	"github.com/example-git/crux/internal/session"
)

// RecoverMissingCheckpoints repairs older branches and rollbacks before the
// workspace publishes session state. Healthy sessions need no transcript read.
func RecoverMissingCheckpoints(ctx context.Context, conn *sql.DB) error {
	rows, err := conn.QueryContext(ctx, `SELECT DISTINCT m.session_id FROM messages m
		JOIN sessions s ON s.id = m.session_id
		WHERE m.is_summary_message = 1 AND coalesce(s.summary_message_id, '') = ''`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if err := recoverCheckpoint(ctx, conn, id); err != nil {
			return fmt.Errorf("recovering session %s: %w", id, err)
		}
	}
	return nil
}

func recoverCheckpoint(ctx context.Context, conn *sql.DB, id string) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	reader := service{q: db.New(tx)}
	history, err := reader.List(ctx, id)
	if err != nil {
		return err
	}
	var repaired session.Session
	RepairPrefixContext(&repaired, history)
	if repaired.SummaryMessageID == "" {
		return nil
	}
	_, err = tx.ExecContext(ctx, `UPDATE sessions SET summary_message_id = ?, summary_cut_message_id = nullif(?, ''),
		prev_summary_message_id = nullif(?, ''), prev_summary_cut_message_id = nullif(?, ''),
		prompt_tokens = ?, completion_tokens = 0, unseen_local_tokens = 0, estimated_usage = 1
		WHERE id = ? AND coalesce(summary_message_id, '') = ''`,
		repaired.SummaryMessageID, repaired.SummaryCutMessageID, repaired.PrevSummaryMessageID,
		repaired.PrevSummaryCutMessageID, repaired.PromptTokens, id)
	if err != nil {
		return err
	}
	return tx.Commit()
}
