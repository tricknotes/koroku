-- A public variable's value is shown in the console as it is (ARCHITECTURE
-- 9.12). koroku cannot tell which of the saved variables are secrets, so
-- everything is one until the user says otherwise.
ALTER TABLE env_vars ADD COLUMN public INTEGER NOT NULL DEFAULT 0;
