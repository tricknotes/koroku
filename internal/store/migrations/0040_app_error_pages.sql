-- The page visitors see while an app is stopped or does not respond
-- (ARCHITECTURE 8.5). Apps without a row get koroku's own page.
CREATE TABLE app_error_pages (
    app_id     INTEGER PRIMARY KEY REFERENCES apps (id) ON DELETE CASCADE,
    html       TEXT NOT NULL,
    updated_at INTEGER NOT NULL
);
