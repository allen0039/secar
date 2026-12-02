package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"mgb-light/internal/domain"
)

func TestCollectionPlansDueAndRuns(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	plan := &domain.CollectionPlan{
		ID: "plan-due", Name: "每日中文字幕", Enabled: true, SourceID: "sehuatang",
		ForumID: "103", StartPage: 1, EndPage: 2, IntervalMinutes: 360,
		IncludeKeywords: []string{"中文字幕"}, ExcludeKeywords: []string{"广告"},
		NextRunAt: now.Add(-time.Minute),
	}
	if err := st.SaveCollectionPlan(ctx, plan); err != nil {
		t.Fatal(err)
	}
	paused := &domain.CollectionPlan{
		ID: "plan-paused", Name: "暂停计划", Enabled: false, SourceID: "sehuatang",
		ForumID: "37", StartPage: 1, EndPage: 1, IntervalMinutes: 60,
		NextRunAt: now.Add(-time.Hour),
	}
	if err := st.SaveCollectionPlan(ctx, paused); err != nil {
		t.Fatal(err)
	}

	plans, err := st.DueCollectionPlans(ctx, now, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(plans) != 1 || plans[0].ID != "plan-due" {
		t.Fatalf("due plans = %#v", plans)
	}
	if len(plans[0].IncludeKeywords) != 1 || plans[0].IncludeKeywords[0] != "中文字幕" {
		t.Fatalf("include keywords = %#v", plans[0].IncludeKeywords)
	}
	if err := st.MarkCollectionPlanRunning(ctx, plan.ID); err != nil {
		t.Fatal(err)
	}

	loaded, err := st.CollectionPlanByID(ctx, "plan-due")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.EndPage != 2 || loaded.ForumID != "103" || !loaded.Enabled ||
		loaded.LastStatus != "running" {
		t.Fatalf("loaded plan = %#v", loaded)
	}

	run := &domain.CollectionPlanRun{
		PlanID: loaded.ID, Status: "running", ForumID: loaded.ForumID,
		StartPage: 1, EndPage: 2, StartedAt: now,
	}
	if err := st.CreateCollectionPlanRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	finished := now.Add(time.Minute)
	run.Status = "completed"
	run.Posts = 12
	run.Resources = 8
	run.FinishedAt = &finished
	if err := st.FinishCollectionPlanRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	runs, err := st.CollectionPlanRuns(ctx, loaded.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].Status != "completed" || runs[0].Posts != 12 ||
		runs[0].FinishedAt == nil {
		t.Fatalf("runs = %#v", runs)
	}

	if err := st.DeleteCollectionPlan(ctx, loaded.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CollectionPlanByID(ctx, loaded.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted plan error = %v", err)
	}
	if runs, err := st.CollectionPlanRuns(ctx, loaded.ID, 10); err != nil || len(runs) != 0 {
		t.Fatalf("cascade runs = %#v err=%v", runs, err)
	}
}
