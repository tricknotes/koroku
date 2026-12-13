-- Apps a user pinned to the top of their app list (ARCHITECTURE 9.1). The
-- owner has no members row, so github_user_id carries no foreign key;
-- DeleteMember removes a member's pins.
CREATE TABLE app_pins (
    github_user_id INTEGER NOT NULL,
    app_id         INTEGER NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    pinned_at      INTEGER NOT NULL,
    PRIMARY KEY (github_user_id, app_id)
);

CREATE INDEX app_pins_app ON app_pins (app_id);
