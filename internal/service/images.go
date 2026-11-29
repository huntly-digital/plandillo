package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"image"
	_ "image/jpeg" // registers the JPEG header decoder for image.DecodeConfig
	_ "image/png"
	"net/http"

	"plandillo/internal/store"
)

const (
	maxImageBytes          = 5 << 20   // one screenshot or photo
	maxWorkspaceImageBytes = 256 << 20 // all images of one workspace, trash included
	maxImagePixels         = 50_000_000
)

// sniffImage returns the type of a PNG, JPEG or WebP image judged by its bytes, never by what the client claims.
func sniffImage(data []byte) (string, error) {
	if len(data) == 0 || len(data) > maxImageBytes {
		return "", invalid("image must be between 1 byte and 5 MiB")
	}
	switch typ := http.DetectContentType(data); typ {
	case "image/png", "image/jpeg":
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width < 1 || cfg.Height < 1 {
			return "", invalid("image is not a valid %s", typ)
		}
		if cfg.Width*cfg.Height > maxImagePixels {
			return "", invalid("image must be at most 50 megapixels")
		}
		return typ, nil
	case "image/webp":
		// shortcut: the standard library has no WebP decoder, so only the RIFF container is checked; add golang.org/x/image/webp to decode it.
		if n := binary.LittleEndian.Uint32(data[4:8]); int64(n)+8 > int64(len(data)) || n < 12 {
			return "", invalid("image is not a valid image/webp")
		}
		return typ, nil
	}
	return "", invalid("image must be PNG, JPEG or WebP")
}

// AddTaskImage attaches a screenshot or photo to a live task, within the workspace's image quota.
func (s *Service) AddTaskImage(ctx context.Context, actor, ref string, data []byte) (m store.TaskImage, err error) {
	return s.addTaskImage(ctx, actor, ref, data, maxWorkspaceImageBytes)
}

func (s *Service) addTaskImage(ctx context.Context, actor, ref string, data []byte, quota int64) (m store.TaskImage, err error) {
	if m.ContentType, err = sniffImage(data); err != nil {
		return m, err
	}
	sum := sha256.Sum256(data)
	m.Size, m.Hash, m.Data = int64(len(data)), hex.EncodeToString(sum[:16]), data
	err = s.write(ctx, actor, func(o *op) error {
		t, err := liveTask(o.tx, ref)
		if err != nil {
			return err
		}
		used, err := o.tx.ImageUsage()
		if err != nil {
			return err
		}
		if used+m.Size > quota {
			return &Error{Code: "quota_exceeded", Message: fmt.Sprintf("workspace image limit reached (%d bytes); delete tasks with images and empty the trash to free space", quota)}
		}
		m.TaskID, m.Author, m.CreatedAt = t.ID, o.actor, nowTS()
		if err = o.tx.InsertTaskImage(&m); err != nil {
			return err
		}
		return o.log("image_added", t.ID, t.ProjectID, diff{"image": {nil, m.ID}})
	})
	m.Data = nil
	return m, err
}

// TaskImages lists the images of a live task without their bytes.
func (s *Service) TaskImages(ctx context.Context, ref string) (out []store.TaskImage, err error) {
	err = s.read(ctx, func(tx *store.Tx) error {
		t, err := liveTask(tx, ref)
		if err != nil {
			return err
		}
		out, err = tx.TaskImages(t.ID, TaskPageSize, 0)
		return err
	})
	return
}

// TaskImage reads one image with its bytes. An image of a task in the trash is not found.
func (s *Service) TaskImage(ctx context.Context, id int64) (m store.TaskImage, err error) {
	if id < 1 {
		return m, invalid("provide an image ID from get_task")
	}
	err = s.read(ctx, func(tx *store.Tx) error { m, err = tx.TaskImage(id); return err })
	return
}
