-- Cover provenance is recorded separately from the movie's current display
-- value. candidates keeps every original source URL; state keeps only the
-- explicit manual selection and a version used to bust browser caches.
CREATE TABLE IF NOT EXISTS movie_cover_candidates (
    movie_id      TEXT NOT NULL REFERENCES movies(id) ON DELETE CASCADE,
    candidate_id  TEXT NOT NULL,
    source        TEXT NOT NULL,
    url           TEXT NOT NULL,
    referer       TEXT NOT NULL DEFAULT '',
    width         INTEGER NOT NULL DEFAULT 0,
    height        INTEGER NOT NULL DEFAULT 0,
    origin        TEXT NOT NULL DEFAULT 'auto',
    manual_only   BOOLEAN NOT NULL DEFAULT false,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (movie_id, candidate_id)
);

CREATE INDEX IF NOT EXISTS movie_cover_candidates_movie_idx
    ON movie_cover_candidates (movie_id, created_at);

CREATE INDEX IF NOT EXISTS movie_cover_candidates_source_idx
    ON movie_cover_candidates (source)
    WHERE manual_only = false;

CREATE TABLE IF NOT EXISTS movie_cover_state (
    movie_id           TEXT PRIMARY KEY REFERENCES movies(id) ON DELETE CASCADE,
    manual_candidate_id TEXT,
    version            BIGINT NOT NULL DEFAULT 1,
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    manual_updated_at  TIMESTAMPTZ
);
