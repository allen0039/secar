-- Lightweight recommendation inputs. Ranking snapshots are already persisted;
-- this table adds user intent such as detail views and successful pushes.

CREATE TABLE watch_events (
    id TEXT PRIMARY KEY,
    movie_id TEXT NOT NULL REFERENCES movies(id) ON DELETE CASCADE,
    event_type TEXT NOT NULL,
    source TEXT NOT NULL DEFAULT '',
    weight DOUBLE PRECISION NOT NULL DEFAULT 1,
    metadata_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX watch_events_movie_idx ON watch_events (movie_id, created_at DESC);
CREATE INDEX watch_events_type_idx ON watch_events (event_type, created_at DESC);
