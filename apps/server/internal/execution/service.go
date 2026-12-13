// Package execution owns the PostgreSQL queue, immutable snapshots and event log.
package execution

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"example.com/cloud-code-sandbox/server/internal/catalog"
	"example.com/cloud-code-sandbox/server/internal/model"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Service struct {
	db                                   *pgxpool.Pool
	concurrency, queueLimit, maxCapacity int
}

func New(db *pgxpool.Pool) *Service {
	return &Service{
		db: db, concurrency: positive("USER_CONCURRENCY", 2),
		queueLimit: positive("USER_QUEUE_LIMIT", 10), maxCapacity: positive("RUNNER_MAX_CAPACITY", 4),
	}
}

func positive(name string, fallback int) int {
	n, err := strconv.Atoi(os.Getenv(name))
	if err != nil || n < 1 || n > 10000 {
		return fallback
	}
	return n
}

func transaction[T any](ctx context.Context, db *pgxpool.Pool, fn func(pgx.Tx) (T, error)) (T, error) {
	var value T
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		var err error
		value, err = fn(tx)
		return err
	})
	if err != nil {
		var zero T
		return zero, translate(err)
	}
	return value, nil
}

func translate(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return model.ErrNotFound
	}
	return err
}

const fields = `id,workspace_id,status,created_at,started_at,finished_at,exit_code,reason,
    cancel_requested,last_seq,truncated,output_incomplete,coalesce(retry_of_run_id::text,''),cleaned,sandbox_id`

func readRun(row pgx.Row) (model.Run, error) {
	var r model.Run
	err := row.Scan(&r.ID, &r.WorkspaceID, &r.Status, &r.CreatedAt, &r.StartedAt, &r.FinishedAt,
		&r.ExitCode, &r.Reason, &r.CancelRequested, &r.LastSeq, &r.Truncated, &r.OutputIncomplete,
		&r.RetryOfRunID, &r.Cleaned, &r.SandboxID, &r.Snapshot)
	return r, translate(err)
}

func (s *Service) Get(ctx context.Context, owner, id string) (model.Run, error) {
	return readRun(s.db.QueryRow(ctx, `SELECT `+fields+`,snapshot FROM runs
        WHERE id=$1 AND owner_id=$2 AND snapshot IS NOT NULL`, id, owner))
}

