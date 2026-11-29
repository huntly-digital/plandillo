package httpapi

import (
	"net/http"
	"strings"

	"plandillo/internal/service"
)

// "Run in Codex" for the owner (session) and for the runner on their computer (runner token, /api/runner/*).

func (a *api) taskLaunch(r *http.Request) (any, error) {
	return a.svc.TaskLaunch(r.Context(), taskRef(r))
}

func (a *api) queueLaunch(r *http.Request) (any, error) {
	var in struct {
		Prompt string `json:"prompt"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	l, isNew, err := a.svc.QueueLaunch(r.Context(), taskRef(r), in.Prompt)
	if isNew {
		return created{l}, err
	}
	return l, err
}

func (a *api) cancelLaunch(r *http.Request) (any, error) {
	return a.svc.CancelLaunch(r.Context(), taskRef(r))
}

func (a *api) createRunnerToken(r *http.Request) (any, error) {
	tok, err := a.svc.CreateRunnerToken(r.Context())
	return created{map[string]string{"token": tok}}, err
}

func runnerToken(r *http.Request) string {
	return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
}

// runnerClaim waits up to service.LaunchWait for a launch unless the body says "wait": false; 204 means none.
func (a *api) runnerClaim(r *http.Request) (any, error) {
	in := struct {
		service.RunnerClaim
		Wait *bool `json:"wait"`
	}{}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	wait := service.LaunchWait
	if in.Wait != nil && !*in.Wait {
		wait = 0
	}
	l, err := a.svc.ClaimLaunch(r.Context(), runnerToken(r), in.RunnerClaim, wait)
	if l == nil && err == nil {
		return none{}, nil
	}
	return l, err
}

func (a *api) runnerReport(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var in service.LaunchReport
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return a.svc.ReportLaunch(r.Context(), runnerToken(r), id, in)
}
