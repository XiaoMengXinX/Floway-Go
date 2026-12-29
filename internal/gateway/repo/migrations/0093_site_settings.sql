CREATE TABLE site_settings (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  site_name TEXT CHECK (site_name IS NULL OR length(site_name) BETWEEN 1 AND 64),
  updated_at TEXT NOT NULL
);

INSERT INTO site_settings (id, updated_at) VALUES (1, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'));
