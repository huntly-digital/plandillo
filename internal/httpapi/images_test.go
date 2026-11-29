package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"strconv"
	"testing"
)

// The screenshot is uploaded as JSON, listed with its task and served with its sniffed type, nosniff and private caching.
func TestTaskImagesREST(t *testing.T) {
	e := newEnv(t)
	do(t, "POST", e.srv.URL+"/api/projects", `{"name":"Proj","slug":"proj","key":"PRJ"}`, nil)
	if res := do(t, "POST", e.srv.URL+"/api/tasks", `{"project":"PRJ","title":"bug","area":"issue"}`, nil); res.StatusCode != 201 {
		t.Fatalf("create task: %d", res.StatusCode)
	}
	var shot bytes.Buffer
	if err := png.Encode(&shot, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	body := `{"data":"` + base64.StdEncoding.EncodeToString(shot.Bytes()) + `"}`
	res := do(t, "POST", e.srv.URL+"/api/tasks/PRJ-01/images", body, nil)
	var m struct {
		ID         int64
		Type, Hash string
	}
	if err := json.NewDecoder(res.Body).Decode(&m); err != nil || res.StatusCode != 201 || m.Type != "image/png" || m.Hash == "" {
		t.Fatalf("upload: %d %+v", res.StatusCode, m)
	}
	if res := do(t, "POST", e.srv.URL+"/api/tasks/PRJ-01/images", `{"data":"PGh0bWw+"}`, nil); res.StatusCode != 400 {
		t.Fatalf("html upload: %d", res.StatusCode)
	}
	var task struct{ Images []struct{ ID int64 } }
	if res := do(t, "GET", e.srv.URL+"/api/tasks/PRJ-01", "", nil); json.NewDecoder(res.Body).Decode(&task) != nil || len(task.Images) != 1 || task.Images[0].ID != m.ID {
		t.Fatalf("task images: %+v", task)
	}
	url := e.srv.URL + "/api/task-images/" + strconv.FormatInt(m.ID, 10)
	res = do(t, "GET", url+"?v="+m.Hash, "", nil)
	got, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 || !bytes.Equal(got, shot.Bytes()) || res.Header.Get("Content-Type") != "image/png" ||
		res.Header.Get("X-Content-Type-Options") != "nosniff" || res.Header.Get("Cache-Control") != "private, max-age=31536000, immutable" {
		t.Fatalf("image: %d %v", res.StatusCode, res.Header)
	}
	if res := do(t, "GET", url, "", nil); res.Header.Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("unversioned image cache: %v", res.Header)
	}
	if res := do(t, "GET", e.srv.URL+"/api/task-images/999", "", nil); res.StatusCode != 404 {
		t.Fatalf("missing image: %d", res.StatusCode)
	}
}
