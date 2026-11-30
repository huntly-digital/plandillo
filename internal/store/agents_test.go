package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"plandillo/internal/database"
	"plandillo/internal/testutil"
)

// eachEngine runs a store test on SQLite and, with PLANDILLO_TEST_POSTGRES_DSN, on PostgreSQL. Users 1 and 2 exist;
// owner 1 has workspaces A=1, B=2 and D=4 (archived), owner 2 has C=3.
func eachEngine(t *testing.T, test func(t *testing.T, s *Store)) {
	for _, engine := range []string{"sqlite", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			var db *database.DB
			var err error
			path := filepath.Join(t.TempDir(), "shared.db")
			if engine == "sqlite" {
				db, err = database.OpenSQLite(path)
			} else {
				db, err = database.OpenPostgres(testutil.PostgresDSN(t), database.AuthSchema)
				path = ""
			}
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			s, err := Shared(db, path)
			if err != nil {
				t.Fatal(err)
			}
			for _, q := range []string{
				"INSERT INTO users(username,name,role,created_at,updated_at) VALUES ('a','','user',0,0),('b','','user',0,0)",
				"INSERT INTO workspaces(owner_user_id,name,slug,generation,created_at,updated_at) VALUES (1,'A','a','g1',0,0),(1,'B','b','g2',0,0),(2,'C','c','g3',0,0)",
				"INSERT INTO workspaces(owner_user_id,name,slug,generation,archived_at,created_at,updated_at) VALUES (1,'D','d','g4',1,0,0)",
			} {
				if _, err = db.Exec(db.SQL(q)); err != nil {
					t.Fatal(err)
				}
			}
			test(t, s)
		})
	}
}

const wsA, wsB, wsC, wsD = 1, 2, 3, 4

var bg = context.Background()

func ptr[T any](v T) *T { return &v }

