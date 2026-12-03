package api_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"mgb-light/internal/tasks"
)

func TestArchivedTaskLog(t *testing.T) {
	env := newEnvironment(t, nil)
	ctx := context.Background()
	started := time.Now().UTC()
	finished := started.Add(time.Second)
	log := tasks.Log{
		Task: tasks.Operation{
			ID: "archived-task", Kind: "test", Label: "CSV import", State: tasks.StateSucceeded,
			Progress: 100, StartedAt: started, FinishedAt: finished, Result: "not part of the log",
		},
		Timeline: tasks.Timeline{Entries: []tasks.LogEntry{
			{At: started, Event: "started"},
			{At: finished, Event: "succeeded", Progress: 100},
		}},
	}
	if err := env.app.Store.SaveTaskLog(ctx, log); err != nil {
		t.Fatal(err)
	}
	history, err := env.app.Store.RecentTaskSummaries(ctx)
	if err != nil || len(history) != 1 || history[0].ID != log.Task.ID || history[0].Result != nil {
		t.Fatalf("task summaries = %#v, error = %v", history, err)
	}
	env.app.Tasks.RestoreHistory(history)
	status, body, _ := env.request(t, http.MethodGet, "/api/tasks/archived-task/logs", nil, "")
	task, _ := body["task"].(map[string]any)
	entries, _ := body["entries"].([]any)
	if status != http.StatusOK || task["progress"] != float64(100) || task["result"] != nil || len(entries) != 2 {
		t.Fatalf("task log status = %d, body = %#v", status, body)
	}
	status, _, _ = env.request(t, http.MethodGet, "/api/tasks/missing/logs", nil, "")
	if status != http.StatusNotFound {
		t.Fatalf("missing task log status = %d", status)
	}
}
