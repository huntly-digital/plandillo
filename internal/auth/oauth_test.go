package auth

import (
	"errors"
	"testing"
	"time"
)

func TestOAuthLifetimeAndRevocation(t *testing.T) {
	d := openTest(t)
	u, err := mkUser(d, "owner", "longenough1", false)
	if err != nil {
		t.Fatal(err)
	}
	var ws int64
	if err := d.db.QueryRow("SELECT id FROM workspaces WHERE owner_user_id=?", u.ID).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	d.now = func() time.Time { return now }
	ctx := t.Context()
	const origin = "https://planner.example"
	req := OAuthRequest{ClientID: "native", Resource: origin + "/mcp", Scope: "mcp:read mcp:write", RedirectURI: "http://localhost:4567/callback", Challenge: "fixture"}
	code := func() string {
		t.Helper()
		value, err := d.AuthorizeOAuth(ctx, u.ID, ws, req)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	redeem := func(value string) OAuthTokens {
		t.Helper()
		tokens, err := d.ExchangeOAuth(ctx, origin, false, value, req)
		if err != nil {
			t.Fatal(err)
		}
		return tokens
	}
	expired := code()
	now = now.Add(5 * time.Minute)
	if _, err := d.ExchangeOAuth(ctx, origin, false, expired, req); !errors.Is(err, ErrNotFound) {
		t.Fatal("expired code accepted", err)
	}
	// One sign-in lasts until it is revoked: no refresh token, and the access token outlives any client.
	tok := redeem(code())
	now = now.Add(5 * 365 * 24 * time.Hour)
	if _, err := d.OAuthAccess(ctx, tok.AccessToken, req.Resource); err != nil || tok.ExpiresIn < 5*365*24*60*60 {
		t.Fatal("the sign-in ended by itself", tok.ExpiresIn, err)
	}

	if rows, err := d.OAuthConnections(ctx, u.ID, ws); err != nil || len(rows) != 1 || rows[0].ExpiresAt != 0 {
		t.Fatalf("a permanent sign-in shows an end: %+v %v", rows, err)
	}

	// The workspace can limit the sign-in to a number of days.
	req.Days = 30
	tok = redeem(code())
	end := now.Add(30 * 24 * time.Hour)
	rows, err := d.OAuthConnections(ctx, u.ID, ws)
	if err != nil || len(rows) != 2 || max(rows[0].ExpiresAt, rows[1].ExpiresAt) != end.Unix() || tok.ExpiresIn != 30*24*60*60 {
		t.Fatalf("limited sign-in: %d %+v %v", tok.ExpiresIn, rows, err)
	}
	now = end.Add(-time.Second)
	if _, err := d.OAuthAccess(ctx, tok.AccessToken, req.Resource); err != nil {
		t.Fatal("the limited sign-in ended early", err)
	}
	now = end
	if _, err := d.OAuthAccess(ctx, tok.AccessToken, req.Resource); !errors.Is(err, ErrNotFound) {
		t.Fatal("the limited sign-in did not end", err)
	}
	req.Days = 0

	// A client that signed in to 1.0.4 or older holds a short access token and a refresh token. Its next refresh
	// gives it a token for the rest of its 30 days, and repeating it after a lost response keeps the sign-in.
	const legacy = "legacy-refresh"
	tok = redeem(code())
	if _, err := d.db.ExecContext(ctx, d.db.SQL("UPDATE oauth_grants SET refresh_hash=?,access_until=?,expires=? WHERE access_hash=?"),
		TokenHash(legacy), now.Unix(), now.Add(time.Hour).Unix(), TokenHash(tok.AccessToken)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.OAuthAccess(ctx, tok.AccessToken, req.Resource); !errors.Is(err, ErrNotFound) {
		t.Fatal("expired access accepted", err)
	}
	narrow := OAuthRequest{ClientID: req.ClientID, Scope: "mcp:read"}
	if _, err := d.ExchangeOAuth(ctx, origin, true, legacy, OAuthRequest{ClientID: "other"}); !errors.Is(err, ErrNotFound) {
		t.Fatal("another client refreshed the grant", err)
	}
	lost, err := d.ExchangeOAuth(ctx, origin, true, legacy, narrow)
	if err != nil || lost.Scope != "mcp:read" {
		t.Fatal("legacy refresh", err)
	}
	next, err := d.ExchangeOAuth(ctx, origin, true, legacy, narrow)
	if err != nil {
		t.Fatal("a repeated refresh lost the sign-in", err)
	}
	if _, err := d.OAuthAccess(ctx, lost.AccessToken, req.Resource); !errors.Is(err, ErrNotFound) {
		t.Fatal("replaced access accepted", err)
	}
	now = now.Add(time.Hour - time.Second)
	if _, err := d.OAuthAccess(ctx, next.AccessToken, req.Resource); err != nil || next.ExpiresIn != 60*60 {
		t.Fatal("the old sign-in ended early", next.ExpiresIn, err)
	}
	now = now.Add(time.Second)
	if _, err := d.OAuthAccess(ctx, next.AccessToken, req.Resource); !errors.Is(err, ErrNotFound) {
		t.Fatal("a refresh extended the old sign-in", err)
	}
	tok = redeem(code())
	if _, err := d.db.ExecContext(ctx, d.db.SQL("UPDATE workspaces SET token_digest=? WHERE id=?"), TokenHash("rotated"), ws); err != nil {
		t.Fatal(err)
	}
	if _, err := d.OAuthAccess(ctx, tok.AccessToken, req.Resource); !errors.Is(err, ErrNotFound) {
		t.Fatal("rotation left access active", err)
	}
	if _, err := d.ExchangeOAuth(ctx, origin, true, legacy, narrow); !errors.Is(err, ErrNotFound) {
		t.Fatal("rotation left refresh active", err)
	}
}
