package tasks

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"sort"
	"strings"
)

type EnvironmentScope struct {
	Mode            string  `json:"mode"`
	ListIDs         []string `json:"listIDs"`
	RootIDs         []string `json:"rootIDs"`
	DefaultListID   string  `json:"defaultListID"`
	DefaultParentID string  `json:"defaultParentID"`
	Revision        int64   `json:"revision"`
}

var ErrScopeDestination = errors.New("choose an included list or project as the capture destination in environment settings")
var ErrScopeChanged = errors.New("environment scope changed; refresh before saving or creating work")

func (s *Service) InEnvironment(id string) *Service {
	if id == "" {
		id = "missing-environment"
	}
	return &Service{db: s.db, environmentID: id}
}

func (s *Service) InEnvironmentRevision(id string, revision int64) *Service {
	scoped := s.InEnvironment(id)
	scoped.scopeRevision = &revision
	return scoped
}

func (s *Service) EnvironmentScope(id string) (EnvironmentScope, error) {
	scope := EnvironmentScope{ListIDs: []string{}, RootIDs: []string{}}
	err := s.db.DB().QueryRowContext(s.ctx(), `SELECT scope_mode,scope_revision,COALESCE(capture_list_id,''),COALESCE(capture_parent_id,'') FROM workspaces WHERE id=?`, id).Scan(&scope.Mode, &scope.Revision, &scope.DefaultListID, &scope.DefaultParentID)
	if err != nil {
		return scope, err
	}
	for _, member := range []struct {
		query string
		ids   *[]string
	}{
		{`SELECT list_id FROM workspace_lists WHERE workspace_id=? AND deleted_at IS NULL ORDER BY list_id`, &scope.ListIDs},
		{`SELECT task_id FROM workspace_roots WHERE workspace_id=? AND deleted_at IS NULL ORDER BY task_id`, &scope.RootIDs},
	} {
		rows, err := s.db.DB().QueryContext(s.ctx(), member.query, id)
		if err != nil {
			return scope, err
		}
		for rows.Next() {
			var value string
			if err := rows.Scan(&value); err != nil {
				rows.Close()
				return scope, err
			}
			*member.ids = append(*member.ids, value)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return scope, err
		}
	}
	if scope.DefaultParentID != "" {
		err := s.db.DB().QueryRowContext(s.ctx(), `SELECT list_id FROM tasks WHERE id=? AND deleted_at IS NULL`, scope.DefaultParentID).Scan(&scope.DefaultListID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			scope.DefaultParentID = ""
		case err != nil:
			return scope, err
		}
	}
	if scope.DefaultListID != "" {
		var ok bool
		if err := s.db.DB().QueryRowContext(s.ctx(), `SELECT EXISTS(SELECT 1 FROM lists WHERE id=? AND deleted_at IS NULL)`, scope.DefaultListID).Scan(&ok); err != nil {
			return scope, err
		}
		if !ok {
			scope.DefaultListID = ""
		}
	}
	return scope, nil
}

func normalizeScopeIDs(ids []string) ([]string, error) {
	if len(ids) > 128 {
		return nil, errors.New("an environment can reference at most 128 lists and 128 project roots")
	}
	seen := map[string]bool{}
	out := []string{}
	for _, id := range ids {
		if id == "" {
			return nil, errors.New("invalid scope reference")
		}
		if !seen[id] {
			out = append(out, id)
			seen[id] = true
		}
	}
	sort.Strings(out)
	return out, nil
}

