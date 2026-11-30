BEGIN;

ALTER TABLE libraries
  ADD COLUMN IF NOT EXISTS access_lock_public_key bytea,
  ADD COLUMN IF NOT EXISTS access_lock_version bigint NOT NULL DEFAULT 0;

DO $$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
    WHERE conrelid = 'libraries'::regclass AND conname = 'chk_libraries_access_lock_key'
  ) THEN
    ALTER TABLE libraries ADD CONSTRAINT chk_libraries_access_lock_key CHECK (
      access_lock_public_key IS NULL OR octet_length(access_lock_public_key) = 65
    );
  END IF;
END $$;

COMMIT;
