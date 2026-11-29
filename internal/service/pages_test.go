package service

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"plandillo/internal/store"
)

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	e, ok := err.(*Error)
	if !ok || e.Code != code {
		t.Fatalf("want %s error, got %v", code, err)
	}
}

func TestPageTitleUniqueIgnoringCase(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	if _, err := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "Настройки"}); err != nil {
		t.Fatal(err)
	}
	_, err := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "настройки"})
	wantCode(t, err, "validation")
}

func TestPageTitleRejectsBrackets(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	for _, title := range []string{"a]]b", "a[b", "a\nb", "", strings.Repeat("я", 121)} {
		_, err := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: title})
		wantCode(t, err, "validation")
	}
	if _, err := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: strings.Repeat("я", 120)}); err != nil {
		t.Fatal(err)
	}
}

func TestPageBodyTooLarge(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	_, err := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "x", BodyMD: strings.Repeat("a", 204801)})
	wantCode(t, err, "validation")
	if _, err := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "x", BodyMD: strings.Repeat("a", 204800)}); err != nil {
		t.Fatal(err)
	}
}

func TestPageParentRules(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	mustProject(t, s, "b")
	other, err := s.CreatePage(ctx, ActorDenis, "b", PageInput{Title: "other"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "x", ParentID: &other.ID})
	wantCode(t, err, "validation")

	a, _ := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "A"})
	b, err := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "B", ParentID: &a.ID})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.UpdatePage(ctx, ActorDenis, a.ID, PagePatch{ParentID: &b.ID})
	wantCode(t, err, "validation")
	_, err = s.UpdatePage(ctx, ActorDenis, a.ID, PagePatch{ParentID: &a.ID})
	wantCode(t, err, "validation")

	zero := int64(0)
	got, err := s.UpdatePage(ctx, ActorDenis, b.ID, PagePatch{ParentID: &zero})
	if err != nil || got.ParentID != nil {
		t.Fatalf("detach: %v %+v", err, got)
	}
}

func TestUpdatePageConflict(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	p, _ := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "A"})
	_, err := s.UpdatePage(ctx, ActorDenis, p.ID, PagePatch{BodyMD: ptr("x"), ExpectedUpdatedAt: "2000-01-01T00:00:00.000Z"})
	wantCode(t, err, "conflict")
	got, err := s.UpdatePage(ctx, ActorDenis, p.ID, PagePatch{BodyMD: ptr("x"), ExpectedUpdatedAt: p.UpdatedAt})
	if err != nil || got.UpdatedAt == p.UpdatedAt || got.BodyMD != "x" {
		t.Fatalf("update: %v %+v", err, got)
	}
	_, err = s.UpdatePage(ctx, ActorDenis, p.ID, PagePatch{BodyMD: ptr("stale"), ExpectedUpdatedAt: p.UpdatedAt})
	wantCode(t, err, "conflict")
}

