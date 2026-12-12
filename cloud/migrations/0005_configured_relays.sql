-- Existing rows were created from healthy heartbeat advertisements.
ALTER TABLE resources ADD COLUMN available INTEGER NOT NULL DEFAULT 1 CHECK (available IN (0,1));
-- Only needed when the healthy model list differs from the configured selection.
ALTER TABLE resources ADD COLUMN configured_catalog TEXT CHECK (
  configured_catalog IS NULL OR (json_valid(configured_catalog) AND json_type(configured_catalog)='object')
);
