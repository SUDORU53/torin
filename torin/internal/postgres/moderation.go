package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/torin/torin/internal/storage"
)

// ModerationRepo implements storage.ModerationRepository.
type ModerationRepo struct{ pool *Pool }

// CreateCaseWithStrike inserts the case (and strike, if any) atomically.
// Idempotency rests on the case_ref UNIQUE constraint (database.md §5):
// ON CONFLICT DO NOTHING plus a RETURNING clause lets us detect redelivery
// without a separate SELECT.
func (r *ModerationRepo) CreateCaseWithStrike(ctx context.Context, c storage.Case, s *storage.Strike) (bool, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }() // no-op after Commit

	if err := ensureGuild(ctx, tx, c.GuildID, ""); err != nil {
		return false, err
	}
	if err := ensureUser(ctx, tx, c.UserID, "user"); err != nil {
		return false, err
	}

	var caseID int64
	err = tx.QueryRow(ctx, `
INSERT INTO moderation_cases (case_ref, guild_id, user_id, moderator_id, action, reason, severity, source, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (case_ref) DO NOTHING
RETURNING id
`, c.CaseRef, c.GuildID, c.UserID, c.ModeratorID, string(c.Action), c.Reason, c.Severity, string(c.Source), c.ExpiresAt).
		Scan(&caseID)

	if errors.Is(err, pgx.ErrNoRows) {
		// case_ref already existed: this decision was already handled.
		return false, nil
	}
	if err != nil {
		return false, err
	}

	if s != nil {
		_, err = tx.Exec(ctx, `
INSERT INTO strikes (case_ref, guild_id, user_id, violation_type, severity, expires_at)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (case_ref) DO NOTHING
`, s.CaseRef, s.GuildID, s.UserID, s.ViolationType, s.Severity, s.ExpiresAt)
		if err != nil {
			return false, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// ActiveStrikeCount is the hottest moderation read: how many non-expired
// strikes the user currently holds in the guild (plan §11).
func (r *ModerationRepo) ActiveStrikeCount(ctx context.Context, guildID, userID int64) (int, error) {
	var n int
	err := r.pool.QueryRow(ctx, `
SELECT COUNT(*) FROM strikes
WHERE guild_id = $1 AND user_id = $2 AND expires_at > now()
`, guildID, userID).Scan(&n)
	return n, err
}

// ExpireStrikes physically removes strikes past expiresBefore, in bounded
// batches (database.md §6) so cleanup never holds long locks. Only strike
// memory is pruned — moderation_cases/audit_logs history is untouched
// (ADR-006). Autonomous scheduling of this call lands in Phase 9.
func (r *ModerationRepo) ExpireStrikes(ctx context.Context, expiresBefore time.Time, limit int) (int64, error) {
	tag, err := r.pool.Exec(ctx, `
DELETE FROM strikes
WHERE id IN (
    SELECT id FROM strikes WHERE expires_at < $1 ORDER BY id LIMIT $2
)`, expiresBefore, limit)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