func (s *Service) List(ctx context.Context, owner, workspace string) ([]model.Run, error) {
	if err := s.db.QueryRow(ctx, `SELECT 1 FROM workspaces WHERE id=$1 AND owner_id=$2
        AND deleted_at IS NULL`, workspace, owner).Scan(new(int)); err != nil {
		return nil, translate(err)
	}
	rows, err := s.db.Query(ctx, `SELECT `+fields+`,NULL::jsonb FROM runs
        WHERE workspace_id=$1 AND owner_id=$2 AND snapshot IS NOT NULL
        ORDER BY created_at DESC, id DESC LIMIT 100`, workspace, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []model.Run{}
	for rows.Next() {
		r, err := readRun(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

func (s *Service) Events(ctx context.Context, owner, id string, after int64) ([]model.RunEvent, error) {
	events, _, err := s.EventPage(ctx, owner, id, after)
	return events, err
}

// EventPage reads the terminal cursor in the same MVCC snapshot as the events.
// An idle stream never needs to load the source files or stdin.
func (s *Service) EventPage(ctx context.Context, owner, id string, after int64) ([]model.RunEvent, bool, error) {
	if after < 0 {
		return nil, false, model.ErrInvalid
	}
	// The outer join distinguishes an empty page from a forbidden/missing run in one read.
	rows, err := s.db.Query(ctx, `SELECT coalesce(e.seq,0),coalesce(e.type,''),coalesce(e.data,''),
        coalesce(e.created_at,r.created_at), r.finished_at IS NOT NULL, r.last_seq FROM runs r
        LEFT JOIN run_events e ON r.id=e.run_id AND e.seq>$3
        WHERE r.id=$1 AND r.owner_id=$2 AND r.snapshot IS NOT NULL ORDER BY e.seq LIMIT 256`, id, owner, after)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var events []model.RunEvent
	var terminal bool
	var last int64
	for rows.Next() {
		var e model.RunEvent
		if err := rows.Scan(&e.Seq, &e.Type, &e.Data, &e.CreatedAt, &terminal, &last); err != nil {
			return nil, false, err
		}
		if e.Seq == 0 {
			return []model.RunEvent{}, terminal && after >= last, nil
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if events == nil {
		return nil, false, model.ErrNotFound
	}
	return events, terminal && events[len(events)-1].Seq >= last, nil
}

func (s *Service) Create(ctx context.Context, owner, workspace, key string, req model.Submit) (model.Run, error) {
	if len(req.Stdin) > 64<<10 || !utf8.ValidString(req.Stdin) || strings.ContainsRune(req.Stdin, 0) {
		return model.Run{}, model.ErrInvalid
	}
	return s.enqueue(ctx, owner, workspace, key, "", req)
}

func (s *Service) Retry(ctx context.Context, owner, id, key string) (model.Run, error) {
	return s.enqueue(ctx, owner, "", key, id, model.Submit{})
}

func (s *Service) enqueue(ctx context.Context, owner, workspace, key, retry string, req model.Submit) (model.Run, error) {
	if len(key) < 1 || len(key) > 128 || strings.IndexFunc(key, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return model.Run{}, model.ErrInvalid
	}
	payload, err := json.Marshal([]any{workspace, retry, req})
	if err != nil {
		return model.Run{}, err
	}
	hash := sha256.Sum256(payload)
	return transaction(ctx, s.db, func(tx pgx.Tx) (model.Run, error) {
		var zero model.Run
		// One user's duplicate checks and queue-limit checks must see preceding commits.
		if err := tx.QueryRow(ctx, `SELECT 1 FROM users WHERE id=$1 FOR UPDATE`, owner).Scan(new(int)); err != nil {
			return zero, err
		}
		var id string
		var same bool
		err := tx.QueryRow(ctx, `SELECT id,request_hash=$3 AND snapshot IS NOT NULL
            FROM runs WHERE owner_id=$1 AND idempotency_key=$2`, owner, key, hash[:]).Scan(&id, &same)
		if err == nil {
			if !same {
				return zero, model.ErrKey
			}
			return readRun(tx.QueryRow(ctx, `SELECT `+fields+`,snapshot FROM runs WHERE id=$1 AND owner_id=$2`, id, owner))
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return zero, err
		}
		var snap model.Snapshot
		if retry != "" {
			// Never infer retry inputs from the current workspace.
			err = tx.QueryRow(ctx, `SELECT w.id,r.snapshot FROM runs r JOIN workspaces w ON w.id=r.workspace_id
                WHERE r.id=$1 AND r.owner_id=$2 AND w.owner_id=$2 AND w.deleted_at IS NULL
                AND r.snapshot IS NOT NULL FOR UPDATE OF w`, retry, owner).Scan(&workspace, &snap)
			if err != nil {
				return zero, err
			}
		} else {
			var language string
			err = tx.QueryRow(ctx, `SELECT language,revision,files FROM workspaces
                WHERE id=$1 AND owner_id=$2 AND deleted_at IS NULL FOR UPDATE`, workspace, owner).
				Scan(&language, &snap.Revision, &snap.Files)
			if err != nil {
				return zero, err
			}
			if snap.Revision != req.Revision {
				return zero, model.ErrConflict
			}
			if err = model.ValidateFiles(language, snap.Files, req.Entry); err != nil {
				return zero, err
			}
			snap.Entry, snap.Stdin, snap.Template = req.Entry, req.Stdin, catalog.Template(language)
			if snap.Template.Image == "" {
				return zero, errors.New("execution template unavailable")
			}
		}
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM runs WHERE owner_id=$1 AND status='queued'`, owner).Scan(&count); err != nil {
			return zero, err
		}
		if count >= s.queueLimit {
			return zero, model.ErrQuota
		}
		r, err := readRun(tx.QueryRow(ctx, `INSERT INTO runs
            (workspace_id,owner_id,idempotency_key,request_hash,retry_of_run_id,snapshot,output_limit)
            VALUES ($1,$2,$3,$4,nullif($5,'')::uuid,$6,$7) RETURNING `+fields+`,snapshot`,
			workspace, owner, key, hash[:], retry, snap, snap.Template.Limits.OutputBytes))
		if err != nil {
			return zero, err
		}
		_, err = tx.Exec(ctx, `INSERT INTO run_events(run_id,seq,type,data) VALUES($1,1,'status','queued')`, r.ID)
		return r, err
	})
}

// Call only while holding the run row lock. The sequence and event commit atomically.
func appendEvent(ctx context.Context, tx pgx.Tx, id, kind, data string, chunk *int64) (int64, error) {
	var seq int64
	err := tx.QueryRow(ctx, `WITH bumped AS (
        UPDATE runs SET last_seq=last_seq+1 WHERE id=$1 RETURNING id,last_seq)
        INSERT INTO run_events(run_id,seq,type,data,chunk)
        SELECT id,last_seq,$2,$3,$4 FROM bumped RETURNING seq`, id, kind, data, chunk).Scan(&seq)
	return seq, err
}

func (s *Service) Cancel(ctx context.Context, owner, id string) (model.Run, error) {
	return transaction(ctx, s.db, func(tx pgx.Tx) (model.Run, error) {
		r, err := readRun(tx.QueryRow(ctx, `SELECT `+fields+`,snapshot FROM runs
            WHERE id=$1 AND owner_id=$2 AND snapshot IS NOT NULL FOR UPDATE`, id, owner))
		if err != nil || r.CancelRequested || r.FinishedAt != nil {
			return r, err
		}
		event := "cancelling"
		if r.Status == "queued" {
			event = "cancelled"
			_, err = tx.Exec(ctx, `UPDATE runs SET cancel_requested=true,status='cancelled',
                reason='cancelled',finished_at=clock_timestamp() WHERE id=$1 AND owner_id=$2`, id, owner)
		} else {
			_, err = tx.Exec(ctx, `UPDATE runs SET cancel_requested=true WHERE id=$1 AND owner_id=$2`, id, owner)
		}
		if err != nil {
			return r, err
		}
		if _, err = appendEvent(ctx, tx, id, "status", event, nil); err != nil {
			return r, err
		}
		return readRun(tx.QueryRow(ctx, `SELECT `+fields+`,snapshot FROM runs WHERE id=$1 AND owner_id=$2`, id, owner))
	})
}
