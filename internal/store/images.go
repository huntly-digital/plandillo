package store

import (
	"database/sql"
	"errors"
)

// TaskImage is a screenshot or photo attached to a task. Data is filled only when the bytes are read.
type TaskImage struct {
	ID          int64  `json:"id"`
	TaskID      int64  `json:"-"`
	ContentType string `json:"type"`
	Size        int64  `json:"bytes"`
	Hash        string `json:"hash"`
	Author      string `json:"author"`
	CreatedAt   string `json:"created_at"`
	Data        []byte `json:"-"`
}

const imageCols = "i.id,i.task_id,i.content_type,i.size,i.hash,i.author,i.created_at"

// liveImage hides images of a task in the trash or in a project in the trash, like HTML documents.
const liveImage = " FROM task_images i JOIN tasks t ON t.workspace_id=i.workspace_id AND t.id=i.task_id JOIN projects p ON p.workspace_id=t.workspace_id AND p.id=t.project_id" +
	" WHERE i.workspace_id=:workspace AND t.deleted_at IS NULL AND p.deleted_at IS NULL"

func (t *Tx) TaskImages(taskID int64, limit, offset int) ([]TaskImage, error) {
	rows, err := t.tx.Query("SELECT "+imageCols+liveImage+" AND i.task_id=? ORDER BY i.id LIMIT ? OFFSET ?", taskID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []TaskImage{}
	for rows.Next() {
		var m TaskImage
		if err := rows.Scan(&m.ID, &m.TaskID, &m.ContentType, &m.Size, &m.Hash, &m.Author, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (t *Tx) TaskImage(id int64) (m TaskImage, err error) {
	err = t.tx.QueryRow("SELECT "+imageCols+",i.data"+liveImage+" AND i.id=?", id).
		Scan(&m.ID, &m.TaskID, &m.ContentType, &m.Size, &m.Hash, &m.Author, &m.CreatedAt, &m.Data)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

// ImageUsage is the total size of the workspace's images, those of tasks in the trash included.
func (t *Tx) ImageUsage() (used int64, err error) {
	err = t.tx.QueryRow("SELECT coalesce(sum(size),0) FROM task_images WHERE workspace_id=:workspace").Scan(&used)
	return
}

func (t *Tx) InsertTaskImage(m *TaskImage) error {
	return t.tx.QueryRow("INSERT INTO task_images(workspace_id,task_id,content_type,size,hash,author,created_at,data) VALUES (:workspace,?,?,?,?,?,?,?) RETURNING id",
		m.TaskID, m.ContentType, m.Size, m.Hash, m.Author, m.CreatedAt, m.Data).Scan(&m.ID)
}
