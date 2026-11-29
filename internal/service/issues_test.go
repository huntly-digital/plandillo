package service

import "testing"

func TestConcurrentAgentsReportOneIssue(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "qa")
	start := make(chan struct{})
	errors := make(chan error, 2)
	for actor, title := range map[string]string{"codex": "Нет ответа", "claude": "НЕТ ОТВЕТА"} {
		go func() {
			<-start
			_, err := s.ReportIssue(ctx, actor, ReportIssueInput{Project: "qa", Title: title, Observation: "503 seen by " + actor})
			errors <- err
		}()
	}
	close(start)
	for range 2 {
		if err := <-errors; err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.Attention(ctx)
	if err != nil || len(rows) != 1 || rows[0].ReportCount != 2 {
		t.Fatalf("concurrent reports: %+v, %v", rows, err)
	}
}

func TestIssueReportAndTriage(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "qa")
	seed := mustTasks(t, s, ActorDenis, NewTask{Project: "qa", Title: "Source"}, NewTask{Project: "qa", Title: "Legacy", Area: "issue"})
	in := ReportIssueInput{Project: "qa", Title: "Legacy", SourceTask: seed[0].Code, Observation: "Unexpected total", Kind: "blocker"}
	result, err := s.ReportIssue(ctx, "codex", in)
	if err != nil || result.Created || !result.Recorded || result.ID != seed[1].Code {
		t.Fatalf("report: %+v %v", result, err)
	}
	if again, err := s.ReportIssue(ctx, "codex", in); err != nil || again.Recorded {
		t.Fatalf("retry %+v %v", again, err)
	}
	other := in
	other.Observation = "Total is off by one on the second page"
	if again, err := s.ReportIssue(ctx, "claude", other); err != nil || !again.Recorded {
		t.Fatalf("second observation %+v %v", again, err)
	}
	rows, err := s.Attention(ctx)
	if err != nil || len(rows) != 1 || rows[0].ReportCount != 2 || rows[0].IssueKind != "blocker" {
		t.Fatalf("attention %+v %v", rows, err)
	}
	if d, err := s.GetTask(ctx, seed[0].Code, 20); err != nil || len(d.Notes) != 2 {
		t.Fatalf("source notes %+v %v", d.Notes, err)
	}
	if err = s.TriageIssue(ctx, result.ID, TriageInput{Action: "snooze", Until: "2099-12-01"}); err != nil {
		t.Fatal(err)
	}
	if rows, err = s.Attention(ctx); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	in.Observation = "Blocked again"
	if _, err = s.ReportIssue(ctx, "codex", in); err != nil {
		t.Fatal(err)
	}
	if rows, err = s.Attention(ctx); err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	if err = s.TriageIssue(ctx, result.ID, TriageInput{Action: "take"}); err != nil {
		t.Fatal(err)
	}
	if err = s.TriageIssue(ctx, result.ID, TriageInput{Action: "close", Reason: "Fixed and checked"}); err != nil {
		t.Fatal(err)
	}
	if rows, err = s.Attention(ctx); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	in.Title = "New finding"
	r, err := s.ReportIssue(ctx, "codex", in)
	if err != nil || !r.Created {
		t.Fatal(r, err)
	}
}

// The agent label is declared by the client, so the same observation under another label is not another report.
func TestObservationCountsOnceWhateverAgentLabel(t *testing.T) {
	s := newSvc(t)
	mustProject(t, s, "qa")
	in := ReportIssueInput{Project: "qa", Title: "Export fails", Observation: "CSV export returns 500"}
	for i, label := range []string{"codex", "claude", "gemini"} {
		if r, err := s.ReportIssue(ctx, label, in); err != nil || r.Recorded != (i == 0) {
			t.Fatalf("%s: %+v %v", label, r, err)
		}
	}
	in.Observation = "CSV export returns 500 for an empty project too"
	if r, err := s.ReportIssue(ctx, "codex", in); err != nil || !r.Recorded {
		t.Fatalf("new observation: %+v %v", r, err)
	}
	if rows, err := s.Attention(ctx); err != nil || len(rows) != 1 || rows[0].ReportCount != 2 {
		t.Fatalf("attention %+v %v", rows, err)
	}
}

// Every path that moves an open issue to a done status needs the reason that triage needs, and saves it as a note.
func TestClosingIssueNeedsReasonOnEveryPath(t *testing.T) {
	s := newSvc(t)
	p := mustProject(t, s, "qa")
	r, err := s.ReportIssue(ctx, "codex", ReportIssueInput{Project: "qa", Title: "Flaky export", Observation: "CSV is empty"})
	if err != nil {
		t.Fatal(err)
	}
	plain := mustTasks(t, s, ActorDenis, NewTask{Project: "qa", Title: "Ordinary"})[0]
	done := "done"

	_, err = s.MoveTasks(ctx, "claude", []string{r.ID}, BulkMove{Status: &done})
	wantCode(t, err, "validation")
	_, err = s.MoveTask(ctx, ActorDenis, r.ID, MoveInput{Status: done})
	wantCode(t, err, "validation")
	_, err = s.UpdateTask(ctx, ActorDenis, r.ID, Changes{Status: &done, Reason: "  "})
	wantCode(t, err, "validation")
	if n, err := s.MoveTasks(ctx, "claude", []string{plain.Code}, BulkMove{Status: &done}); err != nil || n != 1 {
		t.Fatalf("ordinary task closes without a reason: %d %v", n, err)
	}

	// Deleting a status must not close its open issues in bulk.
	sts, _ := s.ListStatuses(ctx, p.ID)
	var doingID, doneID int64
	for _, st := range sts {
		switch st.Key {
		case "doing":
			doingID = st.ID
		case "done":
			doneID = st.ID
		}
	}
	doing := "doing"
	if _, err := s.MoveTasks(ctx, "claude", []string{r.ID}, BulkMove{Status: &doing}); err != nil {
		t.Fatal(err)
	}
	wantCode(t, s.DeleteStatus(ctx, ActorDenis, doingID, doneID), "validation")

	if n, err := s.MoveTasks(ctx, "claude", []string{r.ID}, BulkMove{Status: &done, Reason: "Fixed in 1a2b3c4"}); err != nil || n != 1 {
		t.Fatalf("close with reason: %d %v", n, err)
	}
	d, err := s.GetTask(ctx, r.ID, 20)
	saved := false
	for _, n := range d.Notes {
		saved = saved || n.BodyMD == "Fixed in 1a2b3c4"
	}
	if err != nil || d.StatusCategory != "done" || !saved {
		t.Fatalf("closed issue %+v notes %+v %v", d.Task, d.Notes, err)
	}
	if rows, err := s.Attention(ctx); err != nil || len(rows) != 0 {
		t.Fatalf("attention after close: %+v %v", rows, err)
	}
}