func TestPageLayout(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	mustProject(t, s, "b")
	create := func(project, title string, parent *int64) store.Page {
		t.Helper()
		p, err := s.CreatePage(ctx, ActorDenis, project, PageInput{Title: title, ParentID: parent, BodyMD: "- [ ] review"})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	overview := create("a", "Overview", nil)
	first := create("a", "Sync", &overview.ID)
	middle := create("a", "Deploy", &overview.ID)
	review := create("a", "Review", &overview.ID)
	child := create("a", "Checklist", &review.ID)
	other := create("b", "Other project", nil)
	apply := func(id int64, layout PageLayout) {
		t.Helper()
		if err := s.SetPageLayout(ctx, ActorDenis, id, layout); err != nil {
			t.Fatal(err)
		}
	}
	checkOrder := func(want ...int64) {
		t.Helper()
		all, err := s.ListPages(ctx, "a")
		if err != nil {
			t.Fatal(err)
		}
		var got []int64
		for _, p := range all {
			if samePage(p.ParentID, &overview.ID) {
				got = append(got, p.ID)
			}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("children: got %v, want %v", got, want)
		}
	}
	apply(review.ID, PageLayout{BeforeID: first.ID})
	apply(review.ID, PageLayout{BeforeID: first.ID})
	checkOrder(review.ID, first.ID, middle.ID)
	apply(review.ID, PageLayout{Pinned: ptr(true)})
	d, err := s.GetPage(ctx, review.ID)
	if err != nil || !d.Pinned || d.UpdatedAt != review.UpdatedAt || d.BodyMD != review.BodyMD {
		t.Fatalf("layout affected content: %+v %v", d, err)
	}
	if d, err := s.GetPage(ctx, child.ID); err != nil || !samePage(d.ParentID, &review.ID) {
		t.Fatalf("lost subtree: %+v %v", d, err)
	}
	apply(review.ID, PageLayout{AfterID: first.ID})
	for _, invalid := range []PageLayout{{}, {BeforeID: review.ID}, {AfterID: child.ID}, {BeforeID: other.ID}, {BeforeID: overview.ID},
		{BeforeID: first.ID, AfterID: middle.ID}, {Pinned: ptr(false), AfterID: first.ID}} {
		wantCode(t, s.SetPageLayout(ctx, ActorDenis, review.ID, invalid), "validation")
	}
	checkOrder(first.ID, review.ID, middle.ID)
	draft, err := s.UpdatePage(ctx, ActorDenis, review.ID, PagePatch{BodyMD: ptr("- [x] review"), ExpectedUpdatedAt: review.UpdatedAt})
	if err != nil || !draft.Pinned {
		t.Fatalf("saving a draft after a pin: %+v %v", draft, err)
	}
	apply(review.ID, PageLayout{Pinned: ptr(false)})
	if d, err := s.GetPage(ctx, review.ID); err != nil || d.Pinned || d.BodyMD != draft.BodyMD {
		t.Fatalf("unpin: %+v %v", d, err)
	}
	root := create("a", "Second root", nil)
	apply(root.ID, PageLayout{BeforeID: overview.ID})
	if d, err := s.GetPage(ctx, root.ID); err != nil || d.Position >= overview.Position || d.ParentID != nil {
		t.Fatalf("root order: %+v %v", d, err)
	}
}

func TestListPagesBlanksBodiesAndDelete(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	p, _ := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "A", BodyMD: "text"})
	l, err := s.ListPages(ctx, "a")
	if err != nil || len(l) != 1 || l[0].BodyMD != "" {
		t.Fatalf("list: %v %+v", err, l)
	}
	if err := s.DeletePage(ctx, ActorDenis, p.ID); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.ListPages(ctx, "a"); len(l) != 0 {
		t.Fatalf("not deleted: %+v", l)
	}
}

func TestPurgeProjectWithPages(t *testing.T) {
	s := newSvc(t)
	p := mustProject(t, s, "a")
	a, _ := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "A"})
	if _, err := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "B", ParentID: &a.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteProject(ctx, ActorDenis, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PurgeTrash(ctx, reviewedTrash(t, s)); err != nil {
		t.Fatal(err)
	}
}

// PLD-72: an old /t/<id> link or page_id must not reach a newer, unrelated task or page after a final purge.
func TestPurgedIDsAreNeverReused(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	ts := mustTasks(t, s, ActorDenis, NewTask{Project: "a", Title: "keep"}, NewTask{Project: "a", Title: "purge 1"}, NewTask{Project: "a", Title: "purge 2"})
	if _, err := s.DeleteTasks(ctx, ActorDenis, []string{id(ts[1].ID), id(ts[2].ID)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PurgeTrash(ctx, reviewedTrash(t, s)); err != nil {
		t.Fatal(err)
	}
	if fresh := mustTasks(t, s, ActorDenis, NewTask{Project: "a", Title: "new"}); fresh[0].ID <= ts[2].ID {
		t.Fatalf("new task got id %d after tasks up to %d were purged", fresh[0].ID, ts[2].ID)
	}
	var pages []int64
	for _, title := range []string{"keep", "delete 1", "delete 2"} {
		pg, err := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: title})
		if err != nil {
			t.Fatal(err)
		}
		pages = append(pages, pg.ID)
	}
	for _, x := range pages[1:] {
		if err := s.DeletePage(ctx, ActorDenis, x); err != nil {
			t.Fatal(err)
		}
	}
	if pg, err := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "new"}); err != nil || pg.ID <= pages[2] {
		t.Fatalf("new page got id %d after pages up to %d were deleted: %v", pg.ID, pages[2], err)
	}
}

