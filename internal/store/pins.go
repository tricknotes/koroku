package store

import (
	"context"
	"fmt"
	"time"
)

// SetAppPin pins or unpins an app for a user (ARCHITECTURE 9.1). Setting
// the state the pin is already in succeeds.
func (s *Store) SetAppPin(ctx context.Context, userID, appID int64, pinned bool, now time.Time) error {
	var err error
	if pinned {
		_, err = s.db.ExecContext(ctx,
			`INSERT INTO app_pins (github_user_id, app_id, pinned_at) VALUES (?, ?, ?)
			 ON CONFLICT (github_user_id, app_id) DO NOTHING`,
			userID, appID, now.Unix())
	} else {
		_, err = s.db.ExecContext(ctx,
			`DELETE FROM app_pins WHERE github_user_id = ? AND app_id = ?`, userID, appID)
	}
	if err != nil {
		return fmt.Errorf("set app pin: %w", err)
	}
	return nil
}

// PinnedApps returns the IDs of the apps the user pinned.
func (s *Store) PinnedApps(ctx context.Context, userID int64) (map[int64]bool, error) {
	rows, err := s.ro.QueryContext(ctx,
		`SELECT app_id FROM app_pins WHERE github_user_id = ?`, userID)
	if err != nil {
		return nil, fmt.Errorf("list app pins: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("list app pins: %w", err)
		}
		out[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list app pins: %w", err)
	}
	return out, nil
}
