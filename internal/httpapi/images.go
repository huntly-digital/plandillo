package httpapi

import (
	"net/http"

	"plandillo/internal/service"
	"plandillo/internal/store"
)

// Base64 in JSON: the browser guard accepts only application/json writes.
const imageJSONLimit = 7 << 20

func (a *api) addTaskImage(r *http.Request) (any, error) {
	var in struct {
		Data []byte `json:"data"`
	}
	if err := decodeLimited(r, &in, imageJSONLimit); err != nil {
		return nil, err
	}
	m, err := a.svc.AddTaskImage(r.Context(), service.ActorDenis, taskRef(r), in.Data)
	if err != nil {
		return nil, err
	}
	return created{m}, nil
}

func (a *api) taskImages(r *http.Request) (any, error) {
	return a.svc.TaskImages(r.Context(), taskRef(r))
}

type imageBytes store.TaskImage

func (a *api) taskImage(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	m, err := a.svc.TaskImage(r.Context(), id)
	return imageBytes(m), err
}

func writeImage(w http.ResponseWriter, r *http.Request, m imageBytes) {
	// The UI asks for ?v=<content hash>: that URL never changes meaning, so the browser may keep it.
	if r.URL.Query().Get("v") == m.Hash {
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "private, no-cache")
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", m.ContentType)
	_, _ = w.Write(m.Data) // headers are sent; nothing left to report to
}
