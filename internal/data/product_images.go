package data

import (
	"context"
	"database/sql"
	"strconv"
)

const imageVisibility = ` FROM product_images AS p JOIN items AS i ON i.id=p.item_id
WHERE i.list_id=? AND i.surprise=0 AND i.deleted=0 AND i.image='' AND i.link=p.link`

func (s *Store) PrepareProductImages(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS product_images (
item_id INTEGER PRIMARY KEY REFERENCES items(id), link TEXT NOT NULL,
jpeg BLOB NOT NULL CHECK(length(jpeg) BETWEEN 1 AND 131072))`)
	return err
}

func (s *Store) AddRequestWithImage(ctx context.Context, v Identity, list int64, r Request, jpeg []byte) (OwnerItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, user, err := s.writable(ctx, v, list, true)
	if err != nil {
		return OwnerItem{}, err
	}
	if r.Link == "" || r.Image != "" || len(jpeg) == 0 || len(jpeg) > 128<<10 {
		return OwnerItem{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return OwnerItem{}, err
	}
	defer tx.Rollback()
	item, err := s.insert(ctx, tx, list, user, r, false)
	if err != nil {
		return OwnerItem{}, err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO product_images(item_id,link,jpeg)
SELECT ?,?,? WHERE (SELECT count(*) FROM product_images)<256`, item.ID, r.Link, jpeg)
	if err = changed(result, err); err != nil {
		if err == ErrMissing {
			return OwnerItem{}, ErrProductImageCapacity
		}
		return OwnerItem{}, err
	}
	return item, tx.Commit()
}

func (s *Store) ProductImageIDs(ctx context.Context, v Identity, list int64) (map[string]bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, _, err := s.access(ctx, v, list); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT p.item_id`+imageVisibility, list)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := map[string]bool{}
	for rows.Next() {
		var item int64
		if err := rows.Scan(&item); err != nil {
			return nil, err
		}
		found[strconv.FormatInt(item, 10)] = true
	}
	return found, rows.Err()
}

func (s *Store) ProductImage(ctx context.Context, v Identity, list, item int64) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, _, err := s.access(ctx, v, list); err != nil {
		return nil, err
	}
	var jpeg []byte
	err := s.db.QueryRowContext(ctx, `SELECT p.jpeg`+imageVisibility+` AND p.item_id=?`, list, item).Scan(&jpeg)
	if err == sql.ErrNoRows {
		return nil, ErrMissing
	}
	return jpeg, err
}
