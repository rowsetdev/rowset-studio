-- When a backup was last put back. Restoring a DELETE's rows twice would
-- insert them twice on a table without a primary key, so a second restore
-- has to be asked for.
ALTER TABLE row_backups ADD COLUMN restored_at TEXT NOT NULL DEFAULT '';
