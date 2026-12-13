package tasks

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Environment struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Revision int64  `json:"revision"`
}

type EnvironmentSnapshot struct {
	Payload   string `json:"payload"`
	Revision  int64  `json:"revision"`
	UpdatedAt int64  `json:"updatedAt"`
}

func (s *Service) Environments() ([]Environment, error) {
	rows, err := s.db.DB().QueryContext(s.ctx(), `SELECT w.id,w.name,s.revision FROM workspaces w JOIN workspace_sessions s ON s.workspace_id=w.id WHERE w.deleted_at IS NULL ORDER BY w.sort_order,w.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Environment{}
	for rows.Next() {
		var env Environment
		if err := rows.Scan(&env.ID, &env.Name, &env.Revision); err != nil {
			return nil, err
		}
		out = append(out, env)
	}
	return out, rows.Err()
}

func environmentName(tx *sql.Tx, id, name string) (string, error) {
	name = strings.TrimSpace(name)
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) < 1 || utf8.RuneCountInString(name) > 80 || strings.ContainsFunc(name, unicode.IsControl) {
		return "", errors.New("environment names must contain 1–80 characters without control characters")
	}
	rows, err := tx.Query(`SELECT id,name FROM workspaces WHERE deleted_at IS NULL`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var existingID, existingName string
		if err := rows.Scan(&existingID, &existingName); err != nil {
			return "", err
		}
		if existingID != id && strings.EqualFold(existingName, name) {
			return "", errors.New("an environment with that name already exists")
		}
	}
	return name, rows.Err()
}

func (s *Service) CreateEnvironment(name string) (Environment, error) {
	return s.createEnvironment(name, "")
}

func (s *Service) CreateEnvironmentFromSession(name, payload string) (Environment, error) {
	if err := validateWorkspaceSession(payload, 0); err != nil {
		return Environment{}, err
	}
	return s.createEnvironment(name, payload)
}

func (s *Service) createEnvironment(name, payload string) (Environment, error) {
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return Environment{}, err
	}
	env := Environment{ID: fmt.Sprintf("env-%x", token)}
	if payload != "" {
		env.Revision = 1
	}
	err := s.db.Tx(s.ctx(), func(tx *sql.Tx) error {
		var err error
		env.Name, err = environmentName(tx, env.ID, name)
		if err != nil {
			return err
		}
		var count int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM workspaces WHERE deleted_at IS NULL`).Scan(&count); err != nil {
			return err
		}
		if count >= 32 {
			return errors.New("close an unused environment before creating another; at most 32 environments are supported")
		}
		if _, err := tx.Exec(`INSERT INTO workspaces(id,name,sort_order) SELECT ?,?,COALESCE(MAX(sort_order),0)+1 FROM workspaces`, env.ID, env.Name); err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO workspace_sessions(workspace_id,payload,revision,updated_at) VALUES(?,?,?,?)`, env.ID, payload, env.Revision, now())
		return err
	})
	return env, err
}

func (s *Service) RenameEnvironment(id, previousName, name string) error {
	if id == "everything" {
		return errors.New("Everything cannot be renamed")
	}
	return s.db.Tx(s.ctx(), func(tx *sql.Tx) error {
		name, err := environmentName(tx, id, name)
		if err != nil {
			return err
		}
		result, err := tx.Exec(`UPDATE workspaces SET name=? WHERE id=? AND name=?`, name, id, previousName)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return errors.New("environment changed elsewhere; refresh before renaming")
		}
		return nil
	})
}

func (s *Service) ActiveEnvironment() (string, error) {
	var id string
	err := s.db.DB().QueryRowContext(s.ctx(), `SELECT COALESCE((SELECT value FROM settings WHERE key='active_workspace' AND value IN (SELECT id FROM workspaces WHERE deleted_at IS NULL)),'everything')`).Scan(&id)
	return id, err
}

func (s *Service) ActivateEnvironment(id string, revision int64) error {
	return s.db.Tx(s.ctx(), func(tx *sql.Tx) error {
		var payload string
		var current int64
		if err := tx.QueryRow(`SELECT payload,revision FROM workspace_sessions WHERE workspace_id=?`, id).Scan(&payload, &current); err != nil {
			return err
		}
		if current != revision {
			return errors.New("environment changed elsewhere; refresh before switching")
		}
		if payload != "" {
			if err := validateWorkspaceSession(payload, revision); err != nil {
				return err
			}
		}
		_, err := tx.Exec(`INSERT INTO settings(key,value,updated_at) VALUES('active_workspace',?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`, id, now())
		return err
	})
}

func (s *Service) DeleteEnvironment(id string, revision int64) error {
	if id == "everything" {
		return errors.New("Everything cannot be deleted")
	}
	return s.db.Tx(s.ctx(), func(tx *sql.Tx) error {
		var active string
		if err := tx.QueryRow(`SELECT COALESCE((SELECT value FROM settings WHERE key='active_workspace'),'everything')`).Scan(&active); err != nil {
			return err
		}
		if active == id {
			return errors.New("switch to another environment before deleting this one")
		}
		result, err := tx.Exec(`DELETE FROM workspace_sessions WHERE workspace_id=? AND revision=?`, id, revision)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return errors.New("environment changed elsewhere; refresh before deleting")
		}
		if _, err := tx.Exec(`UPDATE workspaces SET deleted_at=? WHERE id=?`, now(), id); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE workspace_lists SET deleted_at=? WHERE workspace_id=? AND deleted_at IS NULL`, now(), id); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE workspace_roots SET deleted_at=? WHERE workspace_id=? AND deleted_at IS NULL`, now(), id); err != nil {
			return err
		}
		return nil
	})
}

func (s *Service) EnvironmentSession(id string) (WorkspaceSession, error) {
	var session WorkspaceSession
	err := s.db.DB().QueryRowContext(s.ctx(), `SELECT payload,revision FROM workspace_sessions WHERE workspace_id=?`, id).Scan(&session.Payload, &session.Revision)
	return session, err
}

func (s *Service) SaveEnvironmentSession(id, payload string, revision int64) (int64, error) {
	if err := validateWorkspaceSession(payload, revision); err != nil {
		return 0, err
	}
	err := s.db.Tx(s.ctx(), func(tx *sql.Tx) error {
		var previous string
		var current, updatedAt int64
		if err := tx.QueryRow(`SELECT payload,revision,updated_at FROM workspace_sessions WHERE workspace_id=?`, id).Scan(&previous, &current, &updatedAt); err != nil {
			return err
		}
		if current != revision {
			return errors.New("workspace session changed elsewhere; reload before saving")
		}
		if previous != "" && previous != payload && validateWorkspaceSession(previous, current) == nil {
			if _, err := tx.Exec(`INSERT INTO workspace_session_history(workspace_id,revision,payload,updated_at) VALUES(?,?,?,?)`, id, current, previous, updatedAt); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`UPDATE workspace_sessions SET payload=?,revision=revision+1,updated_at=? WHERE workspace_id=?`, payload, now(), id); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM workspace_session_history WHERE workspace_id=? AND revision NOT IN (SELECT revision FROM workspace_session_history WHERE workspace_id=? ORDER BY revision DESC LIMIT 5)`, id, id)
		return err
	})
	if err != nil {
		return 0, err
	}
	return revision + 1, nil
}

func (s *Service) EnvironmentHistory(id string) ([]EnvironmentSnapshot, error) {
	if _, err := s.EnvironmentSession(id); err != nil {
		return nil, err
	}
	rows, err := s.db.DB().QueryContext(s.ctx(), `SELECT payload,revision,updated_at FROM workspace_session_history WHERE workspace_id=? ORDER BY revision DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EnvironmentSnapshot{}
	for rows.Next() {
		var snapshot EnvironmentSnapshot
		if err := rows.Scan(&snapshot.Payload, &snapshot.Revision, &snapshot.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, snapshot)
	}
	return out, rows.Err()
}

func (s *Service) RestoreEnvironmentSession(id string, historyRevision, revision int64) (int64, error) {
	var payload string
	if err := s.db.DB().QueryRowContext(s.ctx(), `SELECT payload FROM workspace_session_history WHERE workspace_id=? AND revision=?`, id, historyRevision).Scan(&payload); err != nil {
		return 0, err
	}
	return s.SaveEnvironmentSession(id, payload, revision)
}
