ALTER TABLE resources ADD COLUMN max_concurrent INTEGER NOT NULL DEFAULT 1
  CHECK(typeof(max_concurrent)='integer' AND max_concurrent BETWEEN 1 AND 1024);
ALTER TABLE resources ADD COLUMN in_flight INTEGER NOT NULL DEFAULT 0
  CHECK(typeof(in_flight)='integer' AND in_flight BETWEEN 0 AND 1024);
