package store

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"plandillo/internal/database"
)

// Agent is an owner-level profile. A CEO has no home and can join any of the owner's workspaces; a developer or QA
// joins only its home workspace.
type Agent struct {
	ID, OwnerID          int64
	HomeWorkspaceID      *int64 // nil: CEO, can join any of the owner's workspaces
	Role, Name, Title    string
	Instructions         string
	InstructionsVersion  int64
	CreatedAt, UpdatedAt int64
}

// TeamMember is a profile's membership in one workspace.
type TeamMember struct {
	Agent
	WorkspaceID int64
	Active      bool
	ReportsTo   *int64 // agent ID of the manager in the same workspace
}

type AgentChange struct { // nil fields keep the stored value; Role and HomeWorkspaceID are read on create only
	Role, Name, Title, Instructions *string
	HomeWorkspaceID                 *int64
}

var (
	ErrAgentInput     = errors.New("invalid agent: role must be ceo, developer or qa; name 1-80 characters; title up to 80; instructions up to 32768 bytes; developer and qa need a home workspace, a ceo has none")
	ErrSecondCEO      = errors.New("this workspace already has an active CEO; detach it first")
	ErrAgentHome      = errors.New("a developer or qa agent can only join its home workspace")
	ErrReportingCycle = errors.New("the manager must be another active member of the same workspace and must not report to this agent")
)

const agentColumns = "a.id,a.owner_user_id,a.home_workspace_id,a.role,a.name,a.title,a.instructions,a.instructions_version,a.created_at,a.updated_at"
const memberQuery = "SELECT " + agentColumns + ",m.workspace_id,m.active,m.reports_to FROM workspace_agents m JOIN agents a ON a.id=m.agent_id "

// activeMember matches an active member of one of the owner's active workspaces; its arguments are owner, workspace, agent.
const activeMember = "m.owner_user_id=? AND m.workspace_id=? AND m.agent_id=? AND m.active=1 AND EXISTS(SELECT 1 FROM workspaces w WHERE w.id=m.workspace_id AND w.archived_at IS NULL)"

func scanAgent(row scanner, extra ...any) (v Agent, err error) {
	dest := append([]any{&v.ID, &v.OwnerID, &v.HomeWorkspaceID, &v.Role, &v.Name, &v.Title, &v.Instructions, &v.InstructionsVersion, &v.CreatedAt, &v.UpdatedAt}, extra...)
	return v, notFoundIf(row.Scan(dest...))
}
func scanMember(row scanner) (m TeamMember, err error) {
	m.Agent, err = scanAgent(row, &m.WorkspaceID, &m.Active, &m.ReportsTo)
	return
}

// ownerTx opens the owner's write transaction and takes the writer lock on both engines before any invariant is
// checked. An unknown or disabled owner is ErrNotFound.
func (s *Store) ownerTx(ctx context.Context, owner int64) (*database.Tx, error) {
	tx, err := s.db.BeginOwnerTx(ctx, owner)
	if err != nil {
		return nil, err
	}
	res, err := tx.Exec("UPDATE users SET updated_at=updated_at WHERE id=? AND is_active=1", owner)
	var n int64
	if err == nil {
		n, err = res.RowsAffected()
	}
	if err == nil && n == 0 {
		err = ErrNotFound
	}
	if err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	return tx, nil
}

func activeSpace(tx *database.Tx, owner, workspaceID int64) error {
	var ok bool
	err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM workspaces WHERE id=? AND owner_user_id=? AND archived_at IS NULL)", workspaceID, owner).Scan(&ok)
	if err == nil && !ok {
		err = ErrNotFound
	}
	return err
}