func TestParseLinks(t *testing.T) {
	for _, c := range []struct {
		body          string
		titles, codes []string
	}{
		{"[[Настройки]] и [[настройки]]", []string{"настройки"}, nil},
		{"TRK-07 TRK-070", nil, []string{"TRK-07", "TRK-070"}},
		{"xTRK-07", nil, nil},
		{"[[]] and [[a\nb]]", nil, nil},
	} {
		titles, codes := parseLinks(c.body)
		if strings.Join(titles, "|") != strings.Join(c.titles, "|") || strings.Join(codes, "|") != strings.Join(c.codes, "|") {
			t.Errorf("%q: got %q %q, want %q %q", c.body, titles, codes, c.titles, c.codes)
		}
	}
}

func TestBacklinksCaseInsensitive(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	a, _ := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "Настройки", BodyMD: "see [[Настройки]]"})
	b, _ := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "B", BodyMD: "go to [[настройки]]"})
	d, err := s.GetPage(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Backlinks) != 1 || d.Backlinks[0].ID != b.ID || d.Backlinks[0].Title != "B" {
		t.Fatalf("backlinks: %+v", d.Backlinks)
	}
	if len(d.Links.Pages) != 1 || d.Links.Pages[0].ID != a.ID {
		t.Fatalf("links: %+v", d.Links)
	}
	_, err = s.GetPage(ctx, 9999)
	wantCode(t, err, "not_found")
	byTitle, err := s.GetPageByTitle(ctx, "a", "НАСТРОЙКИ")
	if err != nil || byTitle.ID != a.ID {
		t.Fatalf("by title: %v %+v", err, byTitle)
	}
	_, err = s.GetPageByTitle(ctx, "a", "нет такой")
	wantCode(t, err, "not_found")
}

func TestTaskCodeBoundary(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	task := mustTasks(t, s, ActorDenis, NewTask{Project: "a", Title: "t"})[0]
	pg, _ := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "P", BodyMD: "only " + task.Code + "0 here"})
	got, err := s.TaskPages(ctx, task.Code)
	if err != nil || len(got) != 0 {
		t.Fatalf("want none: %v %+v", err, got)
	}
	if _, err := s.UpdatePage(ctx, ActorDenis, pg.ID, PagePatch{BodyMD: ptr("see " + task.Code + ".")}); err != nil {
		t.Fatal(err)
	}
	got, err = s.TaskPages(ctx, task.Code)
	if err != nil || len(got) != 1 || got[0].ID != pg.ID || got[0].Title != "P" || got[0].Project != "a" {
		t.Fatalf("want P: %v %+v", err, got)
	}
}

func TestLinksResolveOnlyExisting(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	ts := mustTasks(t, s, ActorDenis, NewTask{Project: "a", Title: "alive"}, NewTask{Project: "a", Title: "gone"})
	if _, err := s.DeleteTasks(ctx, ActorDenis, []string{ts[1].Code}); err != nil {
		t.Fatal(err)
	}
	pg, _ := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "P", BodyMD: "[[Nope]] " + ts[0].Code + " " + ts[1].Code + " ZZZ-99"})
	d, err := s.GetPage(ctx, pg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Links.Pages) != 0 {
		t.Fatalf("pages: %+v", d.Links.Pages)
	}
	if len(d.Links.Tasks) != 1 || d.Links.Tasks[0].Code != ts[0].Code || d.Links.Tasks[0].Title != "alive" {
		t.Fatalf("tasks: %+v", d.Links.Tasks)
	}
}

