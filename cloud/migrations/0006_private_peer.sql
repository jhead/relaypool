-- Older contributors do not implement the private relay admission path.
ALTER TABLE resources ADD COLUMN private_peer INTEGER NOT NULL DEFAULT 0 CHECK (private_peer IN (0,1));
