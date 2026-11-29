package store

import (
	"context"
	"encoding/json"
)

// Launch is a "Run in Codex" request: the owner queues it, a runner on their computer claims it and reports the
// Codex thread it started. Prompt is sent only to the runner that claims it.
type Launch struct {
	ID        int64  `json:"id"`
	TaskID    int64  `json:"-"`
	Task      string `json:"task"`
	Repo      string `json:"repo"`
	Prompt    string `json:"prompt,omitempty"`
	State     string `json:"state"`
	Runner    string `json:"runner"`
	ThreadID  string `json:"thread_id"`
	Error     string `json:"error"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

const launchCols = "l.id,l.task_id,p.key || '-' || printf('%02d', t.number),l.repo,l.prompt,l.state,l.runner,l.thread_id,l.error,l.created_at,l.updated_at"

const launchFrom = " FROM launch_requests l JOIN tasks t ON t.workspace_id=l.workspace_id AND t.id=l.task_id JOIN projects p ON p.workspace_id=t.workspace_id AND p.id=t.project_id" +
	" WHERE l.workspace_id=:workspace"

func scanLaunch(row scanner) (l Launch, err error) {
	err = notFoundIf(row.Scan(&l.ID, &l.TaskID, &l.Task, &l.Repo, &l.Prompt, &l.State, &l.Runner, &l.ThreadID, &l.Error, &l.CreatedAt, &l.UpdatedAt))
	return
}

// LatestLaunch is the newest request of a task.
func (t *Tx) LatestLaunch(taskID int64) (Launch, error) {
	return scanLaunch(t.tx.QueryRow("SELECT "+launchCols+launchFrom+" AND l.task_id=? ORDER BY l.id DESC LIMIT 1", taskID))
}

func (t *Tx) GetLaunch(id int64) (Launch, error) {
	return scanLaunch(t.tx.QueryRow("SELECT "+launchCols+launchFrom+" AND l.id=?", id))
}

func (t *Tx) InsertLaunch(l *Launch) error {
	return t.tx.QueryRow("INSERT INTO launch_requests(workspace_id,task_id,repo,prompt,state,created_at,updated_at) VALUES (:workspace,?,?,?,?,?,?) RETURNING id",
		l.TaskID, l.Repo, l.Prompt, l.State, l.CreatedAt, l.UpdatedAt).Scan(&l.ID)
}

// UpdateLaunch writes the state fields of l if the request is still in state from; false means it is not.
func (t *Tx) UpdateLaunch(l Launch, from ...string) (bool, error) {
	states, err := json.Marshal(from)
	if err != nil {
		return false, err
	}
	res, err := t.tx.Exec("UPDATE launch_requests SET state=?,runner=?,thread_id=?,error=?,updated_at=? WHERE workspace_id=:workspace AND id=? AND state IN ("+t.jsonValues()+")",
		l.State, l.Runner, l.ThreadID, l.Error, l.UpdatedAt, l.ID, string(states))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// NextQueuedLaunch is the oldest queued request for one of repos whose task is not in the trash.
func (t *Tx) NextQueuedLaunch(repos []string) (Launch, error) {
	list, err := json.Marshal(repos)
	if err != nil {
		return Launch{}, err
	}
	return scanLaunch(t.tx.QueryRow("SELECT "+launchCols+launchFrom+" AND l.state='queued' AND t.deleted_at IS NULL AND p.deleted_at IS NULL AND l.repo IN ("+t.jsonValues()+") ORDER BY l.id LIMIT 1", string(list)))
}

// TouchLaunch records that the runner still works on an open request.
func (t *Tx) TouchLaunch(id int64, at string) error {
	_, err := t.tx.Exec("UPDATE launch_requests SET updated_at=? WHERE workspace_id=:workspace AND id=? AND state IN ('claimed','running')", at, id)
	return err
}

// Errors of requests that ExpireLaunches ends.
const (
	LaunchExpired = "no runner took the request in time"
	LaunchSilent  = "the runner stopped reporting"
)

// ExpireLaunches ends queued requests created before queuedBefore and claimed or running ones the runner last
// reported before silentBefore.
func (t *Tx) ExpireLaunches(now, queuedBefore, silentBefore string) error {
	if _, err := t.tx.Exec("UPDATE launch_requests SET state='expired',error=?,updated_at=? WHERE workspace_id=:workspace AND state='queued' AND created_at<?", LaunchExpired, now, queuedBefore); err != nil {
		return err
	}
	_, err := t.tx.Exec("UPDATE launch_requests SET state='failed',error=?,updated_at=? WHERE workspace_id=:workspace AND state IN ('claimed','running') AND updated_at<?", LaunchSilent, now, silentBefore)
	return err
}

// jsonValues is a subquery over the elements of a JSON array of strings passed as one argument.
func (t *Tx) jsonValues() string {
	if t.tx.Postgres() {
		return "SELECT jsonb_array_elements_text(?::jsonb)"
	}
	return "SELECT value FROM json_each(?)"
}

// SpaceByRunnerToken finds the active workspace whose runner token has this digest.
func (s *Store) SpaceByRunnerToken(ctx context.Context, digest string) (Space, error) {
	return scanSpace(s.db.ReadQueryRowContext(ctx, "SELECT "+spaceColumns+" FROM workspaces WHERE id=(SELECT workspace_id FROM settings WHERE key='runner_token_digest' AND value=?) AND archived_at IS NULL AND EXISTS(SELECT 1 FROM users WHERE users.id=owner_user_id AND is_active=1)", digest))
}
