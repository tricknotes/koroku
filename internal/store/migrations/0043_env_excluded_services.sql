-- The services that do not receive the app's env files (ARCHITECTURE 6):
-- JSON array of Compose service names. Every other service receives them.
ALTER TABLE apps ADD COLUMN env_excluded_services TEXT NOT NULL DEFAULT '[]';
