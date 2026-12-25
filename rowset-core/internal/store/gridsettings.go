package store

import (
	"context"
	"database/sql"
	"errors"
)

// GridSettings is how one user likes result grids shown.
type GridSettings struct {
	UserID, Density string
	DigitGroups     bool
}

func (s *Store) SaveGridSettings(ctx context.Context, item GridSettings) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO grid_settings(user_id, density, digit_groups, updated_at)
		VALUES(?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET density=excluded.density, digit_groups=excluded.digit_groups, updated_at=excluded.updated_at`,
		item.UserID, item.Density, item.DigitGroups, NowString())
	return mapError(err)
}

// GridSettings returns the user's settings, or ErrNotFound when none are saved.
func (s *Store) GridSettings(ctx context.Context, userID string) (GridSettings, error) {
	item := GridSettings{UserID: userID}
	err := s.db.QueryRowContext(ctx, "SELECT density, digit_groups FROM grid_settings WHERE user_id = ?", userID).
		Scan(&item.Density, &item.DigitGroups)
	if errors.Is(err, sql.ErrNoRows) {
		return item, ErrNotFound
	}
	return item, err
}
