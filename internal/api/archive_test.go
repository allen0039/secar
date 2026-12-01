package api_test

import (
	"archive/zip"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeFixtureZip(t *testing.T, path string, members map[string]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	writer := zip.NewWriter(file)
	for name, body := range members {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveRulesAndExtraction(t *testing.T) {
	env := newEnvironment(t, nil)
	token := env.csrf(t)

	watch := t.TempDir()
	output := t.TempDir()
	source := filepath.Join(watch, "SSIS-100.zip")
	writeFixtureZip(t, source, map[string]string{
		"SSIS-100/SSIS-100.mp4": "payload",
		"SSIS-100/chs.ass":      "subs",
	})
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(source, old, old); err != nil {
		t.Fatal(err)
	}

	status, body, _ := env.request(t, http.MethodPost, "/api/archive/rules", map[string]any{
		"name": "watch", "watch_path": watch, "output_path": output,
		"enabled": true, "min_age_seconds": 60,
	}, token)
	if status != http.StatusOK {
		t.Fatalf("create archive rule status=%d body=%#v", status, body)
	}
	ruleID, _ := body["id"].(string)
	if ruleID == "" {
		t.Fatalf("archive rule id missing: %#v", body)
	}

	status, body, _ = env.request(t, http.MethodGet, "/api/archive/rules", nil, "")
	if status != http.StatusOK || len(body["rules"].([]any)) != 1 {
		t.Fatalf("list archive rules status=%d body=%#v", status, body)
	}

	status, body, _ = env.request(t, http.MethodPost, "/api/archive/extract", nil, token)
	if status != http.StatusAccepted {
		t.Fatalf("archive extract status=%d body=%#v", status, body)
	}
	taskID, _ := body["id"].(string)
	if taskID == "" {
		t.Fatalf("archive extract task id missing: %#v", body)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		operation, ok := env.app.Tasks.Get(taskID)
		if ok && operation.State != "running" {
			if operation.State != "succeeded" {
				t.Fatalf("archive extract task state=%s error=%s", operation.State, operation.Error)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("archive extract task did not finish: %#v", operation)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Each archive expands into output/<archive-basename>/..., and a single
	// repeated top-level folder inside the archive is folded away.
	if _, err := os.Stat(filepath.Join(output, "SSIS-100", "SSIS-100.mp4")); err != nil {
		t.Fatalf("extracted member missing: %v", err)
	}
	status, body, _ = env.request(t, http.MethodGet, "/api/archive/runs?limit=5", nil, "")
	if status != http.StatusOK {
		t.Fatalf("list archive runs status=%d body=%#v", status, body)
	}
	runs := body["runs"].([]any)
	if len(runs) != 1 {
		t.Fatalf("runs=%#v", runs)
	}
	first := runs[0].(map[string]any)
	if first["status"] != "succeeded" || first["extracted"] != float64(1) {
		t.Fatalf("run=%#v", first)
	}

	status, _, _ = env.request(t, http.MethodDelete, "/api/archive/rules/"+ruleID, nil, token)
	if status != http.StatusNoContent {
		t.Fatalf("delete archive rule status=%d", status)
	}
}

func TestArchiveRuleValidation(t *testing.T) {
	env := newEnvironment(t, nil)
	token := env.csrf(t)
	status, body, _ := env.request(t, http.MethodPost, "/api/archive/rules", map[string]any{
		"name": "bad", "watch_path": "", "output_path": "",
	}, token)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("status=%d body=%#v", status, body)
	}
}
