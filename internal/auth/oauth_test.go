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

	// A client that signed in to 1.0.4 or older holds a short access token and a refresh token. Its next refresh
	// upgrades the grant, and repeating it after a lost response works instead of revoking the sign-in.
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
	now = now.Add(365 * 24 * time.Hour)
	if _, err := d.OAuthAccess(ctx, next.AccessToken, req.Resource); err != nil {
		t.Fatal("the upgraded sign-in ended by itself", err)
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
