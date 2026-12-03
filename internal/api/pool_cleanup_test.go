package api_test

import (
	"context"
	"net/http"
	"testing"

	"mgb-light/internal/domain"
)

func TestResourcePoolCleanupScopes(t *testing.T) {
	env := newEnvironment(t, nil)
	ctx := context.Background()
	st := env.app.Store
	movie := domain.Movie{NormalizedCode: "POOL-001", Title: "Pool cleanup"}
	if err := st.UpsertMovie(ctx, &movie); err != nil {
		t.Fatal(err)
	}
	post := func(source, id string) domain.ContentPost {
		return domain.ContentPost{SourceID: source, ExternalID: id, Title: id, URL: "https://fixture.invalid/" + id}
	}
	resource := func(hash string) domain.Resource {
		return domain.Resource{AssetType: "magnet", URI: "magnet:?xt=urn:btih:" + hash, Infohash: hash, MovieID: movie.ID}
	}
	single := resource("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	shared := resource("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	delivered := resource("cccccccccccccccccccccccccccccccccccccccc")
	prior := post("agaghhh", "old")
	if err := st.SaveContentBundle(ctx, &prior, nil); err != nil {
		t.Fatal(err)
	}
	legacy := domain.ImportJob{ID: "legacy", Status: "completed"}
	if err := st.CreateImportJob(ctx, &legacy); err != nil {
		t.Fatal(err)
	}
	batch := domain.ImportJob{ID: "batch", TracksPoolData: true, Status: "completed"}
	if err := st.CreateImportJob(ctx, &batch); err != nil {
		t.Fatal(err)
	}
	rows, err := st.ApplyImportRowsForJob(ctx, batch.ID, []domain.ImportRow{
		{Post: post("agaghhh", "new"), Resources: []domain.Resource{single, shared, delivered}},
		{Post: prior, Resources: []domain.Resource{single}},
		{Post: post("agaghhh", "reused")},
	})
	if err != nil {
		t.Fatal(err)
	}
	reused := post("agaghhh", "reused")
	if err := st.SaveContentBundle(ctx, &reused, nil); err != nil {
		t.Fatal(err)
	}
	other := post("sehuatang", "other")
	if err := st.SaveContentBundle(ctx, &other, []domain.Resource{shared}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertDeliveryTarget(ctx, "qb-test", "qbittorrent", "Test", true); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertDeliveryJob(ctx, "history", movie.ID, rows[0].ResourceIDs[2], "qb-test", "/downloads", "deliver", "succeeded"); err != nil {
		t.Fatal(err)
	}
	token := env.csrf(t)
	const endpoint = "/api/resource-pool/cleanup"
	cleanup := func(payload map[string]string, expectedStatus int, posts, resources, retained float64) {
		t.Helper()
		status, body, _ := env.request(t, http.MethodPost, endpoint, payload, token)
		if status != expectedStatus {
			t.Fatalf("cleanup HTTP %d: %#v", status, body)
		}
		if status != http.StatusAccepted {
			return
		}
		id := body["id"].(string)
		waitTaskDone(t, env, id)
		_, task, _ := env.request(t, http.MethodGet, "/api/tasks/"+id, nil, "")
		result, _ := task["result"].(map[string]any)
		if task["state"] != "succeeded" || result["posts_deleted"] != posts || result["resources_deleted"] != resources || result["resources_retained"] != retained {
			t.Fatalf("cleanup task = %#v", task)
		}
	}
	cleanup(map[string]string{"scope": "all"}, http.StatusBadRequest, 0, 0, 0)
	cleanup(map[string]string{"scope": "source", "source": "avfan", "confirm": "avfan"}, http.StatusBadRequest, 0, 0, 0)
	cleanup(map[string]string{"scope": "import", "job_id": "legacy", "confirm": "legacy"}, http.StatusConflict, 0, 0, 0)
	cleanup(map[string]string{"scope": "import", "job_id": "batch", "confirm": "batch"}, http.StatusAccepted, 1, 1, 2)
	priorLinks, err := st.ResourcesForPost(ctx, prior.ID)
	if err != nil || len(priorLinks) != 0 {
		t.Fatalf("old post links = %v, error = %v", priorLinks, err)
	}
	otherLinks, err := st.ResourcesForPost(ctx, other.ID)
	if err != nil || len(otherLinks) != 1 || otherLinks[0].ID != rows[0].ResourceIDs[1] {
		t.Fatalf("shared link = %v, error = %v", otherLinks, err)
	}
	export, err := st.ExportExchange(ctx, "", "sehuatang", 100, false)
	if err != nil || len(export.Resources) != 1 || export.Resources[0].PostID != other.ID {
		t.Fatalf("shared pool export = %#v, error = %v", export, err)
	}
	cleanup(map[string]string{"scope": "source", "source": "agaghhh", "confirm": "agaghhh"}, http.StatusAccepted, 2, 0, 2)
	cleanup(map[string]string{"scope": "all", "confirm": "清空资源池"}, http.StatusAccepted, 1, 1, 1)
	cleanup(map[string]string{"scope": "all", "confirm": "清空资源池"}, http.StatusAccepted, 0, 0, 1)
	stats, err := st.CollectionStatsForSources(ctx, []string{"sehuatang", "agaghhh"})
	if err != nil || stats.Posts != 0 || stats.Resources != 0 {
		t.Fatalf("pool after clear = %#v, error = %v", stats, err)
	}
	export, err = st.ExportExchange(ctx, "", "agaghhh", 100, false)
	if err != nil || len(export.Resources) != 0 || len(export.Posts) != 0 {
		t.Fatalf("cleared pool export = %#v, error = %v", export, err)
	}
	if _, err := st.DeliveryJobByID(ctx, "history"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.MovieByID(ctx, movie.ID); err != nil {
		t.Fatal(err)
	}
}
