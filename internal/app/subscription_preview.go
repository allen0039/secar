package app

import (
	"context"
	"strings"
	"time"

	"mgb-light/internal/domain"
	"mgb-light/internal/quality"
	"mgb-light/internal/subscription"
)

// SubscriptionPreviewSample is one dry-run row. It never carries a delivery job
// id because a preview must not create one.
type SubscriptionPreviewSample struct {
	MovieID      string   `json:"movie_id"`
	Code         string   `json:"code"`
	Title        string   `json:"title"`
	ResourceID   string   `json:"resource_id,omitempty"`
	ResourceName string   `json:"resource_name,omitempty"`
	SourceID     string   `json:"source_id,omitempty"`
	ForumName    string   `json:"forum_name,omitempty"`
	SizeBytes    int64    `json:"size_bytes,omitempty"`
	Tier         int      `json:"tier"`
	TierLabel    string   `json:"tier_label"`
	InEmby       bool     `json:"in_emby"`
	Action       string   `json:"action"`
	Reasons      []string `json:"reasons,omitempty"`
}

type SubscriptionPreview struct {
	Subscription    subscription.Subscription   `json:"subscription"`
	Scanned         int                         `json:"scanned"`
	Matched         int                         `json:"matched"`
	InEmby          int                         `json:"in_emby"`
	WaitingResource int                         `json:"waiting_resource"`
	ReadyToPush     int                         `json:"ready_to_push"`
	PendingReview   int                         `json:"pending_review"`
	SkippedEmby     int                         `json:"skipped_emby"`
	Samples         []SubscriptionPreviewSample `json:"samples"`
	GeneratedAt     time.Time                   `json:"generated_at"`
}

// PreviewSubscription is strictly read-only: it normalizes and validates the
// unsaved form, inspects the local catalog, the resource pool and Emby
// inventory, and reports what the subscription would do right now.
func (a *App) PreviewSubscription(ctx context.Context, sub subscription.Subscription, limit int) (*SubscriptionPreview, error) {
	if limit <= 0 {
		limit = 25
	}
	if limit > 50 {
		limit = 50
	}
	if strings.TrimSpace(sub.ID) == "" {
		sub.ID = "preview"
	}
	if strings.TrimSpace(sub.Name) == "" {
		sub.Name = "命中预览"
	}
	sub.Normalize()
	if err := sub.Validate(); err != nil {
		return nil, err
	}
	preview := &SubscriptionPreview{
		Subscription: sub,
		Samples:      []SubscriptionPreviewSample{},
		GeneratedAt:  time.Now().UTC(),
	}

	if sub.Kind == subscription.KindMovie {
		target := sub.TargetValue
		if target == "" && len(sub.Conditions.Codes) > 0 {
			target = sub.Conditions.Codes[0]
		}
		movie, err := a.Store.MovieByCode(ctx, target)
		if err != nil {
			preview.Scanned = 1
			preview.Matched = 1
			preview.WaitingResource = 1
			preview.Samples = append(preview.Samples, SubscriptionPreviewSample{
				Code:      strings.ToUpper(strings.TrimSpace(target)),
				Title:     sub.Name,
				TierLabel: quality.TierLabel(quality.TierUnknown),
				Action:    "waiting_resource",
				Reasons:   []string{"本地片库暂无该番号"},
			})
			return preview, nil
		}
		resources, err := a.Store.ResourcesForMovie(ctx, movie.ID)
		if err != nil {
			return nil, err
		}
		emby, _ := a.Store.EmbyItemsForMovie(ctx, movie.ID)
		preview.Scanned = 1
		preview.Matched = 1
		a.addPreviewSample(ctx, preview, sub, *movie, resources, emby, limit)
		return preview, nil
	}

	movies, resourceMap, err := a.Store.QueryPoolPreviewCandidates(ctx, sub, limit*4)
	if err != nil {
		return nil, err
	}
	maxScan := limit * 40
	if maxScan < 200 {
		maxScan = 200
	}
	for _, movie := range movies {
		if ctx.Err() != nil {
			break
		}
		if preview.Scanned >= maxScan {
			break
		}
		preview.Scanned++
		matched, _ := sub.MatchMovie(movie)
		if !matched {
			continue
		}
		preview.Matched++
		emby, _ := a.Store.EmbyItemsForMovie(ctx, movie.ID)
		a.addPreviewSample(ctx, preview, sub, movie, resourceMap[movie.ID], emby, limit)
	}
	return preview, nil
}

func (a *App) addPreviewSample(ctx context.Context, preview *SubscriptionPreview, sub subscription.Subscription, movie domain.Movie, resources []domain.Resource, embyItems []domain.EmbyItem, limit int) {
	inEmby := len(embyItems) > 0
	if inEmby {
		preview.InEmby++
	}
	best, profile, reasons := subscription.PickBestResource(sub, movie, resources)
	sample := SubscriptionPreviewSample{
		MovieID:   movie.ID,
		Code:      movie.NormalizedCode,
		Title:     movie.Title,
		Tier:      int(profile.Tier),
		TierLabel: quality.TierLabel(profile.Tier),
		InEmby:    inEmby,
		Reasons:   reasons,
	}
	switch {
	case sub.SkipEmbyExisting && inEmby:
		sample.Action = "skipped_emby"
		preview.SkippedEmby++
		if len(embyItems) > 0 {
			sample.Tier = maxEmbyTier(embyItems)
			sample.TierLabel = quality.TierLabel(quality.Tier(sample.Tier))
		}
	case best == nil:
		sample.Action = "waiting_resource"
		preview.WaitingResource++
	case sub.AutoPush:
		sample.Action = "push"
		preview.ReadyToPush++
	default:
		sample.Action = "pending_review"
		preview.PendingReview++
	}
	if best != nil {
		sample.ResourceID = best.ID
		sample.ResourceName = best.Name
		sample.SourceID = best.SourceID
		sample.SizeBytes = best.SizeBytes
		sample.ForumName = forumNameFromMetadata(best.Metadata)
		if sample.Tier == 0 {
			sample.Tier = int(profile.Tier)
			sample.TierLabel = quality.TierLabel(profile.Tier)
		}
	}
	if len(preview.Samples) < limit {
		preview.Samples = append(preview.Samples, sample)
	}
}

func forumNameFromMetadata(metadata map[string]any) string {
	if metadata == nil {
		return ""
	}
	raw, ok := metadata["import"]
	if !ok {
		return ""
	}
	switch typed := raw.(type) {
	case map[string]any:
		if value, ok := typed["forum_name"].(string); ok {
			return strings.TrimSpace(value)
		}
	case map[string]string:
		return strings.TrimSpace(typed["forum_name"])
	}
	return ""
}