func TestRenameRewritesLinks(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	mustProject(t, s, "b")
	a, _ := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "Старое", BodyMD: "self [[Старое]]"})
	b, _ := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "B", BodyMD: "x [[старое]] y [[СТАРОЕ]] z [[Другое]]"})
	other, _ := s.CreatePage(ctx, ActorDenis, "b", PageInput{Title: "O", BodyMD: "[[Старое]]"})
	time.Sleep(2 * time.Millisecond)
	if _, err := s.UpdatePage(ctx, ActorDenis, a.ID, PagePatch{Title: ptr("Новое")}); err != nil {
		t.Fatal(err)
	}
	gb, _ := s.GetPage(ctx, b.ID)
	if gb.BodyMD != "x [[Новое]] y [[Новое]] z [[Другое]]" || gb.UpdatedAt == b.UpdatedAt {
		t.Fatalf("sibling: %+v", gb.Page)
	}
	if ga, _ := s.GetPage(ctx, a.ID); ga.BodyMD != "self [[Новое]]" {
		t.Fatalf("renamed page's own links must follow the rename: %q", ga.BodyMD)
	}
	if go2, _ := s.GetPage(ctx, other.ID); go2.BodyMD != "[[Старое]]" {
		t.Fatalf("other project touched: %q", go2.BodyMD)
	}
}

func TestRenameRewritesOwnLinksInPatchedBody(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	a, _ := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "Старое", BodyMD: "old"})
	got, err := s.UpdatePage(ctx, ActorDenis, a.ID, PagePatch{Title: ptr("Новое"), BodyMD: ptr("me [[старое]]")})
	if err != nil || got.BodyMD != "me [[Новое]]" {
		t.Fatalf("%v %q", err, got.BodyMD)
	}
}

func TestRenameRejectsLinkRewritePastBodyLimit(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	links := strings.Repeat("[[T]]", 2000)
	pad := strings.Repeat("a", maxPageBody-len(links))
	target, _ := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "T", BodyMD: "self [[T]]"})
	linking, err := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "Linking", BodyMD: links + pad})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.UpdatePage(ctx, ActorDenis, target.ID, PagePatch{Title: ptr(strings.Repeat("L", maxPageTitle))})
	wantCode(t, err, "validation")
	if !strings.Contains(err.Error(), `"Linking"`) {
		t.Fatalf("error must name the page that would grow: %v", err)
	}
	if g, _ := s.GetPage(ctx, target.ID); g.Title != "T" || g.BodyMD != "self [[T]]" || g.UpdatedAt != target.UpdatedAt {
		t.Fatalf("renamed page changed: %+v", g.Page)
	}
	if g, _ := s.GetPage(ctx, linking.ID); g.BodyMD != links+pad || g.UpdatedAt != linking.UpdatedAt {
		t.Fatalf("linking page changed: %d bytes", len(g.BodyMD))
	}
	// The renamed page's own [[links]] are rewritten too and get the same check.
	self, _ := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "S", BodyMD: strings.Repeat("[[S]]", 2000)})
	_, err = s.UpdatePage(ctx, ActorDenis, self.ID, PagePatch{Title: ptr(strings.Repeat("M", maxPageTitle))})
	wantCode(t, err, "validation")
	if g, _ := s.GetPage(ctx, self.ID); g.Title != "S" {
		t.Fatalf("self-linking page renamed: %+v", g.Page)
	}
	if _, err := s.UpdatePage(ctx, ActorDenis, target.ID, PagePatch{Title: ptr("U")}); err != nil {
		t.Fatalf("same-length rename must still pass: %v", err)
	}
	if g, _ := s.GetPage(ctx, linking.ID); !strings.HasPrefix(g.BodyMD, "[[U]][[U]]") {
		t.Fatalf("links not rewritten: %q", g.BodyMD[:20])
	}
}

