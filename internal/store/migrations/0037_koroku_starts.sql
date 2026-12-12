-- Every start of koroku serve and how the process before it ended
-- (ARCHITECTURE 10.11).
CREATE TABLE koroku_starts (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    started_at    INTEGER NOT NULL,
    version       TEXT    NOT NULL DEFAULT '',
    boot_id       TEXT    NOT NULL DEFAULT '',
    -- The host booted since the start before this one.
    host_rebooted INTEGER NOT NULL DEFAULT 0,
    previous_end  TEXT    NOT NULL
                  CHECK (previous_end IN ('first', 'stopped', 'watchdog', 'crashed', 'oom',
                                          'timeout', 'host_down', 'restored', 'unknown')),
    -- previous_end comes from what systemd reported through record-exit.
    exit_recorded INTEGER NOT NULL DEFAULT 0,
    -- SERVICE_RESULT, EXIT_CODE and EXIT_STATUS as systemd gave them.
    result        TEXT    NOT NULL DEFAULT '',
    exit_code     TEXT    NOT NULL DEFAULT '',
    exit_status   TEXT    NOT NULL DEFAULT '',
    stopped_at    INTEGER
);
