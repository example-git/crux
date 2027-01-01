package db

import "context"

// VisitMessagesBySession streams the same ordered snapshot as ListMessagesBySession.
func (q *Queries) VisitMessagesBySession(ctx context.Context, sessionID string, visit func(Message) error) error {
	rows, err := q.query(ctx, q.listMessagesBySessionStmt, listMessagesBySession, sessionID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.SessionID, &m.Role, &m.Parts, &m.Model, &m.CreatedAt,
			&m.UpdatedAt, &m.FinishedAt, &m.Provider, &m.IsSummaryMessage, &m.SubmissionID,
			&m.RunID, &m.ItemID); err != nil {
			return err
		}
		if err := visit(m); err != nil {
			return err
		}
	}
	return rows.Err()
}
