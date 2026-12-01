package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"mgb-light/internal/delivery"
	"mgb-light/internal/domain"
	"mgb-light/internal/proxy"
	"mgb-light/internal/rules"
	"mgb-light/internal/store"
)

type PushDecisionView struct {
	ResourceID  string                    `json:"resource_id"`
	AssetType   string                    `json:"asset_type"`
	Name        string                    `json:"name"`
	SizeBytes   int64                     `json:"size_bytes,omitempty"`
	Matched     bool                      `json:"matched"`
	RuleID      string                    `json:"rule_id,omitempty"`
	RuleName    string                    `json:"rule_name,omitempty"`
	Target      string                    `json:"target,omitempty"`
	SavePath    string                    `json:"save_path,omitempty"`
	AutoApply   bool                      `json:"auto_apply"`
	Reasons     []string                  `json:"reasons,omitempty"`
	Reason      string                    `json:"reason,omitempty"`
	Capability  domain.DeliveryCapability `json:"capability"`
	DeliveryJob string                    `json:"delivery_job_id,omitempty"`
	Error       string                    `json:"error,omitempty"`
}

type PushPlan struct {
	Movie     domain.Movie       `json:"movie"`
	Decisions []PushDecisionView `json:"decisions"`
	Applied   int                `json:"applied"`
	Failed    int                `json:"failed"`
}

func (a *App) EvaluatePush(ctx context.Context, movieID string) (*PushPlan, error) {
	movie, resources, err := a.Store.MovieResourcesForPush(ctx, movieID)
	if err != nil {
		return nil, err
	}
	ordered, err := a.Store.ListPushRules(ctx)
	if err != nil {
		return nil, err
	}
	plan := &PushPlan{Movie: movie, Decisions: []PushDecisionView{}}
	for _, resource := range resources {
		decision := rules.Best(rules.Evaluate(ordered, movie, resource))
		view := PushDecisionView{
			ResourceID: resource.ID, AssetType: resource.AssetType, Name: resource.Name,
			SizeBytes:  resource.SizeBytes,
			Capability: delivery.Capability("qbittorrent", resource.AssetType),
		}
		if decision == nil {
			view.Reason = "no_matching_rule"
			plan.Decisions = append(plan.Decisions, view)
			continue
		}
		view.Matched = decision.Matched
		view.RuleID = decision.RuleID
		view.RuleName = decision.RuleName
		view.Target = decision.Target
		view.SavePath = decision.SavePath
		view.AutoApply = decision.AutoApply
		view.Reasons = decision.Reasons
		view.Reason = decision.Error
		view.Capability = delivery.Capability(decision.Target, resource.AssetType)
		plan.Decisions = append(plan.Decisions, view)
	}
	return plan, nil
}

// ApplyPush evaluates rules and, when apply is true, submits one delivery per
// resource matched by its highest-priority enabled rule.
func (a *App) ApplyPush(ctx context.Context, movieID string, apply bool) (*PushPlan, error) {
	return a.applyPush(ctx, movieID, apply, false)
}

// ApplyAutoPush is used by subscriptions and import hooks. It evaluates the
// same rules but only submits decisions where auto_apply is enabled.
func (a *App) ApplyAutoPush(ctx context.Context, movieID string) (*PushPlan, error) {
	return a.applyPush(ctx, movieID, true, true)
}

