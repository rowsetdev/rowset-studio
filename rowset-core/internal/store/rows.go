package store

import (
	"context"
	"database/sql"
)

// rowScanner is a *sql.Row or *sql.Rows, so one scan function reads both a
// single record and a list.
type rowScanner interface{ Scan(...any) error }

// list runs a query and reads every row with scan. No rows is an empty
// slice, not nil.
func list[T any](ctx context.Context, db *sql.DB, scan func(rowScanner) (T, error), query string, args ...any) ([]T, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []T{}
	for rows.Next() {
		item, err := scan(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// change runs a write that must reach a record: ErrNotFound when it matched
// none.
func (s *Store) change(ctx context.Context, query string, args ...any) error {
	result, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return mapError(err)
	}
	return requireChanged(result)
}