func mustAgent(t *testing.T, s *Store, role, name string, home *int64) Agent {
	t.Helper()
	a, err := s.SaveAgent(bg, 1, 0, AgentChange{Role: &role, Name: &name, HomeWorkspaceID: home})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func mustAttach(t *testing.T, s *Store, ws, agent int64) TeamMember {
	t.Helper()
	m, err := s.AttachAgent(bg, 1, ws, agent)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func mustTeam(t *testing.T, s *Store, ws int64) []TeamMember {
	t.Helper()
	team, err := s.Team(bg, 1, ws)
	if err != nil {
		t.Fatal(err)
	}
	return team
}

func wantErr(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("%s: got %v, want %v", what, err, want)
	}
}

func TestSharedCEO(t *testing.T) {
	eachEngine(t, func(t *testing.T, s *Store) {
		ceo := mustAgent(t, s, "ceo", "Alex", nil)
		mustAttach(t, s, wsA, ceo.ID)
		mustAttach(t, s, wsB, ceo.ID)
		a, b := mustTeam(t, s, wsA), mustTeam(t, s, wsB)
		if len(a) != 1 || len(b) != 1 || a[0].ID != ceo.ID || b[0].ID != ceo.ID || !a[0].Active || a[0].WorkspaceID != wsA {
			t.Fatalf("teams A=%+v B=%+v", a, b)
		}
		_, err := s.AttachAgent(bg, 2, wsC, ceo.ID)
		wantErr(t, "profile of another owner", err, ErrNotFound)
		_, err = s.AttachAgent(bg, 1, wsC, ceo.ID)
		wantErr(t, "workspace of another owner", err, ErrNotFound)
		_, err = s.AttachAgent(bg, 1, wsD, ceo.ID)
		wantErr(t, "archived workspace", err, ErrNotFound)
	})
}

func TestOneActiveCEO(t *testing.T) {
	eachEngine(t, func(t *testing.T, s *Store) {
		ceo := mustAgent(t, s, "ceo", "Alex", nil)
		mustAttach(t, s, wsA, ceo.ID)
		other := mustAgent(t, s, "ceo", "Sam", nil)
		_, err := s.AttachAgent(bg, 1, wsA, other.ID)
		wantErr(t, "second CEO", err, ErrSecondCEO)
		mustAttach(t, s, wsA, ceo.ID)
		if team := mustTeam(t, s, wsA); len(team) != 1 {
			t.Fatalf("attaching twice: %+v", team)
		}

		var ids []int64
		for i := range 8 {
			ids = append(ids, mustAgent(t, s, "ceo", "CEO "+string(rune('a'+i)), nil).ID)
		}
		if s.db.Postgres {
			s.db.SetPool(8) // contest the owner lock, as the production pool does
		}
		errs := make([]error, len(ids))
		var wg sync.WaitGroup
		for i, id := range ids {
			wg.Go(func() { _, errs[i] = s.AttachAgent(bg, 1, wsB, id) })
		}
		wg.Wait()
		ok := 0
		for _, err := range errs {
			if err == nil {
				ok++
			} else if !errors.Is(err, ErrSecondCEO) {
				t.Fatal(err)
			}
		}
		team := mustTeam(t, s, wsB)
		if ok != 1 || len(team) != 1 || team[0].Role != "ceo" {
			t.Fatalf("concurrent attaches: %d succeeded, team %+v", ok, team)
		}
	})
}

func TestReportingLines(t *testing.T) {
	eachEngine(t, func(t *testing.T, s *Store) {
		ceo := mustAgent(t, s, "ceo", "Alex", nil)
		dev := mustAgent(t, s, "developer", "Dana", ptr[int64](wsA))
		qa := mustAgent(t, s, "qa", "Quinn", ptr[int64](wsA))
		for _, id := range []int64{qa.ID, dev.ID, ceo.ID} {
			mustAttach(t, s, wsA, id)
		}
		mustAttach(t, s, wsB, ceo.ID)
		for _, id := range []int64{dev.ID, qa.ID} {
			m, err := s.SetManager(bg, 1, wsA, id, &ceo.ID)
			if err != nil || m.ReportsTo == nil || *m.ReportsTo != ceo.ID {
				t.Fatalf("set manager of %d: %+v, %v", id, m, err)
			}
		}
		if team := mustTeam(t, s, wsA); len(team) != 3 || team[0].ID != ceo.ID || team[1].ID != dev.ID || team[2].ID != qa.ID {
			t.Fatalf("order: %+v", team)
		}
		_, err := s.AttachAgent(bg, 1, wsB, dev.ID)
		wantErr(t, "developer outside its home", err, ErrAgentHome)
		_, err = s.SetManager(bg, 1, wsB, ceo.ID, &dev.ID)
		wantErr(t, "manager outside the workspace", err, ErrReportingCycle)
		_, err = s.SetManager(bg, 1, wsA, dev.ID, &dev.ID)
		wantErr(t, "own manager", err, ErrReportingCycle)
		_, err = s.SetManager(bg, 1, wsA, ceo.ID, &qa.ID)
		wantErr(t, "cycle", err, ErrReportingCycle)
		if m, err := s.SetManager(bg, 1, wsA, qa.ID, nil); err != nil || m.ReportsTo != nil {
			t.Fatalf("clear manager: %+v, %v", m, err)
		}
		_, err = s.SetManager(bg, 1, wsB, dev.ID, nil)
		wantErr(t, "not a member", err, ErrNotFound)
	})
}

func TestDetachCEO(t *testing.T) {
	eachEngine(t, func(t *testing.T, s *Store) {
		ceo := mustAgent(t, s, "ceo", "Alex", nil)
		dev := mustAgent(t, s, "developer", "Dana", ptr[int64](wsB))
		mustAttach(t, s, wsA, ceo.ID)
		mustAttach(t, s, wsB, ceo.ID)
		mustAttach(t, s, wsB, dev.ID)
		if _, err := s.SetManager(bg, 1, wsB, dev.ID, &ceo.ID); err != nil {
			t.Fatal(err)
		}
		// A marker shows whether a reattach reuses the membership row.
		if _, err := s.db.Exec(s.db.SQL("UPDATE workspace_agents SET created_at=7 WHERE workspace_id=? AND agent_id=?"), wsB, ceo.ID); err != nil {
			t.Fatal(err)
		}
		if err := s.DetachAgent(bg, 1, wsB, ceo.ID); err != nil {
			t.Fatal(err)
		}
		wantErr(t, "detach twice", s.DetachAgent(bg, 1, wsB, ceo.ID), ErrNotFound)
		if a := mustTeam(t, s, wsA); len(a) != 1 || a[0].ID != ceo.ID {
			t.Fatalf("team A: %+v", a)
		}
		b := mustTeam(t, s, wsB)
		if len(b) != 1 || b[0].ID != dev.ID || b[0].ReportsTo != nil {
			t.Fatalf("team B: %+v", b)
		}
		m := mustAttach(t, s, wsB, ceo.ID)
		var created int64
		if err := s.db.QueryRow(s.db.SQL("SELECT created_at FROM workspace_agents WHERE workspace_id=? AND agent_id=?"), wsB, ceo.ID).Scan(&created); err != nil {
			t.Fatal(err)
		}
		if created != 7 || m.CreatedAt != ceo.CreatedAt || m.ReportsTo != nil || !m.Active {
			t.Fatalf("reattached: %+v, membership created_at %d", m, created)
		}
		// A reattached member starts without a manager.
		if _, err := s.SetManager(bg, 1, wsB, dev.ID, &ceo.ID); err != nil {
			t.Fatal(err)
		}
		if err := s.DetachAgent(bg, 1, wsB, dev.ID); err != nil {
			t.Fatal(err)
		}
		if m := mustAttach(t, s, wsB, dev.ID); m.ReportsTo != nil {
			t.Fatalf("reattached developer keeps a manager: %+v", m)
		}
		// The one-CEO rule also holds when the membership row already exists.
		if err := s.DetachAgent(bg, 1, wsB, ceo.ID); err != nil {
			t.Fatal(err)
		}
		mustAttach(t, s, wsB, mustAgent(t, s, "ceo", "Sam", nil).ID)
		_, err := s.AttachAgent(bg, 1, wsB, ceo.ID)
		wantErr(t, "reattach beside another CEO", err, ErrSecondCEO)
		if team, err := s.Team(bg, 1, wsD); err != nil || team == nil || len(team) != 0 {
			t.Fatalf("empty team: %#v, %v", team, err)
		}
	})
}

func TestAgentInput(t *testing.T) {
	eachEngine(t, func(t *testing.T, s *Store) {
		for what, in := range map[string]AgentChange{
			"ceo with a home":        {Role: ptr("ceo"), Name: ptr("A"), HomeWorkspaceID: ptr[int64](wsA)},
			"developer without home": {Role: ptr("developer"), Name: ptr("A")},
			"unknown role":           {Role: ptr("cto"), Name: ptr("A")},
			"empty name":             {Role: ptr("ceo"), Name: ptr("  ")},
			"long name":              {Role: ptr("ceo"), Name: ptr(strings.Repeat("я", 81))},
			"long title":             {Role: ptr("ceo"), Name: ptr("A"), Title: ptr(strings.Repeat("я", 81))},
			"long instructions":      {Role: ptr("ceo"), Name: ptr("A"), Instructions: ptr(strings.Repeat("x", 32769))},
		} {
			_, err := s.SaveAgent(bg, 1, 0, in)
			wantErr(t, what, err, ErrAgentInput)
		}
		_, err := s.SaveAgent(bg, 1, 0, AgentChange{Role: ptr("qa"), Name: ptr("A"), HomeWorkspaceID: ptr[int64](wsC)})
		wantErr(t, "home of another owner", err, ErrNotFound)

		ceo, err := s.SaveAgent(bg, 1, 0, AgentChange{Role: ptr("ceo"), Name: ptr(" Alex "), Title: ptr("Chief"), Instructions: ptr("Lead.")})
		if err != nil || ceo.Name != "Alex" || ceo.Title != "Chief" || ceo.InstructionsVersion != 1 || ceo.HomeWorkspaceID != nil || ceo.OwnerID != 1 {
			t.Fatalf("create: %+v, %v", ceo, err)
		}
		again, err := s.SaveAgent(bg, 1, ceo.ID, AgentChange{Instructions: ptr("Lead.\n")})
		if err != nil || again.InstructionsVersion != 1 || again.Title != "Chief" {
			t.Fatalf("same instructions: %+v, %v", again, err)
		}
		changed, err := s.SaveAgent(bg, 1, ceo.ID, AgentChange{Instructions: ptr("Lead well."), Role: ptr("qa")})
		if err != nil || changed.InstructionsVersion != 2 || changed.Instructions != "Lead well." || changed.Role != "ceo" {
			t.Fatalf("changed instructions: %+v, %v", changed, err)
		}
		_, err = s.SaveAgent(bg, 1, ceo.ID, AgentChange{Name: ptr("")})
		wantErr(t, "rename to empty", err, ErrAgentInput)
		_, err = s.SaveAgent(bg, 2, ceo.ID, AgentChange{Name: ptr("Mine")})
		wantErr(t, "another owner's profile", err, ErrNotFound)

		if _, err = s.db.Exec("UPDATE users SET is_active=0 WHERE id=1"); err != nil {
			t.Fatal(err)
		}
		_, err = s.SaveAgent(bg, 1, 0, AgentChange{Role: ptr("ceo"), Name: ptr("B")})
		wantErr(t, "inactive owner saves", err, ErrNotFound)
		_, err = s.AttachAgent(bg, 1, wsA, ceo.ID)
		wantErr(t, "inactive owner attaches", err, ErrNotFound)
	})
}
