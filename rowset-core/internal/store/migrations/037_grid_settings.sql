-- How a user likes result grids shown. Kept here and not only in the
-- browser, so it outlives a cleared or different browser.
CREATE TABLE grid_settings (
  user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  density TEXT NOT NULL,
  digit_groups INTEGER NOT NULL DEFAULT 0,
  updated_at TEXT NOT NULL
);
