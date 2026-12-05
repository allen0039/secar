package store

import (
	"context"
	"testing"
	"time"

	"mgb-light/internal/subscription"
)

func newOrderedSubscription(t *testing.T, st *Store) *subscription.Subscription {
	t.Helper()
	item := &subscription.Subscription{
		ID: "sub-write-order", Name: "original", Enabled: true,
		Kind: subscription.KindMovie, TargetValue: "ABC-123",
		IntervalMinutes: 60, InitialMode: subscription.ModeWatch, MaxPages: 1,
		State: subscription.StateNew, NextRunAt: time.Now().UTC().Truncate(time.Microsecond),
	}
	if err := st.SaveSubscription(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	return item
}

func TestSubscriptionFormUpdateLeavesSchedulerColumns(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	item := newOrderedSubscription(t, st)

	lastRun := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	nextRun := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	form := *item
	form.Name = "renamed"
	form.Query = "changed"
	form.State = subscription.StatePaused
	form.NextRunAt = time.Now().UTC().Add(48 * time.Hour)
	form.LastRunAt = &time.Time{}
	if err := st.UpdateSubscriptionForm(ctx, &form); err != nil {
		t.Fatal(err)
	}
	// The store must refresh the caller's item from the stored row: the form
	// payload's stale scheduler values are not what the database holds.
	if form.State != subscription.StateNew || !form.NextRunAt.Equal(item.NextRunAt) {
		t.Fatalf("updated item echoed form scheduler values: state=%q next=%v, want %q/%v",
			form.State, form.NextRunAt, subscription.StateNew, item.NextRunAt)
	}
	if form.LastRunAt != nil {
		t.Fatalf("updated item invented last_run_at = %v", form.LastRunAt)
	}
	// A form write must not touch scheduler columns, even when the submitted
	// payload carries stale values.
	if err := st.UpdateSubscriptionSchedule(ctx, item.ID, subscription.StateWatch,
		map[string]any{"last_scanned": 3}, lastRun, nextRun); err != nil {
		t.Fatal(err)
	}

	reloaded, err := st.SubscriptionByID(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Name != "renamed" || reloaded.Query != "changed" {
		t.Fatalf("form fields = name:%q query:%q", reloaded.Name, reloaded.Query)
	}
	if reloaded.State != subscription.StateWatch {
		t.Fatalf("state = %q, stale form value overwrote the scheduler", reloaded.State)
	}
	if reloaded.LastRunAt == nil || !reloaded.LastRunAt.Equal(lastRun) {
		t.Fatalf("last_run_at = %v, want %v", reloaded.LastRunAt, lastRun)
	}
	if !reloaded.NextRunAt.Equal(nextRun) {
		t.Fatalf("next_run_at = %v, want %v", reloaded.NextRunAt, nextRun)
	}
	if scanned, _ := reloaded.Cursor["last_scanned"].(float64); scanned != 3 {
		t.Fatalf("cursor = %#v", reloaded.Cursor)
	}

	// The reverse order must also keep both writes: a schedule update followed
	// by a form save may not rewind the scheduler fields.
	nextRun2 := nextRun.Add(time.Hour)
	if err := st.UpdateSubscriptionSchedule(ctx, item.ID, subscription.StateBackfill,
		map[string]any{"last_scanned": 7}, lastRun.Add(time.Minute), nextRun2); err != nil {
		t.Fatal(err)
	}
	form2 := *reloaded
	form2.Name = "renamed twice"
	if err := st.UpdateSubscriptionForm(ctx, &form2); err != nil {
		t.Fatal(err)
	}
	reloaded, err = st.SubscriptionByID(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Name != "renamed twice" {
		t.Fatalf("form save in reverse order lost the edit: %q", reloaded.Name)
	}
	if reloaded.State != subscription.StateBackfill || !reloaded.NextRunAt.Equal(nextRun2) {
		t.Fatalf("reverse order scheduler state=%q next=%v, want %q/%v",
			reloaded.State, reloaded.NextRunAt, subscription.StateBackfill, nextRun2)
	}
}

func TestSubscriptionNextRunFailureWritebackKeepsFormEdit(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	item := newOrderedSubscription(t, st)
	form := *item
	form.Name = "edited while running"
	if err := st.UpdateSubscriptionForm(ctx, &form); err != nil {
		t.Fatal(err)
	}
	retryAt := time.Now().UTC().Add(15 * time.Minute).Truncate(time.Second)
	if err := st.UpdateSubscriptionNextRun(ctx, item.ID, retryAt); err != nil {
		t.Fatal(err)
	}
	reloaded, err := st.SubscriptionByID(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Name != "edited while running" {
		t.Fatalf("failure writeback overwrote the form: %q", reloaded.Name)
	}
	if !reloaded.NextRunAt.Equal(retryAt) {
		t.Fatalf("next_run_at = %v, want %v", reloaded.NextRunAt, retryAt)
	}
}
