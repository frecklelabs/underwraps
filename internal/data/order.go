package data

import (
	"context"
	"database/sql"
)

func (s *Store) MoveRequest(ctx context.Context, caller Identity, list, item, target int64, after bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, _, err := s.writable(ctx, caller, list, true); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	position := func(id int64) (int, error) {
		var rank int
		err := tx.QueryRowContext(ctx, `SELECT priority FROM items WHERE list_id=? AND id=? AND surprise=0 AND deleted=0`, list, id).Scan(&rank)
		if err == sql.ErrNoRows {
			return 0, ErrMissing
		}
		return rank, err
	}
	from, err := position(item)
	if err != nil {
		return err
	}
	to, err := position(target)
	if err != nil {
		return err
	}
	if item == target {
		return nil
	}
	if from < to && !after {
		to--
	} else if from > to && after {
		to++
	}
	if from == to {
		return nil
	}
	shift := 1
	if from < to {
		shift = -1
	}
	_, err = tx.ExecContext(ctx, `UPDATE items SET priority=CASE WHEN id=? THEN ? ELSE priority+? END
WHERE list_id=? AND surprise=0 AND priority BETWEEN ? AND ?`, item, to, shift, list, min(from, to), max(from, to))
	if err != nil {
		return err
	}
	return tx.Commit()
}