func (a *App) applyPush(ctx context.Context, movieID string, apply, onlyAuto bool) (*PushPlan, error) {
	movie, resources, err := a.Store.MovieResourcesForPush(ctx, movieID)
	if err != nil {
		return nil, err
	}
	ordered, err := a.Store.ListPushRules(ctx)
	if err != nil {
		return nil, err
	}
	plan := &PushPlan{Movie: movie, Decisions: []PushDecisionView{}}
	for _, resource := range resources {
		decisions := rules.Evaluate(ordered, movie, resource)
		best := rules.Best(decisions)
		view := PushDecisionView{
			ResourceID: resource.ID, AssetType: resource.AssetType, Name: resource.Name,
			SizeBytes: resource.SizeBytes,
		}
		if best == nil {
			view.Reason = "no_matching_rule"
			plan.Decisions = append(plan.Decisions, view)
			_ = a.recordPushRun(ctx, decisions, movie, resource, "not_matched", "", "")
			continue
		}
		view.Matched = true
		view.RuleID = best.RuleID
		view.RuleName = best.RuleName
		view.Target = best.Target
		view.SavePath = best.SavePath
		view.AutoApply = best.AutoApply
		view.Reasons = best.Reasons
		view.Capability = delivery.Capability(best.Target, resource.AssetType)
		if onlyAuto && !best.AutoApply {
			view.Reason = "auto_apply_disabled"
			plan.Decisions = append(plan.Decisions, view)
			continue
		}
		if !apply {
			plan.Decisions = append(plan.Decisions, view)
			_ = a.recordPushRun(ctx, decisions, movie, resource, "preview", "", "")
			continue
		}
		if !view.Capability.Supported {
			view.Error = view.Capability.Reason
			plan.Failed++
			plan.Decisions = append(plan.Decisions, view)
			_ = a.recordPushRun(ctx, decisions, movie, resource, "delivery_failed", "", view.Error)
			continue
		}
		jobID, err := a.deliverPush(ctx, movie, resource, best)
		if err != nil {
			view.Error = proxy.RedactText(err.Error())
			plan.Failed++
			_ = a.recordPushRun(ctx, decisions, movie, resource, "delivery_failed", "", view.Error)
		} else {
			view.DeliveryJob = jobID
			plan.Applied++
			_ = a.recordPushRun(ctx, decisions, movie, resource, "delivered", jobID, "")
			if best.Notify {
				a.Notify(ctx, fmt.Sprintf("已投递 %s\n资源：%s\n目标：%s\n任务：%s",
					movie.NormalizedCode, resource.Name, best.Target, jobID))
			}
		}
		plan.Decisions = append(plan.Decisions, view)
	}
	return plan, nil
}

func (a *App) deliverPush(ctx context.Context, movie domain.Movie, resource domain.Resource, decision *rules.Decision) (string, error) {
	switch strings.ToLower(strings.TrimSpace(decision.Target)) {
	case "qbittorrent":
		service, err := a.QBittorrentService()
		if err != nil {
			return "", err
		}
		// A rule-level save_path applies to qBittorrent too; an empty value
		// falls back to the computed default inside ApplyTo.
		result, err := service.ApplyTo(ctx, movie, resource, decision.SavePath)
		if err != nil {
			return "", err
		}
		if result.Job != nil {
			return result.Job.ID, nil
		}
		return "", nil
	case "cd2", "clouddrive2":
		service, err := a.CD2Service(ctx)
		if err != nil {
			return "", err
		}
		defer service.Close()
		savePath := strings.TrimSpace(decision.SavePath)
		if savePath == "" {
			savePath = a.Integrations.Settings().CD2SaveDir
		}
		result, err := service.Apply(ctx, movie, resource, savePath)
		if err != nil {
			return "", err
		}
		if result.Job != nil {
			return result.Job.ID, nil
		}
		return "", nil
	default:
		return "", errors.New("push target is not implemented")
	}
}

func (a *App) recordPushRun(ctx context.Context, decisions []rules.Decision, movie domain.Movie, resource domain.Resource, action, jobID, errText string) error {
	selected := rules.Best(decisions)
	if selected == nil {
		return nil
	}
	return a.Store.RecordPushRuleRun(ctx, store.PushRuleRun{
		RuleID: selected.RuleID, MovieID: movie.ID, ResourceID: resource.ID,
		Matched: selected.Matched, Reasons: selected.Reasons, Action: action,
		DeliveryJobID: jobID, Error: errText,
	})
}
