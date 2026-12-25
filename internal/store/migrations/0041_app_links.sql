-- Links between apps (ARCHITECTURE 6.4): in the calling app (app_id), name
-- means the public service of the target app. koroku makes one Docker network
-- per row; the rows are the only record of which app reaches which.
CREATE TABLE app_links (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    app_id        INTEGER NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    name          TEXT    NOT NULL,
    target_app_id INTEGER NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    -- The services of the calling app that use the name, as a JSON array.
    services      TEXT    NOT NULL,
    created_at    INTEGER NOT NULL,
    UNIQUE (app_id, name),
    CHECK (app_id <> target_app_id)
);

CREATE INDEX app_links_target ON app_links (target_app_id);