func TestRenameUniqueness(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	a, _ := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "Alpha"})
	if _, err := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "Бета"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.UpdatePage(ctx, ActorDenis, a.ID, PagePatch{Title: ptr("бЕТА")})
	wantCode(t, err, "validation")
	if got.ID != 0 {
		t.Fatalf("error must return zero page: %+v", got)
	}
	if got, err = s.UpdatePage(ctx, ActorDenis, a.ID, PagePatch{Title: ptr("ALPHA")}); err != nil || got.Title != "ALPHA" {
		t.Fatalf("case variant of own title: %v %+v", err, got)
	}
}

func TestDeletePageReparentsChildren(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	root, _ := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "root"})
	mid, _ := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "mid", ParentID: &root.ID})
	kid, _ := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "kid", ParentID: &mid.ID})
	if err := s.DeletePage(ctx, ActorDenis, mid.ID); err != nil {
		t.Fatal(err)
	}
	if d, _ := s.GetPage(ctx, kid.ID); d.ParentID == nil || *d.ParentID != root.ID {
		t.Fatalf("kid parent: %v", d.ParentID)
	}
	if err := s.DeletePage(ctx, ActorDenis, root.ID); err != nil {
		t.Fatal(err)
	}
	if d, _ := s.GetPage(ctx, kid.ID); d.ParentID != nil {
		t.Fatalf("kid must be top level, got %d", *d.ParentID)
	}
	wantCode(t, s.DeletePage(ctx, ActorDenis, 9999), "not_found")
}

func TestWritePageUpserts(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	first, created, err := s.WritePage(ctx, ActorDenis, "a", WritePageInput{Title: "Архитектура", BodyMD: "v1"})
	if err != nil || !created || first.BodyMD != "v1" || first.ParentID != nil {
		t.Fatalf("create: %v %v %+v", err, created, first)
	}
	time.Sleep(2 * time.Millisecond)
	second, created, err := s.WritePage(ctx, ActorDenis, "a", WritePageInput{Title: "архитектура", BodyMD: "v2"})
	if err != nil || created || second.ID != first.ID || second.BodyMD != "v2" || second.UpdatedAt == first.UpdatedAt {
		t.Fatalf("replace: %v %v %+v", err, created, second)
	}
	if l, _ := s.ListPages(ctx, "a"); len(l) != 1 {
		t.Fatalf("want one page, got %+v", l)
	}

	// parent by title (case-insensitive): on create, kept on update when Parent is empty, moved when set
	kid, created, err := s.WritePage(ctx, ActorDenis, "a", WritePageInput{Title: "Kid", Parent: "АРХИТЕКТУРА"})
	if err != nil || !created || kid.ParentID == nil || *kid.ParentID != first.ID {
		t.Fatalf("parent on create: %v %v %+v", err, created, kid)
	}
	kid, _, err = s.WritePage(ctx, ActorDenis, "a", WritePageInput{Title: "Kid", BodyMD: "x"})
	if err != nil || kid.ParentID == nil || *kid.ParentID != first.ID {
		t.Fatalf("empty parent must keep it: %v %+v", err, kid)
	}
	other, _, _ := s.WritePage(ctx, ActorDenis, "a", WritePageInput{Title: "Other"})
	kid, _, err = s.WritePage(ctx, ActorDenis, "a", WritePageInput{Title: "Kid", Parent: "other"})
	if err != nil || kid.ParentID == nil || *kid.ParentID != other.ID {
		t.Fatalf("move: %v %+v", err, kid)
	}

	_, _, err = s.WritePage(ctx, ActorDenis, "a", WritePageInput{Title: "Kid", Parent: "нет такой"})
	wantCode(t, err, "validation")
	if !strings.Contains(err.Error(), "нет такой") {
		t.Fatalf("message must name the parent: %v", err)
	}
	_, _, err = s.WritePage(ctx, ActorDenis, "a", WritePageInput{Title: "New", Parent: "нет такой"})
	wantCode(t, err, "validation")
	_, _, err = s.WritePage(ctx, ActorDenis, "a", WritePageInput{Title: "Other", Parent: "Kid"}) // cycle
	wantCode(t, err, "validation")
	_, _, err = s.WritePage(ctx, ActorDenis, "a", WritePageInput{Title: "a]]b"})
	wantCode(t, err, "validation")
}