func (s *Service) SaveEnvironmentScope(id string, scope EnvironmentScope) (EnvironmentScope, error) {
	if id == "everything" {
		return EnvironmentScope{}, errors.New("Everything always includes all lists and tasks")
	}
	if (scope.Mode != "all" && scope.Mode != "selected") || scope.Revision < 0 || (scope.DefaultListID == "" && scope.DefaultParentID != "") {
		return EnvironmentScope{}, errors.New("invalid environment scope")
	}
	var err error
	if scope.ListIDs, err = normalizeScopeIDs(scope.ListIDs); err != nil {
		return EnvironmentScope{}, err
	}
	if scope.RootIDs, err = normalizeScopeIDs(scope.RootIDs); err != nil {
		return EnvironmentScope{}, err
	}
	err = s.db.Tx(s.ctx(), func(tx *sql.Tx) error {
		result, err := tx.Exec(`UPDATE workspaces SET scope_mode=?,capture_list_id=NULLIF(?,''),capture_parent_id=NULLIF(?,''),scope_revision=scope_revision+1 WHERE id=? AND scope_revision=?`, scope.Mode, scope.DefaultListID, scope.DefaultParentID, id, scope.Revision)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return ErrScopeChanged
		}
		if _, err := tx.Exec(`UPDATE workspace_lists SET deleted_at=? WHERE workspace_id=? AND deleted_at IS NULL`, now(), id); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE workspace_roots SET deleted_at=? WHERE workspace_id=? AND deleted_at IS NULL`, now(), id); err != nil {
			return err
		}
		for _, listID := range scope.ListIDs {
			if _, err := tx.Exec(`INSERT INTO workspace_lists(workspace_id,list_id) VALUES(?,?) ON CONFLICT(workspace_id,list_id) DO UPDATE SET deleted_at=NULL`, id, listID); err != nil {
				return err
			}
		}
		for _, rootID := range scope.RootIDs {
			if _, err := tx.Exec(`INSERT INTO workspace_roots(workspace_id,task_id) VALUES(?,?) ON CONFLICT(workspace_id,task_id) DO UPDATE SET deleted_at=NULL`, id, rootID); err != nil {
				return err
			}
		}
		if scope.DefaultListID != "" {
			var parentID *string
			if scope.DefaultParentID != "" {
				parentID = &scope.DefaultParentID
			}
			return s.InEnvironment(id).checkScopeCreation(tx, scope.DefaultListID, parentID)
		}
		return nil
	})
	if err != nil {
		return EnvironmentScope{}, err
	}
	scope.Revision++
	return scope, nil
}

const scopeCTE = `WITH RECURSIVE environment_task_ids(id) AS (
 SELECT t.id FROM tasks t JOIN lists l ON l.id=t.list_id
 WHERE t.deleted_at IS NULL AND l.deleted_at IS NULL AND EXISTS (
  SELECT 1 FROM workspaces w WHERE w.id=@environment AND w.deleted_at IS NULL AND (
   w.scope_mode='all' OR EXISTS (SELECT 1 FROM workspace_lists m WHERE m.workspace_id=w.id AND m.list_id=t.list_id AND m.deleted_at IS NULL)
   OR EXISTS (SELECT 1 FROM workspace_roots m WHERE m.workspace_id=w.id AND m.task_id=t.id AND m.deleted_at IS NULL)))
 UNION
 SELECT t.id FROM tasks t JOIN environment_task_ids p ON p.id=t.parent_id
 JOIN lists l ON l.id=t.list_id WHERE t.deleted_at IS NULL AND l.deleted_at IS NULL
), environment_tasks AS (
 SELECT t.rowid, t.* FROM tasks t JOIN environment_task_ids v ON v.id=t.id
), environment_lists AS (
 SELECT l.rowid, l.* FROM lists l WHERE EXISTS (
  SELECT 1 FROM workspaces w WHERE w.id=@environment AND w.deleted_at IS NULL AND (w.scope_mode='all'
   OR EXISTS (SELECT 1 FROM workspace_lists m WHERE m.workspace_id=w.id AND m.list_id=l.id AND m.deleted_at IS NULL)
   OR EXISTS (SELECT 1 FROM environment_tasks t WHERE t.list_id=l.id)))
)`

var scopeTables = regexp.MustCompile(`\b(FROM|JOIN) (tasks|lists)\b`)

func (s *Service) scopeQuery(query string, args []any) (string, []any) {
	if s.environmentID == "" {
		return query, args
	}
	query = scopeTables.ReplaceAllString(query, `${1} environment_${2}`)
	query = strings.ReplaceAll(query, `t.parent_id IS NULL`, `(t.parent_id IS NULL OR NOT EXISTS (SELECT 1 FROM environment_tasks scope_parent WHERE scope_parent.id=t.parent_id))`)
	query = strings.TrimSpace(query)
	if strings.HasPrefix(query, "WITH RECURSIVE ") {
		query = scopeCTE + ", " + strings.TrimPrefix(query, "WITH RECURSIVE ")
	} else {
		query = scopeCTE + " " + query
	}
	return query, append([]any{sql.Named("environment", s.environmentID)}, args...)
}

func (s *Service) readQuery(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	query, args = s.scopeQuery(query, args)
	return s.db.DB().QueryContext(ctx, query, args...)
}

func (s *Service) readRow(ctx context.Context, query string, args ...any) *sql.Row {
	query, args = s.scopeQuery(query, args)
	return s.db.DB().QueryRowContext(ctx, query, args...)
}

func (s *Service) ContainsTask(id string) (bool, error) {
	var exists bool
	err := s.readRow(s.ctx(), `SELECT EXISTS(SELECT 1 FROM tasks t WHERE t.id=? AND t.deleted_at IS NULL)`, id).Scan(&exists)
	return exists, err
}

func (s *Service) checkScopeCreation(tx *sql.Tx, listID string, parentID *string) error {
	if s.environmentID == "" {
		return nil
	}
	var mode string
	var revision int64
	if err := tx.QueryRow(`SELECT scope_mode,scope_revision FROM workspaces WHERE id=?`, s.environmentID).Scan(&mode, &revision); err != nil {
		return err
	}
	if s.scopeRevision != nil && *s.scopeRevision != revision {
		return ErrScopeChanged
	}
	var allowed bool
	if parentID != nil {
		query, args := s.scopeQuery(`SELECT EXISTS(SELECT 1 FROM tasks t WHERE t.id=? AND t.list_id=? AND t.deleted_at IS NULL)`, []any{*parentID, listID})
		if err := tx.QueryRow(query, args...).Scan(&allowed); err != nil {
			return err
		}
	} else {
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM lists l WHERE l.id=? AND l.deleted_at IS NULL AND (?='all' OR EXISTS(SELECT 1 FROM workspace_lists m WHERE m.workspace_id=? AND m.list_id=l.id AND m.deleted_at IS NULL)))`, listID, mode, s.environmentID).Scan(&allowed); err != nil {
			return err
		}
	}
	if !allowed {
		return ErrScopeDestination
	}
	return nil
}

func (s *Service) captureDestination() (string, *string, error) {
	scope, err := s.EnvironmentScope(s.environmentID)
	if err != nil {
		return "", nil, err
	}
	if scope.DefaultParentID != "" {
		return scope.DefaultListID, &scope.DefaultParentID, nil
	}
	if scope.DefaultListID != "" {
		return scope.DefaultListID, nil, nil
	}
	if scope.Mode == "selected" {
		return "", nil, ErrScopeDestination
	}
	id, err := (&Service{db: s.db}).inboxID()
	return id, nil, err
}
