-- A NULL catalog represents a legacy advertisement with one model.
ALTER TABLE resources ADD COLUMN models TEXT CHECK (
  models IS NULL OR (json_valid(models) AND json_type(models)='array' AND json_array_length(models) BETWEEN 1 AND 256)
);
