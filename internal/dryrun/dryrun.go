package dryrun

import (
	"context"
	"errors"
	"time"

	"mgb-light/internal/delivery"
	"mgb-light/internal/domain"
	"mgb-light/internal/match"
	"mgb-light/internal/store"
)

type Service struct {
	Store         *store.Store
	AutoThreshold int
	SaveRoot      string
	RemoteRoot    string
}

func (s *Service) PlanByCode(ctx context.Context, code string) (*domain.DryRun, error) {
	normalized := match.NormalizeCode(code)
	if normalized == "" {
		return nil, errors.New("code is required")
	}
	movie, err := s.Store.MovieByCode(ctx, normalized)
	if err != nil {
		return nil, err
	}
	resources, err := s.Store.ResourcesForMovie(ctx, movie.ID)
	if err != nil {
		return nil, err
	}
	return s.Plan(ctx, *movie, resources)
}

func (s *Service) Plan(ctx context.Context, movie domain.Movie, resources []domain.Resource) (*domain.DryRun, error) {
	threshold := s.AutoThreshold
	if threshold <= 0 {
		threshold = 95
	}
	linked := make([]domain.Resource, 0, len(resources))
	for _, resource := range resources {
		if resource.MovieID == movie.ID {
			linked = append(linked, resource)
		}
	}
	candidates := match.ScoreAll(movie, linked, match.ScoreOptions{AutoThreshold: threshold})
	plan := &domain.DryRun{
		Mode:          "dry-run",
		Movie:         movie,
		AutoThreshold: threshold,
		GeneratedAt:   time.Now().UTC(),
		Candidates:    make([]domain.DryRunCandidate, 0, len(candidates)),
	}
	for _, candidate := range candidates {
		entry := domain.DryRunCandidate{
			Source:     candidate.Resource.SourceID,
			ResourceID: candidate.Resource.ID,
			Title:      candidate.Resource.Name,
			AssetType:  candidate.Resource.AssetType,
			Score:      candidate.Score,
			Reason:     candidate.Reason,
			Status:     candidate.Status,
		}
		target, routeErr := delivery.RouteForSource(candidate.Resource.SourceID, candidate.Resource.AssetType)
		if routeErr != nil {
			entry.Capability = domain.DeliveryCapability{
				AssetType: candidate.Resource.AssetType,
				Supported: false,
				Reason:    "unsupported source or asset route",
			}
			plan.Candidates = append(plan.Candidates, entry)
			continue
		}
		capability := delivery.Capability(target, candidate.Resource.AssetType)
		if !capability.Supported {
			if capability.Reason == "" {
				capability.Reason = "asset type is unsupported for delivery target"
			}
		}
		deliveryKey := delivery.DeliveryKey(target, candidate.Resource)
		duplicate, err := s.Store.DeliveryJobExists(ctx, deliveryKey)
		if err != nil {
			return nil, err
		}
		savePath, err := s.savePathFor(target, movie, candidate.Resource)
		if err != nil {
			return nil, err
		}
		entry.Target = target
		entry.SavePath = savePath
		entry.WouldDuplicate = duplicate
		entry.Capability = capability
		if candidate.Status == domain.MatchAutomatic && !duplicate &&
			entry.Target != "" && entry.Capability.Supported {
			plan.WouldCreateJobs++
		}
		plan.Candidates = append(plan.Candidates, entry)
	}
	return plan, nil
}

func (s *Service) savePathFor(target string, movie domain.Movie, resource domain.Resource) (string, error) {
	switch target {
	case delivery.TargetQBittorrent:
		return delivery.SavePathForResource(resource.SourceID, movie.ReleaseDate, movie.NormalizedCode, s.SaveRoot), nil
	case delivery.TargetCloudDrive2:
		return delivery.RemotePath(s.RemoteRoot, movie.ReleaseDate, movie.NormalizedCode)
	default:
		return "", errors.New("unsupported delivery target for dry-run path")
	}
}