func TestWritePageExpectedUpdatedAt(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	p, _, _ := s.WritePage(ctx, ActorClaude, "a", WritePageInput{Title: "A", BodyMD: "1"})
	_, _, err := s.WritePage(ctx, ActorClaude, "a", WritePageInput{Title: "A", BodyMD: "2", ExpectedUpdatedAt: "2000-01-01T00:00:00.000Z"})
	wantCode(t, err, "conflict")
	if d, _ := s.GetPage(ctx, p.ID); d.BodyMD != "1" {
		t.Fatalf("stale write must not apply: %q", d.BodyMD)
	}
	time.Sleep(2 * time.Millisecond)
	got, _, err := s.WritePage(ctx, ActorClaude, "a", WritePageInput{Title: "A", BodyMD: "2", ExpectedUpdatedAt: p.UpdatedAt})
	if err != nil || got.BodyMD != "2" {
		t.Fatalf("fresh write: %v %+v", err, got)
	}
}

func TestWritePageActorClaude(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	if _, created, err := s.WritePage(ctx, ActorClaude, "a", WritePageInput{Title: "A", BodyMD: "x"}); err != nil || !created {
		t.Fatalf("%v %v", err, created)
	}
	if _, err := s.AppendToPage(ctx, ActorClaude, "a", "A", "y"); err != nil {
		t.Fatal(err)
	}
}

func TestAppendToPage(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	if _, _, err := s.WritePage(ctx, ActorClaude, "a", WritePageInput{Title: "Log", BodyMD: "first\n"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.AppendToPage(ctx, ActorClaude, "a", "log", "second")
	if err != nil || got.BodyMD != "first\n\nsecond" {
		t.Fatalf("append: %v %q", err, got.BodyMD)
	}
	if _, _, err := s.WritePage(ctx, ActorClaude, "a", WritePageInput{Title: "Empty"}); err != nil {
		t.Fatal(err)
	}
	if got, err = s.AppendToPage(ctx, ActorClaude, "a", "Empty", "only"); err != nil || got.BodyMD != "only" {
		t.Fatalf("append to empty: %v %q", err, got.BodyMD)
	}
	_, err = s.AppendToPage(ctx, ActorClaude, "a", "Nope", "x")
	wantCode(t, err, "not_found")
	_, err = s.AppendToPage(ctx, ActorClaude, "a", "Log", " \n ")
	wantCode(t, err, "validation")
	_, err = s.AppendToPage(ctx, ActorClaude, "a", "Log", strings.Repeat("a", 204800))
	wantCode(t, err, "validation")
}

func TestIsWriteToolPages(t *testing.T) {
	for name, want := range map[string]bool{"write_page": true, "append_to_page": true, "list_pages": false, "read_page": false, "delete_page": false} {
		if IsWriteTool(name) != want {
			t.Errorf("IsWriteTool(%q) != %v", name, want)
		}
	}
}

func TestCreatePageParentZeroIsTopLevel(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	got, err := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "A", ParentID: ptr(int64(0))})
	if err != nil || got.ParentID != nil {
		t.Fatalf("parent 0: %v %+v", err, got)
	}
}

func TestWritePageMissingWithExpectedIsConflict(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	_, created, err := s.WritePage(ctx, ActorClaude, "a", WritePageInput{Title: "Gone", BodyMD: "x", ExpectedUpdatedAt: "2000-01-01T00:00:00.000Z"})
	wantCode(t, err, "conflict")
	if created {
		t.Fatal("must not report created")
	}
	if l, _ := s.ListPages(ctx, "a"); len(l) != 0 {
		t.Fatalf("a deleted page must not come back: %+v", l)
	}
}