// SaveAgent creates a profile (id 0) or changes its name, title and instructions. instructions_version rises only
// when the trimmed instructions differ from the stored text.
func (s *Store) SaveAgent(ctx context.Context, owner, id int64, in AgentChange) (Agent, error) {
	var v Agent
	tx, err := s.ownerTx(ctx, owner)
	if err != nil {
		return v, err
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().Unix()
	if id == 0 {
		if in.Role == nil || in.Name == nil {
			return v, ErrAgentInput
		}
		v = Agent{OwnerID: owner, Role: *in.Role, HomeWorkspaceID: in.HomeWorkspaceID, InstructionsVersion: 1, CreatedAt: now}
		switch {
		case v.Role != "ceo" && v.Role != "developer" && v.Role != "qa", (v.Role == "ceo") != (v.HomeWorkspaceID == nil):
			return v, ErrAgentInput
		case v.HomeWorkspaceID != nil:
			if err = activeSpace(tx, owner, *v.HomeWorkspaceID); err != nil {
				return v, err
			}
		}
	} else if v, err = scanAgent(tx.QueryRow("SELECT "+agentColumns+" FROM agents a WHERE a.id=? AND a.owner_user_id=?", id, owner)); err != nil {
		return v, err
	}
	if in.Name != nil {
		v.Name = strings.TrimSpace(*in.Name)
	}
	if in.Title != nil {
		v.Title = strings.TrimSpace(*in.Title)
	}
	if in.Instructions != nil {
		if text := strings.TrimSpace(*in.Instructions); text != v.Instructions {
			if id != 0 {
				v.InstructionsVersion++
			}
			v.Instructions = text
		}
	}
	if n := utf8.RuneCountInString(v.Name); n == 0 || n > 80 || utf8.RuneCountInString(v.Title) > 80 || len(v.Instructions) > 32768 {
		return v, ErrAgentInput
	}
	v.UpdatedAt = now
	if id == 0 {
		err = tx.QueryRow("INSERT INTO agents(owner_user_id,home_workspace_id,role,name,title,instructions,instructions_version,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?) RETURNING id",
			owner, v.HomeWorkspaceID, v.Role, v.Name, v.Title, v.Instructions, v.InstructionsVersion, now, now).Scan(&v.ID)
	} else {
		_, err = tx.Exec("UPDATE agents SET name=?,title=?,instructions=?,instructions_version=?,updated_at=? WHERE id=?", v.Name, v.Title, v.Instructions, v.InstructionsVersion, now, id)
	}
	if err != nil {
		return v, err
	}
	return v, tx.Commit()
}

// AttachAgent makes the profile an active member of the workspace. A detached member comes back without a manager;
// an active one is returned unchanged.
func (s *Store) AttachAgent(ctx context.Context, owner, workspaceID, agentID int64) (TeamMember, error) {
	var m TeamMember
	tx, err := s.ownerTx(ctx, owner)
	if err != nil {
		return m, err
	}
	defer func() { _ = tx.Rollback() }()
	if err = activeSpace(tx, owner, workspaceID); err != nil {
		return m, err
	}
	a, err := scanAgent(tx.QueryRow("SELECT "+agentColumns+" FROM agents a WHERE a.id=? AND a.owner_user_id=?", agentID, owner))
	if err != nil {
		return m, err
	}
	if a.HomeWorkspaceID != nil && *a.HomeWorkspaceID != workspaceID {
		return m, ErrAgentHome
	}
	if a.Role == "ceo" {
		var taken bool
		if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM workspace_agents m JOIN agents a ON a.id=m.agent_id WHERE m.workspace_id=? AND m.active=1 AND a.role='ceo' AND m.agent_id<>?)", workspaceID, agentID).Scan(&taken); err != nil {
			return m, err
		}
		if taken {
			return m, ErrSecondCEO
		}
	}
	now := time.Now().Unix()
	if _, err = tx.Exec(`INSERT INTO workspace_agents(workspace_id,agent_id,owner_user_id,created_at,updated_at) VALUES (?,?,?,?,?)
 ON CONFLICT(workspace_id,agent_id) DO UPDATE SET active=1,reports_to=NULL,updated_at=excluded.updated_at WHERE workspace_agents.active=0`,
		workspaceID, agentID, owner, now, now); err != nil {
		return m, err
	}
	if m, err = scanMember(tx.QueryRow(memberQuery+"WHERE m.workspace_id=? AND m.agent_id=?", workspaceID, agentID)); err != nil {
		return m, err
	}
	return m, tx.Commit()
}

// SetManager sets whom the member reports to in the workspace; nil clears it.
func (s *Store) SetManager(ctx context.Context, owner, workspaceID, agentID int64, managerID *int64) (TeamMember, error) {
	var m TeamMember
	tx, err := s.ownerTx(ctx, owner)
	if err != nil {
		return m, err
	}
	defer func() { _ = tx.Rollback() }()
	if m, err = scanMember(tx.QueryRow(memberQuery+"WHERE "+activeMember, owner, workspaceID, agentID)); err != nil {
		return m, err
	}
	if managerID != nil {
		var ok bool
		if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM workspace_agents m WHERE "+activeMember+")", owner, workspaceID, *managerID).Scan(&ok); err != nil {
			return m, err
		}
		if !ok || *managerID == agentID {
			return m, ErrReportingCycle
		}
		// Walk up from the manager; the seen set stops on a cycle that should not exist but must not hang us.
		seen := map[int64]bool{}
		for up := managerID; up != nil && !seen[*up]; {
			if *up == agentID {
				return m, ErrReportingCycle
			}
			seen[*up] = true
			var next *int64
			if err = tx.QueryRow("SELECT reports_to FROM workspace_agents WHERE workspace_id=? AND agent_id=?", workspaceID, *up).Scan(&next); err != nil {
				return m, err
			}
			up = next
		}
	}
	if _, err = tx.Exec("UPDATE workspace_agents SET reports_to=?,updated_at=? WHERE workspace_id=? AND agent_id=?", managerID, time.Now().Unix(), workspaceID, agentID); err != nil {
		return m, err
	}
	m.ReportsTo = managerID
	return m, tx.Commit()
}

// DetachAgent ends an active membership; members who reported to the agent lose their manager.
func (s *Store) DetachAgent(ctx context.Context, owner, workspaceID, agentID int64) error {
	tx, err := s.ownerTx(ctx, owner)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = scanMember(tx.QueryRow(memberQuery+"WHERE "+activeMember, owner, workspaceID, agentID)); err != nil {
		return err
	}
	now := time.Now().Unix()
	if _, err = tx.Exec("UPDATE workspace_agents SET active=0,reports_to=NULL,updated_at=? WHERE workspace_id=? AND agent_id=?", now, workspaceID, agentID); err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE workspace_agents SET reports_to=NULL,updated_at=? WHERE workspace_id=? AND reports_to=?", now, workspaceID, agentID); err != nil {
		return err
	}
	return tx.Commit()
}

// Team lists the active members of the owner's workspace, CEO first, then by agent ID.
func (s *Store) Team(ctx context.Context, owner, workspaceID int64) ([]TeamMember, error) {
	rows, err := s.db.ReadQueryContext(ctx, memberQuery+"WHERE m.owner_user_id=? AND m.workspace_id=? AND m.active=1 ORDER BY a.role<>'ceo',a.id", owner, workspaceID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []TeamMember{}
	for rows.Next() {
		m, err := scanMember(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
