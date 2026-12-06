package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"strings"

	"mgb-light/internal/covermeta"
	"mgb-light/internal/domain"
)

// CoverSnapshot is everything the cover view needs to resolve a display image
// without writing: the movie's current cover value and origin, every
// registered candidate and the saved manual state. It is read in one query so
// opening a detail page or a list does not issue three round-trips per movie.
type CoverSnapshot struct {
	MovieID    string
	CoverURL   string
	Source     string
	Referer    string
	Metadata   map[string]any
	Candidates []domain.CoverCandidate
	State      domain.CoverState
}

// maxCoverSnapshotIDs bounds the batch endpoint. The console renders far fewer
// cards than this in one view; the cap keeps an accidental or hostile query
// from turning into an unbounded database read.
const maxCoverSnapshotIDs = 100

// MovieCoverSnapshot returns one movie's cover context. A missing movie is
// ErrNotFound; a movie with no candidates is a valid snapshot with an empty
// list.
func (s *Store) MovieCoverSnapshot(ctx context.Context, movieID string) (*CoverSnapshot, error) {
	snapshots, err := s.MovieCoverSnapshots(ctx, []string{movieID})
	if err != nil {
		return nil, err
	}
	snapshot := snapshots[strings.TrimSpace(movieID)]
	if snapshot == nil {
		return nil, ErrNotFound
	}
	return snapshot, nil
}

// MovieCoverSnapshots resolves several movies in one query for the list cards.
// IDs beyond maxCoverSnapshotIDs are ignored, and the result only contains
// movies that exist.
func (s *Store) MovieCoverSnapshots(ctx context.Context, movieIDs []string) (map[string]*CoverSnapshot, error) {
	cleaned := make([]string, 0, len(movieIDs))
	seen := map[string]bool{}
	for _, id := range movieIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		cleaned = append(cleaned, id)
		if len(cleaned) >= maxCoverSnapshotIDs {
			break
		}
	}
	out := map[string]*CoverSnapshot{}
	if len(cleaned) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT m.id, COALESCE(m.cover_url,''), COALESCE(m.metadata_json,'{}'::jsonb),
			c.candidate_id, c.source, c.url, c.referer, c.width, c.height,
			c.origin, c.manual_only, c.created_at,
			st.manual_candidate_id, st.version, st.updated_at, st.manual_updated_at
		FROM movies m
		LEFT JOIN movie_cover_candidates c ON c.movie_id = m.id
		LEFT JOIN movie_cover_state st ON st.movie_id = m.id
		WHERE m.id = ANY($1::text[])
		ORDER BY m.id ASC, c.created_at ASC, c.candidate_id ASC`, cleaned)
	if err != nil {
		return nil, mapError(err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			movieID, coverURL               string
			metadataRaw                     []byte
			candidateID, candidateSource    sql.NullString
			candidateURL, candidateReferer  sql.NullString
			candidateOrigin                 sql.NullString
			candidateWidth, candidateHeight sql.NullInt64
			manualOnly                      sql.NullBool
			candidateCreatedAt              sql.NullTime
			manualCandidateID               sql.NullString
			version                         sql.NullInt64
			stateUpdatedAt, manualUpdatedAt sql.NullTime
		)
		if err := rows.Scan(
			&movieID, &coverURL, &metadataRaw,
			&candidateID, &candidateSource, &candidateURL, &candidateReferer,
			&candidateWidth, &candidateHeight, &candidateOrigin, &manualOnly, &candidateCreatedAt,
			&manualCandidateID, &version, &stateUpdatedAt, &manualUpdatedAt,
		); err != nil {
			return nil, mapError(err)
		}
		snapshot := out[movieID]
		if snapshot == nil {
			metadata := map[string]any{}
			if len(metadataRaw) > 0 {
				_ = json.Unmarshal(metadataRaw, &metadata)
			}
			movie := domain.Movie{
				ID: movieID, CoverURL: coverURL, Metadata: metadata,
			}
			snapshot = &CoverSnapshot{
				MovieID: movieID, CoverURL: coverURL,
				Source:     movieCoverSource(movie),
				Referer:    coverReferer(metadataString(metadata, "import", "url")),
				Metadata:   metadata,
				State:      domain.CoverState{MovieID: movieID},
				Candidates: []domain.CoverCandidate{},
			}
			out[movieID] = snapshot
		}
		if version.Valid {
			snapshot.State.Version = version.Int64
		}
		snapshot.State.ManualCandidateID = manualCandidateID.String
		if stateUpdatedAt.Valid {
			snapshot.State.UpdatedAt = stateUpdatedAt.Time
		}
		if manualUpdatedAt.Valid {
			value := manualUpdatedAt.Time
			snapshot.State.ManualUpdatedAt = &value
		}
		if !candidateID.Valid || candidateID.String == "" {
			continue
		}
		candidate := domain.CoverCandidate{
			ID: candidateID.String, MovieID: movieID,
			Source: candidateSource.String, URL: candidateURL.String,
			Referer: candidateReferer.String, Origin: candidateOrigin.String,
			ManualOnly: manualOnly.Bool,
		}
		// Older rows may carry an alias (sehuatang.cc, javdbapi) or the import
		// pipeline name (momo). The candidate id stays the same — it is the stable
		// identity the panel and the image cache already use — but the source is
		// canonicalised and resolved to the row's actual site so request headers
		// and the displayed label are right without rewriting history.
		candidate.Source = covermeta.NormalizeSource(candidate.Source)
		if candidate.Source == "momo" || candidate.Source == "import" {
			candidate.Source = covermeta.ResolveImageSource(candidate.Source,
				metadataString(snapshot.Metadata, "import", "source_site"),
				metadataString(snapshot.Metadata, "import_source_site"))
		}
		if candidateWidth.Valid {
			candidate.Width = int(candidateWidth.Int64)
		}
		if candidateHeight.Valid {
			candidate.Height = int(candidateHeight.Int64)
		}
		if candidateCreatedAt.Valid {
			candidate.CreatedAt = candidateCreatedAt.Time
		}
		snapshot.Candidates = append(snapshot.Candidates, candidate)
	}
	return out, rows.Err()
}

func coverReferer(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host + "/"
}
