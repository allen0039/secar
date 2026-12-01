package recommend

import (
	"testing"
	"time"

	"mgb-light/internal/domain"
)

func TestScorePrefersAffinityAndPenalizesRecent(t *testing.T) {
	now := time.Now().UTC()
	profile := Profile{
		Actors: map[string]float64{"A": 1}, Makers: map[string]float64{},
		Series: map[string]float64{}, Tags: map[string]float64{},
		Recent: map[string]time.Time{"seen": now.Add(-time.Hour)},
	}
	candidates := []Candidate{
		{Movie: domain.Movie{ID: "affinity", Title: "A", Performers: []domain.Performer{{Name: "A"}}, Rating: 5}},
		{Movie: domain.Movie{ID: "seen", Title: "S", Performers: []domain.Performer{{Name: "A"}}, Rating: 9}},
	}
	results := Score(candidates, profile, now, 2)
	if len(results) != 2 || results[0].Movie.ID != "affinity" {
		t.Fatalf("unexpected recommendations: %+v", results)
	}
}
