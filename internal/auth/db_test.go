package auth

import (
	"errors"
	"os"
	"path/filepath"
	"plandillo/internal/testutil"
	"slices"
	"strings"
	"testing"
	"time"
)

func openTest(t *testing.T) *DB {
	t.Helper()
	var d *DB
	var err error
	if os.Getenv("PLANDILLO_TEST_POSTGRES_DSN") != "" {
		d, err = OpenPostgres(testutil.PostgresDSN(t))
	} else {
		d, err = Open(filepath.Join(t.TempDir(), "auth.db"))
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func mkUser(d *DB, username, password string, admin bool) (User, error) {
	username, err := normalizeUsername(username)
	if err != nil {
		return User{}, err
	}
	digest, err := PreparePassword(password)
	if err != nil {
		return User{}, err
	}
	tx, err := d.db.Begin()
	if err != nil {
		return User{}, err
	}
	defer rollback(tx)
	u, err := d.createUser(tx, username, digest, admin)
	if err != nil {
		return User{}, err
	}
	return u, tx.Commit()
}

func TestUsernameNormalized(t *testing.T) {
	d := openTest(t)
	u, err := mkUser(d, "denis", "longenough1", false)
	if err != nil {
		t.Fatal(err)
	}
	if u.Username != "denis" {
		t.Fatalf("username = %q", u.Username)
	}
	if _, err := mkUser(d, " Denis ", "longenough1", false); !errors.Is(err, ErrTaken) {
		t.Fatalf("err = %v, want ErrTaken", err)
	}
	var stored string
	if err := d.db.QueryRow(`SELECT username FROM users`).Scan(&stored); err != nil || stored != "denis" {
		t.Fatalf("stored = %q, %v", stored, err)
	}
	if n, err := d.UserCount(); err != nil || n != 1 {
		t.Fatalf("count = %d, %v", n, err)
	}
}

func TestValidation(t *testing.T) {
	d := openTest(t)
	for _, name := range []string{"a", "../x", "has space"} {
		var ve ValidationError
		if _, err := mkUser(d, name, "longenough1", false); !errors.As(err, &ve) {
			t.Errorf("username %q: err = %v, want ValidationError", name, err)
		}
	}
	for _, n := range []int{9, 129} {
		var ve ValidationError
		if _, err := mkUser(d, "okname", strings.Repeat("x", n), false); !errors.As(err, &ve) {
			t.Errorf("password len %d: err = %v, want ValidationError", n, err)
		}
	}
}

func TestAuthenticate(t *testing.T) {
	d := openTest(t)
	want, err := mkUser(d, "denis", "longenough1", true)
	if err != nil {
		t.Fatal(err)
	}
	got, err := d.Authenticate("Denis", "longenough1")
	if err != nil || got != want || !got.IsAdmin {
		t.Fatalf("got %+v, %v; want %+v", got, err, want)
	}
	if _, err := d.Authenticate("denis", "wrong-password"); err != ErrBadCredentials {
		t.Fatalf("wrong password: %v", err)
	}
	if _, err := d.Authenticate("nobody", "longenough1"); err != ErrBadCredentials {
		t.Fatalf("unknown user: %v", err)
	}
}

func TestSessionLifecycle(t *testing.T) {
	d := openTest(t)
	u, err := mkUser(d, "denis", "longenough1", false)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := d.NewSession(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := d.UserBySession(tok); err != nil || got != u {
		t.Fatalf("got %+v, %v", got, err)
	}
	var n int
	if err := d.db.QueryRow(`SELECT count(*) FROM sessions WHERE token_hash = ?`, tok).Scan(&n); err != nil || n != 0 {
		t.Fatalf("raw token stored: n=%d err=%v", n, err)
	}
	if err := d.db.QueryRow(`SELECT count(*) FROM sessions WHERE token_hash = ?`, TokenHash(tok)).Scan(&n); err != nil || n != 1 {
		t.Fatalf("hash not stored: n=%d err=%v", n, err)
	}
	if err := d.DeleteSession(tok); err != nil {
		t.Fatal(err)
	}
	if _, err := d.UserBySession(tok); err != ErrNotFound {
		t.Fatalf("after delete: %v", err)
	}

	tok2, err := d.NewSession(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, exp, err := d.Session(tok2); err != nil || time.Until(exp) < 29*24*time.Hour {
		t.Fatalf("expiry %v: %v", exp, err)
	}
	d.now = func() time.Time { return time.Now().Add(31 * 24 * time.Hour) }
	if _, err := d.UserBySession(tok2); err != ErrNotFound {
		t.Fatalf("expired: %v", err)
	}
}

func TestNewSessionPurgesExpired(t *testing.T) {
	d := openTest(t)
	u, err := mkUser(d, "denis", "longenough1", false)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	d.now = func() time.Time { return now }
	old, _ := d.NewSession(u.ID)
	now = now.Add(sessionTTL) // old expires exactly now
	fresh, err := d.NewSession(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	var hashes []string
	rows, err := d.db.Query(`SELECT token_hash FROM sessions`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			t.Fatal(err)
		}
		hashes = append(hashes, h)
	}
	if len(hashes) != 1 || hashes[0] != TokenHash(fresh) || hashes[0] == TokenHash(old) {
		t.Fatalf("sessions left: %v", hashes)
	}
}

func TestInvitesSchema(t *testing.T) {
	d := openTest(t)
	q := `SELECT name FROM pragma_table_info('invites')`
	if d.db.Postgres {
		q = `SELECT column_name FROM information_schema.columns WHERE table_schema=current_schema() AND table_name='invites'`
	}
	rows, err := d.db.Query(q)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	got := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		got[name] = true
	}
	for _, want := range []string{"id", "token_hash", "created_by", "created_at", "expires_at", "used_at"} {
		if !got[want] {
			t.Errorf("invites missing column %q", want)
		}
	}
}

func TestSetupAdmin(t *testing.T) {
	d := openTest(t)
	u, err := d.SetupAdmin("denis", "longenough1")
	if err != nil || !u.IsAdmin {
		t.Fatalf("got %+v, %v", u, err)
	}
	if _, err := d.SetupAdmin("other", "longenough1"); !errors.Is(err, ErrSetupDone) {
		t.Fatalf("second setup: %v", err)
	}
	if n, err := d.UserCount(); err != nil || n != 1 {
		t.Fatalf("count = %d, %v", n, err)
	}
}

func newInviter(t *testing.T, d *DB) User {
	t.Helper()
	admin, err := d.SetupAdmin("admin", "longenough1")
	if err != nil {
		t.Fatal(err)
	}
	return admin
}

func TestInviteAccept(t *testing.T) {
	d := openTest(t)
	admin := newInviter(t, d)
	tok, exp, err := d.NewInvite(admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Now().Add(7 * 24 * time.Hour); exp.Sub(want).Abs() > time.Minute {
		t.Fatalf("expires = %v, want ~%v", exp, want)
	}
	var n int
	if err := d.db.QueryRow(`SELECT count(*) FROM invites WHERE token_hash = ?`, tok).Scan(&n); err != nil || n != 0 {
		t.Fatalf("raw token stored: n=%d err=%v", n, err)
	}
	if inv, err := d.ListInvites(); err != nil || len(inv) != 1 {
		t.Fatalf("ListInvites = %+v, %v", inv, err)
	}
	u, err := d.AcceptInvite(tok, "friend", "longenough2")
	if err != nil || u.IsAdmin || u.Username != "friend" {
		t.Fatalf("got %+v, %v", u, err)
	}
	if _, err := d.AcceptInvite(tok, "friend2", "longenough2"); !errors.Is(err, ErrInvalidInvite) {
		t.Fatalf("second use: %v", err)
	}
	if inv, err := d.ListInvites(); err != nil || len(inv) != 0 {
		t.Fatalf("used invite still listed: %+v, %v", inv, err)
	}
}

func TestDeleteInvite(t *testing.T) {
	d := openTest(t)
	admin := newInviter(t, d)
	tok, _, err := d.NewInvite(admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	inv, _ := d.ListInvites()
	if err := d.DeleteInvite(inv[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.AcceptInvite(tok, "friend", "longenough2"); !errors.Is(err, ErrInvalidInvite) {
		t.Fatalf("revoked invite accepted: %v", err)
	}
	if err := d.DeleteInvite(inv[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second revoke: %v", err)
	}
	used, _, _ := d.NewInvite(admin.ID)
	inv, _ = d.ListInvites()
	if _, err := d.AcceptInvite(used, "friend", "longenough2"); err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteInvite(inv[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoke used invite: %v", err)
	}
}

func TestInviteExpired(t *testing.T) {
	d := openTest(t)
	admin := newInviter(t, d)
	tok, _, err := d.NewInvite(admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	d.now = func() time.Time { return time.Now().Add(8 * 24 * time.Hour) }
	if _, err := d.AcceptInvite(tok, "friend", "longenough2"); !errors.Is(err, ErrInvalidInvite) {
		t.Fatalf("expired: %v", err)
	}
	if inv, err := d.ListInvites(); err != nil || len(inv) != 0 {
		t.Fatalf("expired invite listed: %+v, %v", inv, err)
	}
}

func TestInviteUnknownToken(t *testing.T) {
	d := openTest(t)
	if _, err := d.AcceptInvite("nope", "friend", "longenough2"); !errors.Is(err, ErrInvalidInvite) {
		t.Fatalf("err = %v", err)
	}
}

func TestAcceptInviteTaken(t *testing.T) {
	d := openTest(t)
	admin := newInviter(t, d)
	tok, _, err := d.NewInvite(admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.AcceptInvite(tok, "admin", "longenough2"); !errors.Is(err, ErrTaken) {
		t.Fatalf("err = %v", err)
	}
	if _, err := d.AcceptInvite(tok, "friend", "longenough2"); err != nil {
		t.Fatalf("invite should remain usable: %v", err)
	}
}

func TestDeleteUserKillsSessions(t *testing.T) {
	d := openTest(t)
	newInviter(t, d)
	u, err := mkUser(d, "victim", "longenough1", false)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := d.NewSession(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteUser(u.ID, "confirmed"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.UserBySession(tok); err != ErrNotFound {
		t.Fatalf("session survived: %v", err)
	}
	users, err := d.ListUsers()
	if err != nil || len(users) != 1 || users[0].Username != "admin" {
		t.Fatalf("users = %+v, %v", users, err)
	}
	if err := d.DeleteUser(u.ID, "confirmed"); err != ErrNotFound {
		t.Fatalf("second delete: %v", err)
	}
}

func TestChangePassword(t *testing.T) {
	d := openTest(t)
	u := newInviter(t, d)
	if _, _, err := d.ChangePassword(u.ID, "wrong-password", "newlongenough1"); err != ErrBadCredentials {
		t.Fatalf("wrong old: %v", err)
	}
	var ve ValidationError
	if _, _, err := d.ChangePassword(u.ID, "longenough1", "short"); !errors.As(err, &ve) {
		t.Fatalf("short new: %v", err)
	}
	keep, err := d.NewSession(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	other, err := d.NewSession(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	token, ended, err := d.ChangePassword(u.ID, "longenough1", "newlongenough1")
	if err != nil || len(ended) != 2 || !slices.Contains(ended, TokenHash(keep)) || !slices.Contains(ended, TokenHash(other)) {
		t.Fatalf("ended %v, want both old sessions: %v", ended, err)
	}
	for _, old := range []string{keep, other} {
		if _, err := d.UserBySession(old); err != ErrNotFound {
			t.Fatalf("old session survived the change: %v", err)
		}
	}
	if got, err := d.UserBySession(token); err != nil || got.ID != u.ID {
		t.Fatalf("rotated session: %+v %v", got, err)
	}
	if _, err := d.Authenticate("admin", "longenough1"); err != ErrBadCredentials {
		t.Fatalf("old password still works: %v", err)
	}
	if _, err := d.Authenticate("admin", "newlongenough1"); err != nil {
		t.Fatalf("new password: %v", err)
	}
}
