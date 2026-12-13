package execution

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"example.com/cloud-code-sandbox/server/internal/model"
	"github.com/jackc/pgx/v5"
)

// Expiry never returns a run to the queue. The original node gets a fresh
// cleanup-only lease, even when all of its execution slots are reserved.
const leaseDeadline = "clock_timestamp()+interval '12 seconds'"

func (s *Service) Claim(ctx context.Context, req model.ClaimRequest) (*model.Job, error) {
	if req.RunnerID == "" || len(req.RunnerID) > 128 || req.Capacity < 1 {
		return nil, model.ErrInvalid
	}
	capacity := min(req.Capacity, s.maxCapacity)
	return transaction(ctx, s.db, func(tx pgx.Tx) (*model.Job, error) {
		if _, err := tx.Exec(ctx, `INSERT INTO runners (id,capacity) VALUES($1,$2)
            ON CONFLICT(id) DO UPDATE SET capacity=excluded.capacity,last_seen_at=clock_timestamp()`,
			req.RunnerID, capacity); err != nil {
			return nil, err
		}
		var id string
		err := tx.QueryRow(ctx, `SELECT id FROM runs WHERE runner_id=$1 AND NOT cleaned
            AND lease_until <= clock_timestamp() ORDER BY lease_until LIMIT 1 FOR UPDATE SKIP LOCKED`,
			req.RunnerID).Scan(&id)
		recovery := err == nil
		if !recovery {
			if !errors.Is(err, pgx.ErrNoRows) {
				return nil, err
			}
			// Serialize only the short capacity check/reservation, across API replicas.
			// Without this, two different nodes could both claim the user's last slot.
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(45425, 1)`); err != nil {
				return nil, err
			}
			err = tx.QueryRow(ctx, `SELECT q.id FROM runs q WHERE q.status='queued'
                AND (SELECT count(*) FROM runs WHERE runner_id=$1 AND NOT cleaned)<$2
                AND (SELECT count(*) FROM runs WHERE owner_id=q.owner_id AND NOT cleaned)<$3
                ORDER BY q.created_at,q.id LIMIT 1 FOR UPDATE OF q SKIP LOCKED`,
				req.RunnerID, capacity, s.concurrency).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, nil
			}
			if err != nil {
				return nil, err
			}
		}
		job := model.Job{Recovery: recovery}
		err = tx.QueryRow(ctx, `UPDATE runs SET runner_id=$2,cleaned=false,lease_token=gen_random_uuid(),
            lease_until=`+leaseDeadline+`,recovering=$3,
            status=CASE WHEN $3 THEN status ELSE 'starting' END
            WHERE id=$1 RETURNING lease_token`, id, req.RunnerID, recovery).Scan(&job.Token)
		if err != nil {
			return nil, err
		}
		if !recovery {
			if _, err = appendEvent(ctx, tx, id, "status", "starting", nil); err != nil {
				return nil, err
			}
		}
		job.Run, err = readRun(tx.QueryRow(ctx, `SELECT `+fields+`,snapshot FROM runs WHERE id=$1`, id))
		return &job, err
	})
}

type lease struct {
	status, sandbox, reason string
	recovering, cleaned     bool
	lastChunk               int64
	remaining               int
	exitCode                *int
	ack                     model.Ack
}

func (s *Service) Report(ctx context.Context, req model.Report) (model.Ack, error) {
	return transaction(ctx, s.db, func(tx pgx.Tx) (model.Ack, error) {
		var l lease
		// Check expiry AFTER acquiring the row lock. A slow request queued behind a
		// concurrent report must not extend an already invalid lease.
		err := tx.QueryRow(ctx, `SELECT status,sandbox_id,reason,recovering,cleaned,last_chunk,
            output_limit-output_bytes,exit_code,cancel_requested,last_seq FROM runs
            WHERE id=$1 AND runner_id=$2 AND lease_token::text=$3 FOR UPDATE`,
			req.RunID, req.RunnerID, req.Token).Scan(&l.status, &l.sandbox, &l.reason, &l.recovering,
			&l.cleaned, &l.lastChunk, &l.remaining, &l.exitCode, &l.ack.CancelRequested, &l.ack.LastSeq)
		if errors.Is(err, pgx.ErrNoRows) {
			return l.ack, model.ErrLease
		}
		if err != nil {
			return l.ack, err
		}
		if l.cleaned {
			if req.Action == "cleaned" {
				return l.ack, nil
			}
			return l.ack, model.ErrLease
		}
		tag, err := tx.Exec(ctx, `UPDATE runs SET lease_until=`+leaseDeadline+`
            WHERE id=$1 AND lease_until>clock_timestamp()`, req.RunID)
		if err != nil {
			return l.ack, err
		}
		if tag.RowsAffected() != 1 {
			return l.ack, model.ErrLease
		}
		if _, err = tx.Exec(ctx, `UPDATE runners SET last_seen_at=clock_timestamp() WHERE id=$1`, req.RunnerID); err != nil {
			return l.ack, err
		}
		switch req.Action {
		case "heartbeat":
			return l.ack, nil
		case "cleaned":
			if l.active() {
				return l.ack, model.ErrConflict
			}
			_, err = tx.Exec(ctx, `UPDATE runs SET cleaned=true,lease_until=NULL WHERE id=$1`, req.RunID)
		case "finish":
			err = l.finish(ctx, tx, req)
		case "starting", "running", "output":
			if l.recovering || !l.active() {
				return l.ack, model.ErrLease
			}
			err = l.progress(ctx, tx, req)
		default:
			return l.ack, model.ErrInvalid
		}
		return l.ack, err
	})
}

func (l *lease) active() bool {
	return l.status == "starting" || l.status == "running"
}

func (l *lease) progress(ctx context.Context, tx pgx.Tx, r model.Report) error {
	if r.Action == "starting" {
		if r.SandboxID == "" || len(r.SandboxID) > 256 || l.status != "starting" ||
			(l.sandbox != "" && l.sandbox != r.SandboxID) {
			return model.ErrConflict
		}
		_, err := tx.Exec(ctx, `UPDATE runs SET sandbox_id=$2 WHERE id=$1`, r.RunID, r.SandboxID)
		return err
	}
	if r.Action == "running" {
		if l.sandbox == "" {
			return model.ErrConflict
		}
		if l.status == "running" {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE runs SET status='running',started_at=coalesce($2,clock_timestamp())
            WHERE id=$1`, r.RunID, r.StartedAt); err != nil {
			return err
		}
		var err error
		l.ack.LastSeq, err = appendEvent(ctx, tx, r.RunID, "status", "running", nil)
		return err
	}
	if l.status != "running" || (r.Stream != "stdout" && r.Stream != "stderr") ||
		r.Chunk < 1 || r.Data == "" || !utf8.ValidString(r.Data) {
		return model.ErrInvalid
	}
	data := strings.ReplaceAll(r.Data, "\x00", "?")
	if r.Chunk <= l.lastChunk {
		var same bool
		err := tx.QueryRow(ctx, `SELECT type=$3 AND data=$4 FROM run_events WHERE run_id=$1 AND chunk=$2`,
			r.RunID, r.Chunk, r.Stream, data).Scan(&same)
		if err != nil {
			return err
		}
		if !same {
			return model.ErrConflict
		}
		return nil
	}
	if r.Chunk != l.lastChunk+1 {
		return model.ErrConflict
	}
	if len(data) > l.remaining {
		return model.ErrQuota
	}
	if _, err := tx.Exec(ctx, `UPDATE runs SET last_chunk=$2,output_bytes=output_bytes+$3 WHERE id=$1`,
		r.RunID, r.Chunk, len(data)); err != nil {
		return err
	}
	var err error
	l.ack.LastSeq, err = appendEvent(ctx, tx, r.RunID, r.Stream, data, &r.Chunk)
	return err
}

func (l *lease) finish(ctx context.Context, tx pgx.Tx, r model.Report) error {
	if !l.active() {
		sameExit := l.exitCode == nil && r.ExitCode == nil || l.exitCode != nil && r.ExitCode != nil && *l.exitCode == *r.ExitCode
		if l.status == r.Status && l.reason == r.Reason && sameExit {
			return nil
		}
		return model.ErrConflict
	}
	if l.recovering && r.Status != "lost" {
		return model.ErrLease
	}
	switch r.Status {
	case "succeeded":
		if l.status != "running" || r.ExitCode == nil || *r.ExitCode != 0 {
			return model.ErrInvalid
		}
	case "failed":
		if r.Reason == "" {
			return model.ErrInvalid
		}
	case "cancelled":
		if !l.ack.CancelRequested {
			return model.ErrConflict
		}
	case "timed_out":
	case "lost":
		r.OutputIncomplete = true
	default:
		return model.ErrInvalid
	}
	if r.Reason == "output_limit" {
		r.Truncated = true
	}
	if _, err := tx.Exec(ctx, `UPDATE runs SET status=$2,reason=$3,exit_code=$4,truncated=$5,
        output_incomplete=$6,finished_at=coalesce($7,clock_timestamp()) WHERE id=$1`,
		r.RunID, r.Status, r.Reason, r.ExitCode, r.Truncated, r.OutputIncomplete, r.FinishedAt); err != nil {
		return err
	}
	var err error
	l.ack.LastSeq, err = appendEvent(ctx, tx, r.RunID, "status", r.Status, nil)
	return err
}

// Sweep is safe on multiple API replicas. Only a confirmed cleanup can release
// capacity. Keep a tombstone after expiry to prevent an old HTTP retry from
// silently scheduling the same untrusted program a second time.
func (s *Service) Sweep(ctx context.Context, retention time.Duration) error {
	if _, err := s.db.Exec(ctx, `WITH stale AS (
        SELECT id FROM runs WHERE status IN ('starting','running')
        AND lease_until < clock_timestamp()-interval '30 seconds'
        ORDER BY lease_until LIMIT 100 FOR UPDATE SKIP LOCKED
    ), ended AS (
        UPDATE runs SET status='lost',reason='lease_expired',output_incomplete=true,
            finished_at=clock_timestamp(),last_seq=last_seq+1
        WHERE id IN (SELECT id FROM stale) RETURNING id,last_seq
    ) INSERT INTO run_events(run_id,seq,type,data) SELECT id,last_seq,'status','lost' FROM ended`); err != nil {
		return err
	}
	if retention <= 0 {
		return nil
	}
	_, err := s.db.Exec(ctx, `WITH expired AS (
        SELECT id FROM runs WHERE cleaned AND snapshot IS NOT NULL
        AND finished_at < clock_timestamp()-$1::double precision*interval '1 second'
        ORDER BY finished_at LIMIT 100 FOR UPDATE SKIP LOCKED
    ), purged AS (
        UPDATE runs SET snapshot=NULL,sandbox_id='',lease_token=NULL WHERE id IN (SELECT id FROM expired)
        RETURNING id
    ) DELETE FROM run_events WHERE run_id IN (SELECT id FROM purged)`, retention.Seconds())
	return err
}
