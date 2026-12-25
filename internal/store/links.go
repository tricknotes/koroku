package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

var (
	// ErrLinkNameTaken is returned when the app already has a link of the
	// name.
	ErrLinkNameTaken = errors.New("the app already has a link with this name")
	// ErrLinkTargetSleeps is returned when the target app may sleep while
	// it gets no requests through the proxy: requests over a link neither
	// count as access nor wake it (ARCHITECTURE 8.4).
	ErrLinkTargetSleeps = errors.New("the target app sleeps while it is not accessed")
)

// Link lets services of one app reach the public service of another under
// a name the calling app chose (ARCHITECTURE 6.4).
type Link struct {
	ID int64
	// AppID and AppSlug are the calling app.
	AppID   int64
	AppSlug string
	Name    string
	// TargetID and TargetSlug are the app the name stands for.
	TargetID   int64
	TargetSlug string
	// Services are the services of the calling app that use the name.
	Services  []string
	CreatedAt time.Time
}

const linkQuery = `SELECT l.id, l.app_id, a.slug, l.name, l.target_app_id, t.slug, l.services, l.created_at
	FROM app_links l JOIN apps a ON a.id = l.app_id JOIN apps t ON t.id = l.target_app_id `

// CreateLink records a link.
func (s *Store) CreateLink(ctx context.Context, l Link, now time.Time) (Link, error) {
	services, err := json.Marshal(l.Services)
	if err != nil {
		return Link{}, fmt.Errorf("create link: %w", err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Link{}, fmt.Errorf("create link: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var sleeps, taken bool
	err = tx.QueryRowContext(ctx, `SELECT idle_sleep = 1 OR sleeping_since IS NOT NULL FROM apps WHERE id = ?`, l.TargetID).Scan(&sleeps)
	if errors.Is(err, sql.ErrNoRows) {
		return Link{}, ErrNotFound
	}
	if err != nil {
		return Link{}, fmt.Errorf("create link: %w", err)
	}
	if sleeps {
		return Link{}, ErrLinkTargetSleeps
	}
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM app_links WHERE app_id = ? AND name = ?)`, l.AppID, l.Name).Scan(&taken); err != nil {
		return Link{}, fmt.Errorf("create link: %w", err)
	}
	if taken {
		return Link{}, ErrLinkNameTaken
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO app_links (app_id, name, target_app_id, services, created_at) VALUES (?, ?, ?, ?, ?)`,
		l.AppID, l.Name, l.TargetID, string(services), now.Unix())
	if err != nil {
		return Link{}, fmt.Errorf("create link: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Link{}, fmt.Errorf("create link: %w", err)
	}
	created, err := scanLink(tx.QueryRowContext(ctx, linkQuery+`WHERE l.id = ?`, id))
	if err != nil {
		return Link{}, fmt.Errorf("create link: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return Link{}, fmt.Errorf("create link: %w", err)
	}
	return created, nil
}

// GetLink returns a link of the calling app.
func (s *Store) GetLink(ctx context.Context, appID, id int64) (Link, error) {
	l, err := scanLink(s.ro.QueryRowContext(ctx, linkQuery+`WHERE l.id = ? AND l.app_id = ?`, id, appID))
	if errors.Is(err, sql.ErrNoRows) {
		return Link{}, ErrNotFound
	}
	if err != nil {
		return Link{}, fmt.Errorf("get link: %w", err)
	}
	return l, nil
}

// DeleteLink removes a link of the calling app.
func (s *Store) DeleteLink(ctx context.Context, appID, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM app_links WHERE id = ? AND app_id = ?`, id, appID)
	if err != nil {
		return fmt.Errorf("delete link: %w", err)
	}
	return requireOneRow(res, "delete link")
}

// ListLinks returns every link.
func (s *Store) ListLinks(ctx context.Context) ([]Link, error) {
	return s.queryLinks(ctx, linkQuery+`ORDER BY a.slug, l.name`)
}

// ListLinksOf returns the links the app takes part in, as the calling app
// or as the target.
func (s *Store) ListLinksOf(ctx context.Context, appID int64) ([]Link, error) {
	return s.queryLinks(ctx, linkQuery+`WHERE l.app_id = ?1 OR l.target_app_id = ?1 ORDER BY a.slug, l.name`, appID)
}

func (s *Store) queryLinks(ctx context.Context, query string, args ...any) ([]Link, error) {
	rows, err := s.ro.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list links: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Link
	for rows.Next() {
		l, err := scanLink(rows)
		if err != nil {
			return nil, fmt.Errorf("list links: %w", err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list links: %w", err)
	}
	return out, nil
}

func scanLink(row interface{ Scan(...any) error }) (Link, error) {
	var l Link
	var services string
	var created int64
	if err := row.Scan(&l.ID, &l.AppID, &l.AppSlug, &l.Name, &l.TargetID, &l.TargetSlug, &services, &created); err != nil {
		return Link{}, err
	}
	if err := json.Unmarshal([]byte(services), &l.Services); err != nil {
		return Link{}, fmt.Errorf("services of link %d: %w", l.ID, err)
	}
	l.CreatedAt = time.Unix(created, 0).UTC()
	return l, nil
}
