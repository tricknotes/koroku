package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// MaxErrorPageBytes bounds ErrorPage.HTML.
const MaxErrorPageBytes = 64 << 10

// ErrorPage is the page of one app for the time it is stopped or does not
// respond (ARCHITECTURE 8.5).
type ErrorPage struct {
	AppID     int64
	HTML      string
	UpdatedAt time.Time
}

// GetErrorPage returns the app's page, or ErrNotFound when it has none.
func (s *Store) GetErrorPage(ctx context.Context, appID int64) (ErrorPage, error) {
	p := ErrorPage{AppID: appID}
	var updated int64
	err := s.ro.QueryRowContext(ctx,
		`SELECT html, updated_at FROM app_error_pages WHERE app_id = ?`, appID).Scan(&p.HTML, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrorPage{}, fmt.Errorf("error page of app %d: %w", appID, ErrNotFound)
	}
	if err != nil {
		return ErrorPage{}, fmt.Errorf("get error page: %w", err)
	}
	p.UpdatedAt = fromMillis(updated)
	return p, nil
}

// ListErrorPages returns the HTML of every page by the slug of its app.
func (s *Store) ListErrorPages(ctx context.Context) (map[string]string, error) {
	rows, err := s.ro.QueryContext(ctx,
		`SELECT a.slug, p.html FROM app_error_pages p JOIN apps a ON a.id = p.app_id`)
	if err != nil {
		return nil, fmt.Errorf("list error pages: %w", err)
	}
	defer func() { _ = rows.Close() }()
	pages := map[string]string{}
	for rows.Next() {
		var slug, html string
		if err := rows.Scan(&slug, &html); err != nil {
			return nil, fmt.Errorf("list error pages: %w", err)
		}
		pages[slug] = html
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list error pages: %w", err)
	}
	return pages, nil
}

// PutErrorPage sets the app's page, replacing any earlier one.
func (s *Store) PutErrorPage(ctx context.Context, p ErrorPage) error {
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO app_error_pages (app_id, html, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT (app_id) DO UPDATE SET html = excluded.html, updated_at = excluded.updated_at`,
		p.AppID, p.HTML, toMillis(p.UpdatedAt)); err != nil {
		return fmt.Errorf("put error page: %w", err)
	}
	return nil
}

// DeleteErrorPage removes the app's page. It returns ErrNotFound when there
// is none.
func (s *Store) DeleteErrorPage(ctx context.Context, appID int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM app_error_pages WHERE app_id = ?`, appID)
	if err != nil {
		return fmt.Errorf("delete error page: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete error page: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("error page of app %d: %w", appID, ErrNotFound)
	}
	return nil
}
