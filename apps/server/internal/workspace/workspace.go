package workspace

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"example.com/cloud-code-sandbox/server/internal/model"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Service struct{ DB *pgxpool.Pool }

func valid(name string) bool {
	return strings.TrimSpace(name) != "" && utf8.RuneCountInString(name) <= 64 && strings.IndexFunc(name, unicode.IsControl) < 0
}

const cols = `w.id, w.name, w.language, w.files, w.entry, w.revision, w.updated_at,
 coalesce((SELECT status FROM runs WHERE workspace_id=w.id AND owner_id=w.owner_id AND snapshot IS NOT NULL ORDER BY created_at DESC LIMIT 1),'')`

func read(row pgx.Row) (model.Workspace, error) {
	var w model.Workspace
	err := row.Scan(&w.ID, &w.Name, &w.Language, &w.Files, &w.Entry, &w.Revision, &w.UpdatedAt, &w.LastStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return w, model.ErrNotFound
	}
	return w, err
}

func (s Service) List(ctx context.Context, owner string) ([]model.Workspace, error) {
	rows, err := s.DB.Query(ctx, "SELECT "+cols+" FROM workspaces w WHERE owner_id=$1 AND deleted_at IS NULL ORDER BY updated_at DESC", owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []model.Workspace{}
	for rows.Next() {
		w, err := read(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, w)
	}
	return list, rows.Err()
}
func (s Service) Get(ctx context.Context, owner, id string) (model.Workspace, error) {
	return read(s.DB.QueryRow(ctx, "SELECT "+cols+" FROM workspaces w WHERE owner_id=$1 AND id=$2 AND deleted_at IS NULL", owner, id))
}
func (s Service) Create(ctx context.Context, owner string, v model.NewWorkspace) (model.Workspace, error) {
	if !valid(v.Name) {
		return model.Workspace{}, model.ErrInvalid
	}
	var entry, code string
	switch v.Language {
	case "python":
		entry, code = "main.py", "import sys\n\nname = sys.stdin.read().strip() or 'World'\nprint(f'Hello, {name}!')\n"
	case "node":
		entry, code = "main.js", "const fs = require('node:fs');\n\nconst name = fs.readFileSync(0, 'utf8').trim() || 'World';\nconsole.log('Hello, ' + name + '!');\n"
	default:
		return model.Workspace{}, model.ErrInvalid
	}
	return read(s.DB.QueryRow(ctx, `INSERT INTO workspaces AS w(owner_id,name,language,files,entry)
 VALUES($1,$2,$3,$4,$5) RETURNING `+cols, owner, strings.TrimSpace(v.Name), v.Language, map[string]string{entry: code}, entry))
}
func (s Service) Save(ctx context.Context, owner, id string, v model.SaveWorkspace) (model.Workspace, error) {
	w, err := s.Get(ctx, owner, id)
	if err != nil {
		return model.Workspace{}, err
	}
	if !valid(v.Name) || model.ValidateFiles(w.Language, v.Files, v.Entry) != nil {
		return model.Workspace{}, model.ErrInvalid
	}
	saved, err := read(s.DB.QueryRow(ctx, `UPDATE workspaces AS w SET name=$3,files=$4,entry=$5,revision=revision+1,
 updated_at=clock_timestamp() WHERE owner_id=$1 AND id=$2 AND deleted_at IS NULL AND revision=$6 RETURNING `+cols,
		owner, id, strings.TrimSpace(v.Name), v.Files, v.Entry, v.Revision))
	if errors.Is(err, model.ErrNotFound) {
		return saved, model.ErrConflict
	}
	return saved, err
}
func (s Service) Delete(ctx context.Context, owner, id string) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, "SELECT 1 FROM workspaces WHERE owner_id=$1 AND id=$2 AND deleted_at IS NULL FOR UPDATE", owner, id).Scan(new(int))
		if errors.Is(err, pgx.ErrNoRows) {
			return model.ErrNotFound
		}
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE workspaces SET deleted_at=now(),files='{}',entry='',name=''
  WHERE owner_id=$1 AND id=$2 AND NOT EXISTS(SELECT FROM runs WHERE workspace_id=$2 AND finished_at IS NULL)`, owner, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return model.ErrActive
		}
		return nil
	})
}
