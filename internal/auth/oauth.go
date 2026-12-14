package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"
)

var ErrOAuthScope = errors.New("invalid OAuth scope")

// oauthTTL stands for "until revoked": every request looks the token up, so revoking it works at once. Clients want
// an expires_in, so the date is merely far away.
const oauthTTL = 10 * 365 * 24 * time.Hour

type OAuthRequest struct {
	ClientID, ClientName, Resource, RedirectURI, Scope, Challenge string
}

type OAuthTokens struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"`
	Scope       string `json:"scope"`
}

func (d *DB) AuthorizeOAuth(ctx context.Context, owner, space int64, req OAuthRequest) (string, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer rollback(tx)
	now := d.now()
	if _, err = tx.Exec("DELETE FROM oauth_grants WHERE expires<=?", now.Unix()); err != nil {
		return "", err
	}
	code := rand.Text() + rand.Text()
	// Capture the live workspace credential generation. Recovery, blocking and token
	// rotation invalidate the grant even if the workspace is later reactivated.
	res, err := tx.Exec(`INSERT INTO oauth_grants (id,workspace_id,credential_epoch,client_id,client_name,resource,redirect_uri,scope,challenge,code_hash,expires)
 SELECT ?,w.id,COALESCE(w.token_digest,''),?,?,?,?,?,?,?,? FROM workspaces w JOIN users u ON u.id=w.owner_user_id
 WHERE w.id=? AND u.id=? AND u.is_active=1 AND w.archived_at IS NULL`, rand.Text(), req.ClientID, req.ClientName, req.Resource, req.RedirectURI, req.Scope, req.Challenge, TokenHash(code), now.Add(5*time.Minute).Unix(), space, owner)
	if err != nil {
		return "", err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return "", errors.Join(ErrNotFound, err)
	}
	return code, tx.Commit()
}

const liveOAuthWorkspace = `EXISTS (SELECT 1 FROM workspaces w JOIN users u ON u.id=w.owner_user_id
 WHERE w.id=oauth_grants.workspace_id AND w.archived_at IS NULL AND u.is_active=1 AND COALESCE(w.token_digest,'')=oauth_grants.credential_epoch)`

// ExchangeOAuth turns a code (with its S256 proof) into an access token that works until it is revoked. Refresh
// tokens are no longer issued: one that a client still holds from 1.0.4 or older gets such an access token too, and
// stays valid, so a client that lost the response can repeat the request.
func (d *DB) ExchangeOAuth(ctx context.Context, issuer string, refresh bool, token string, req OAuthRequest) (OAuthTokens, error) {
	var out OAuthTokens
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer rollback(tx)
	now := d.now()
	out = OAuthTokens{AccessToken: "plo_" + rand.Text() + rand.Text(), TokenType: "Bearer", ExpiresIn: int(oauthTTL.Seconds())}
	until := now.Add(oauthTTL).Unix()
	args := []any{TokenHash(out.AccessToken), until, until, TokenHash(token)}
	condition := "refresh_hash=?"
	if !refresh {
		condition = "code_hash=? AND redirect_uri=? AND challenge=?"
		args = append(args, req.RedirectURI, req.Challenge)
	}
	args = append(args, req.ClientID, now.Unix(), issuer+"/mcp", issuer+"/mcp/code")
	condition += " AND client_id=? AND expires>? AND resource IN (?,?) AND " + liveOAuthWorkspace
	if req.Resource != "" {
		condition += " AND resource=?"
		args = append(args, req.Resource)
	}
	var grant string
	err = tx.QueryRow("UPDATE oauth_grants SET access_hash=?,access_until=?,expires=?,code_hash=NULL WHERE "+condition+" RETURNING id,scope", args...).Scan(&grant, &out.Scope)
	if errors.Is(err, sql.ErrNoRows) {
		return OAuthTokens{}, ErrNotFound
	}
	if err != nil {
		return OAuthTokens{}, err
	}
	if refresh {
		if req.Scope != "" {
			approved := strings.Fields(out.Scope)
			requested := strings.Fields(req.Scope)
			if !slices.Contains(requested, "mcp:read") {
				return OAuthTokens{}, ErrOAuthScope
			}
			for _, scope := range requested {
				if !slices.Contains(approved, scope) {
					return OAuthTokens{}, ErrOAuthScope
				}
			}
			out.Scope = strings.Join(requested, " ")
			if _, err = tx.Exec("UPDATE oauth_grants SET scope=? WHERE id=?", out.Scope, grant); err != nil {
				return OAuthTokens{}, err
			}
		}
	}
	return out, tx.Commit()
}

type OAuthAccess struct {
	Owner, Workspace      int64
	ID, ClientName, Scope string
}

func (d *DB) OAuthAccess(ctx context.Context, token, resource string) (a OAuthAccess, err error) {
	now := d.now().Unix()
	err = d.db.QueryRowContext(ctx, d.db.SQL(`SELECT w.owner_user_id,workspace_id,oauth_grants.id,client_name,scope FROM oauth_grants
 JOIN workspaces w ON w.id=workspace_id WHERE access_hash=? AND resource=? AND access_until>? AND expires>? AND `+liveOAuthWorkspace), TokenHash(token), resource, now, now).Scan(&a.Owner, &a.Workspace, &a.ID, &a.ClientName, &a.Scope)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

type OAuthConnection struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Scope string `json:"scope"`
}

func (d *DB) OAuthConnections(ctx context.Context, owner, workspace int64) ([]OAuthConnection, error) {
	rows, err := d.db.QueryContext(ctx, d.db.SQL(`SELECT g.id,g.client_name,g.scope FROM oauth_grants g JOIN workspaces w ON w.id=g.workspace_id WHERE w.owner_user_id=? AND w.id=? AND g.access_hash IS NOT NULL AND g.expires>? AND g.credential_epoch=COALESCE(w.token_digest,'') ORDER BY g.client_name,g.id`), owner, workspace, d.now().Unix())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []OAuthConnection{}
	for rows.Next() {
		var c OAuthConnection
		if err := rows.Scan(&c.ID, &c.Name, &c.Scope); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
func (d *DB) RevokeOAuth(ctx context.Context, owner int64, id string) error {
	_, err := d.db.ExecContext(ctx, d.db.SQL("DELETE FROM oauth_grants WHERE id=? AND workspace_id IN (SELECT id FROM workspaces WHERE owner_user_id=?)"), id, owner)
	return err
}
