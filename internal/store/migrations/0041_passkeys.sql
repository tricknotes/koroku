-- Passkeys that confirm dangerous operations instead of logging in again
-- (ARCHITECTURE 10.13). id names a passkey in the console and the API.
-- public_key is a SubjectPublicKeyInfo and algorithm its COSE identifier.
CREATE TABLE passkeys (
    id             TEXT    PRIMARY KEY,
    github_user_id INTEGER NOT NULL,
    login          TEXT    NOT NULL,
    name           TEXT    NOT NULL,
    credential_id  BLOB    NOT NULL UNIQUE,
    public_key     BLOB    NOT NULL,
    algorithm      INTEGER NOT NULL,
    sign_count     INTEGER NOT NULL,
    created_at     INTEGER NOT NULL,
    last_used_at   INTEGER
);
CREATE INDEX passkeys_user ON passkeys (github_user_id);

-- When a passkey last confirmed the user in this session.
ALTER TABLE sessions ADD COLUMN confirmed_at INTEGER;