func TestWritePageKeepsStoredTitleCasing(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	if _, _, err := s.WritePage(ctx, ActorClaude, "a", WritePageInput{Title: "Настройки", BodyMD: "1"}); err != nil {
		t.Fatal(err)
	}
	got, created, err := s.WritePage(ctx, ActorClaude, "a", WritePageInput{Title: "настройки", BodyMD: "2"})
	if err != nil || created || got.Title != "Настройки" || got.BodyMD != "2" {
		t.Fatalf("%v %v %+v", err, created, got)
	}
}

func TestLinksTaskCodesCanonicalOnly(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	task := mustTasks(t, s, ActorDenis, NewTask{Project: "a", Title: "t"})[0]
	prefix := task.Code[:strings.Index(task.Code, "-")]
	pg, _ := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "P", BodyMD: prefix + "-1 " + prefix + "-001"})
	d, err := s.GetPage(ctx, pg.ID)
	if err != nil || len(d.Links.Tasks) != 0 {
		t.Fatalf("non-canonical codes are not links: %v %+v", err, d.Links.Tasks)
	}
	if got, err := s.TaskPages(ctx, task.Code); err != nil || len(got) != 0 {
		t.Fatalf("task pages: %v %+v", err, got)
	}
}

func TestTaskPagesEdges(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	pb := mustProject(t, s, "b")
	ts := mustTasks(t, s, ActorDenis, NewTask{Project: "a", Title: "t"}, NewTask{Project: "a", Title: "gone"})
	code := ts[0].Code
	_, err := s.TaskPages(ctx, "ZZ-99")
	wantCode(t, err, "not_found")
	if _, err := s.DeleteTasks(ctx, ActorDenis, []string{ts[1].Code}); err != nil {
		t.Fatal(err)
	}
	_, err = s.TaskPages(ctx, ts[1].Code)
	wantCode(t, err, "not_found")

	if _, err := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "PA", BodyMD: code}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreatePage(ctx, ActorDenis, "b", PageInput{Title: "PB", BodyMD: "also " + code}); err != nil {
		t.Fatal(err)
	}
	got, err := s.TaskPages(ctx, code)
	if err != nil || len(got) != 2 || got[0].Project != "a" || got[1].Project != "b" {
		t.Fatalf("two projects: %v %+v", err, got)
	}
	if _, err := s.DeleteProject(ctx, ActorDenis, pb.ID); err != nil {
		t.Fatal(err)
	}
	if got, err = s.TaskPages(ctx, code); err != nil || len(got) != 1 || got[0].Title != "PA" {
		t.Fatalf("soft-deleted project must be skipped: %v %+v", err, got)
	}
}

func TestExportIncludesPages(t *testing.T) {
	s := newSvc(t)
	pa := mustProject(t, s, "a")
	mustProject(t, s, "b")
	root, _ := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "Root", BodyMD: "root body"})
	if _, err := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "Kid", BodyMD: "kid body", ParentID: &root.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreatePage(ctx, ActorDenis, "b", PageInput{Title: "Other", BodyMD: "other body"}); err != nil {
		t.Fatal(err)
	}
	e, err := s.Export(ctx, 0)
	if err != nil || len(e.Pages) != 3 {
		t.Fatalf("all: %v %+v", err, e.Pages)
	}
	for _, p := range e.Pages {
		if !strings.HasSuffix(p.BodyMD, "body") {
			t.Fatalf("body must be exported: %+v", p)
		}
	}
	e, err = s.Export(ctx, pa.ID)
	if err != nil || len(e.Pages) != 2 {
		t.Fatalf("one project: %v %+v", err, e.Pages)
	}
	if e, _ := s.Export(ctx, mustProject(t, s, "c").ID); e.Pages == nil {
		t.Fatal("pages must be [] not null")
	}
}

