package service

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
	"image/png"
	"strconv"
	"testing"
	"time"

	"plandillo/internal/events"
	"plandillo/internal/store"
)

func testPNG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 4, 3))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func testWebP() []byte {
	b := append([]byte("RIFF\x00\x00\x00\x00WEBPVP8L"), make([]byte, 10)...)
	binary.LittleEndian.PutUint32(b[4:8], uint32(len(b)-8))
	return b
}

// Images are typed by their bytes: PNG, JPEG and WebP pass, anything else (or a broken header) does not.
func TestTaskImageTypesAndSize(t *testing.T) {
	s := newSvc(t)
	p := mustProject(t, s, "qa")
	task := mustTasks(t, s, ActorDenis, NewTask{Project: p.Key, Title: "bug"})[0]
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewGray(image.Rect(0, 0, 2, 2)), nil); err != nil {
		t.Fatal(err)
	}
	for want, data := range map[string][]byte{"image/png": testPNG(t), "image/jpeg": jpg.Bytes(), "image/webp": testWebP()} {
		m, err := s.AddTaskImage(ctx, ActorDenis, task.Code, data)
		if err != nil || m.ContentType != want || m.Size != int64(len(data)) {
			t.Fatalf("%s: %+v %v", want, m, err)
		}
		got, err := s.TaskImage(ctx, m.ID)
		if err != nil || !bytes.Equal(got.Data, data) || got.ContentType != want {
			t.Fatalf("read %s: %v", want, err)
		}
	}
	gif := []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;")
	brokenPNG := append([]byte("\x89PNG\r\n\x1a\n"), "not a header"...)
	html := []byte("<html><script>alert(1)</script>")
	tooBig := append(testPNG(t), make([]byte, maxImageBytes)...)
	for name, data := range map[string][]byte{"gif": gif, "broken png": brokenPNG, "html": html, "empty": nil, "too big": tooBig} {
		if _, err := s.AddTaskImage(ctx, ActorDenis, task.Code, data); ErrorCode(err) != "invalid_argument" {
			t.Errorf("%s: %v, want invalid_argument", name, err)
		}
	}
	d, err := s.LiveTaskPage(ctx, task.Code, 20, ReadPage{})
	if err != nil || len(d.Images) != 3 || d.Images[0].Data != nil {
		t.Fatalf("task images %+v %v", d.Images, err)
	}
}

func TestTaskImageQuotaAndPurge(t *testing.T) {
	s := newSvc(t)
	p := mustProject(t, s, "qa")
	ts := mustTasks(t, s, ActorDenis, NewTask{Project: p.Key, Title: "one"}, NewTask{Project: p.Key, Title: "two"})
	img := testPNG(t)
	quota := int64(len(img))
	first, err := s.addTaskImage(ctx, ActorDenis, ts[0].Code, img, quota)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.addTaskImage(ctx, ActorDenis, ts[1].Code, img, quota); ErrorCode(err) != "quota_exceeded" {
		t.Fatalf("over quota: %v", err)
	}
	if _, err = s.DeleteTasks(ctx, ActorDenis, []string{ts[0].Code}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.TaskImage(ctx, first.ID); ErrorCode(err) != "not_found" {
		t.Fatalf("image of a trashed task: %v", err)
	}
	if _, err = s.addTaskImage(ctx, ActorDenis, ts[1].Code, img, quota); ErrorCode(err) != "quota_exceeded" {
		t.Fatalf("the trash still holds the image: %v", err)
	}
	if _, err = s.PurgeTrash(ctx, reviewedTrash(t, s)); err != nil {
		t.Fatal(err)
	}
	if _, err = s.addTaskImage(ctx, ActorDenis, ts[1].Code, img, quota); err != nil {
		t.Fatal("purge did not release the quota:", err)
	}
}

// Another workspace on the same database cannot read the image or attach one to the task.
func TestTaskImageStaysInItsWorkspace(t *testing.T) {
	s := newSvc(t)
	p := mustProject(t, s, "qa")
	task := mustTasks(t, s, ActorDenis, NewTask{Project: p.Key, Title: "bug"})[0]
	m, err := s.AddTaskImage(ctx, ActorDenis, task.Code, testPNG(t))
	if err != nil {
		t.Fatal(err)
	}
	name := "Other"
	sp, err := s.st.ChangeSpace(ctx, 1, 0, store.SpaceChange{Name: &name})
	if err != nil {
		t.Fatal(err)
	}
	other := New(s.st.ForWorkspace(sp.ID), events.NewBus(), time.UTC)
	if _, err = other.TaskImage(ctx, m.ID); ErrorCode(err) != "not_found" {
		t.Fatalf("other workspace read the image: %v", err)
	}
	for _, ref := range []string{task.Code, strconv.FormatInt(task.ID, 10)} {
		if _, err = other.AddTaskImage(ctx, ActorDenis, ref, testPNG(t)); ErrorCode(err) != "not_found" {
			t.Fatalf("other workspace attached an image to %s: %v", ref, err)
		}
		if _, err = other.TaskImages(ctx, ref); ErrorCode(err) != "not_found" {
			t.Fatalf("other workspace listed images of %s: %v", ref, err)
		}
	}
}
