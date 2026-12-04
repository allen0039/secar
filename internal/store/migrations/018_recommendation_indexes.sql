-- Recommendation read paths. Everything here supports bounded queries over
-- tables that already exist; no new table is introduced and no data is copied.
--
-- Each index matches the exact predicate its query uses, otherwise PostgreSQL
-- cannot use it:
--
-- 1. Accepted-push lookups filter delivery_attempts by status and order by the
--    acceptance time, which the query reads as coalesce(finished_at, started_at).
--    delivery_attempts_job_lookup_idx only helps when the job id is known.
-- 2. Browse folding filters watch_events on lower(btrim(event_type)) inside a time
--    window and groups by movie; watch_events_type_idx has no movie, and
--    watch_events_movie_idx has no event type.
-- 3. Affinity preselection matches performers/tags inside metadata_json. A GIN
--    index over the plain jsonb column serves containment (`@>`) without changing
--    the stored shape.
-- 4. Series and maker affinity are plain equality on the movies columns.
--
-- Partial indexes for series/maker keep them small, since most imported rows have
-- neither value.
CREATE INDEX delivery_attempts_status_accepted_idx
    ON delivery_attempts (status, (coalesce(finished_at, started_at)) DESC);

CREATE INDEX watch_events_type_window_idx
    ON watch_events (lower(btrim(event_type)), created_at DESC) INCLUDE (movie_id);

CREATE INDEX movies_metadata_json_gin_idx
    ON movies USING GIN (metadata_json);

CREATE INDEX movies_series_idx ON movies (series) WHERE series IS NOT NULL;
CREATE INDEX movies_maker_idx ON movies (maker) WHERE maker IS NOT NULL;