func TestNativeHTMLPage(t *testing.T) {
	s := newSvc(t)
	project := mustProject(t, s, "a")
	source := "<script>const label='[[Report]]'</script>"
	p, created, err := s.WritePage(ctx, "codex", "a", WritePageInput{Title: "Report", BodyHTML: &source})
	if err != nil || !created || p.BodyHTML == nil || *p.BodyHTML != source || p.BodyMD != "" {
		t.Fatal(p, err)
	}
	pages, err := s.ListPages(ctx, "a")
	if err != nil || len(pages) != 1 || pages[0].BodyHTML == nil || *pages[0].BodyHTML != "" {
		t.Fatal(pages, err)
	}
	rename := "Dashboard"
	p, err = s.UpdatePage(ctx, ActorDenis, p.ID, PagePatch{Title: &rename, ExpectedUpdatedAt: p.UpdatedAt})
	if err != nil || *p.BodyHTML != source {
		t.Fatal(p, err)
	}
	if _, err = s.AppendToPage(ctx, ActorClaude, "a", rename, "more"); ErrorCode(err) != "invalid_argument" {
		t.Fatal(err)
	}
	if _, _, err = s.WritePage(ctx, ActorClaude, "a", WritePageInput{Title: rename, BodyMD: "wrong format"}); ErrorCode(err) != "invalid_argument" {
		t.Fatal(err)
	}
	if _, err = s.UpdatePage(ctx, ActorDenis, p.ID, PagePatch{BodyHTML: ptr("updated"), ExpectedUpdatedAt: "stale"}); ErrorCode(err) != "conflict" {
		t.Fatal(err)
	}
	if _, err = s.UpdatePage(ctx, ActorDenis, p.ID, PagePatch{BodyHTML: ptr(strings.Repeat("x", maxHTMLBytes+1))}); ErrorCode(err) != "invalid_argument" {
		t.Fatal(err)
	}
	ex, err := s.Export(ctx, project.ID)
	if err != nil || len(ex.Pages) != 1 || ex.Pages[0].BodyHTML == nil || *ex.Pages[0].BodyHTML != source {
		t.Fatal(err)
	}
}

func TestWikiLiveBlocksPreserveTheirSource(t *testing.T) {
	block := "~~~~html-preview\r\n<script>const example='[[Old]] ABC-01'</script>\r\n~~~\r\n~~~~\r\n"
	body := "[[Old]]\n\n" + block + "\n[[Old]] ABC-02"
	if got := replaceLinks(body, "old", "New"); got != "[[New]]\n\n"+block+"\n[[New]] ABC-02" {
		t.Fatal(got)
	}
	titles, codes := parseLinks(body)
	if !slices.Equal(codes, []string{"ABC-02"}) || !slices.Equal(titles, []string{"old"}) {
		t.Fatal(titles, codes)
	}
}

func TestPageDepthLimit(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "a")
	var chain []store.Page // chain[i] sits on level i+1
	var parent *int64
	for i := range maxPageDepth {
		p, err := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: fmt.Sprintf("L%d", i+1), ParentID: parent})
		if err != nil {
			t.Fatalf("level %d: %v", i+1, err)
		}
		chain, parent = append(chain, p), &p.ID
	}
	_, err := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "too deep", ParentID: parent})
	wantCode(t, err, "validation")

	// A two-level subtree fits under level 8 but not under level 9.
	root, _ := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "R"})
	if _, err := s.CreatePage(ctx, ActorDenis, "a", PageInput{Title: "RC", ParentID: &root.ID}); err != nil {
		t.Fatal(err)
	}
	_, err = s.UpdatePage(ctx, ActorDenis, root.ID, PagePatch{ParentID: &chain[maxPageDepth-2].ID})
	wantCode(t, err, "validation")
	if _, err := s.UpdatePage(ctx, ActorDenis, root.ID, PagePatch{ParentID: &chain[maxPageDepth-3].ID}); err != nil {
		t.Fatalf("move under level %d: %v", maxPageDepth-2, err)
	}
}
