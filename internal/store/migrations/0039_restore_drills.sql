-- Restore drills: the newest snapshots of an app restored where nothing of
-- production can be reached, by hand or on a schedule (ARCHITECTURE 10.12).

-- Days between two scheduled drills of the app; 0, the default, is none:
-- a drill downloads everything it restores, which is the owner's to choose.
ALTER TABLE apps ADD COLUMN restore_drill_days INTEGER NOT NULL DEFAULT 0
    CHECK (restore_drill_days IN (0, 1, 7, 14, 30));

CREATE TABLE restore_drills (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    app_id        INTEGER NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    trigger       TEXT    NOT NULL CHECK (trigger IN ('scheduled', 'manual')),
    -- all: the newest snapshot of every target. snapshot: one snapshot the
    -- user picked, which says nothing about the other targets.
    scope         TEXT    NOT NULL DEFAULT 'all' CHECK (scope IN ('all', 'snapshot')),
    status        TEXT    NOT NULL DEFAULT 'running'
                  CHECK (status IN ('running', 'succeeded', 'warning', 'failed')),
    error         TEXT    NOT NULL DEFAULT '',
    started_at    INTEGER NOT NULL,
    finished_at   INTEGER,
    actor_user_id INTEGER,
    actor_login   TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX restore_drills_app ON restore_drills (app_id, id DESC);
CREATE INDEX restore_drills_status ON restore_drills (status);

CREATE TABLE restore_drill_targets (
    drill_id      INTEGER NOT NULL REFERENCES restore_drills (id) ON DELETE CASCADE,
    position      INTEGER NOT NULL,
    kind          TEXT    NOT NULL CHECK (kind IN ('volume', 'dump')),
    target        TEXT    NOT NULL,
    snapshot_id   TEXT    NOT NULL DEFAULT '',
    snapshot_time INTEGER,
    status        TEXT    NOT NULL CHECK (status IN ('succeeded', 'warning', 'failed')),
    check_level   TEXT    NOT NULL DEFAULT ''
                  CHECK (check_level IN ('', 'restored', 'loaded', 'read')),
    bytes         INTEGER NOT NULL DEFAULT 0,
    files         INTEGER NOT NULL DEFAULT 0,
    duration_ms   INTEGER NOT NULL DEFAULT 0,
    -- reason says why a target was not simply restored, for the console
    -- to explain in its own words; message carries the details.
    reason        TEXT    NOT NULL DEFAULT '',
    message       TEXT    NOT NULL DEFAULT '',
    PRIMARY KEY (drill_id, position)
);
