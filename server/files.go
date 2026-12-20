package main

import (
	"context"
	"database/sql"
	"errors"
)

// putFile stores one version of a photo. Width 0 is the upright source.
func (s *Store) putFile(ctx context.Context, tx *sql.Tx, photoID int64, width, height int, data []byte) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO files(photo_id, width, height, data) VALUES ($1, $2, $3, $4)`, photoID, width, height, data)
	return err
}

// sourceData returns the upright source of a photo.
func (s *Store) sourceData(ctx context.Context, photoID int64) ([]byte, error) {
	var data []byte
	err := s.db.QueryRowContext(ctx, `SELECT data FROM files WHERE photo_id = $1 AND width = 0`, photoID).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return data, err
}

// photoData returns the smallest served version that is at least `width` wide, else the largest.
func (s *Store) photoData(ctx context.Context, photoID int64, width int) ([]byte, error) {
	var data []byte
	err := s.db.QueryRowContext(ctx, `
SELECT f.data FROM files f JOIN photos p ON p.id = f.photo_id
WHERE f.photo_id = $1 AND f.width > 0 AND p.deleted_at IS NULL
ORDER BY (f.width >= $2) DESC, CASE WHEN f.width >= $2 THEN f.width ELSE -f.width END
LIMIT 1`, photoID, width).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return data, err
}
