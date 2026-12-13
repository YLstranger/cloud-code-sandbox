package execution

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"example.com/cloud-code-sandbox/server/internal/model"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

func TestBadRequestsBeforeSQL(t *testing.T) {
	s := New(nil)
	for _, key := range []string{"", "bad key", "\x00", strings.Repeat("a", 129)} {
		_, err := s.Create(t.Context(), "", "", key, model.Submit{})
		want(t, err, model.ErrInvalid)
	}
	for _, input := range []string{"\x00", "\xff", strings.Repeat("x", 65537)} {
		_, err := s.Create(t.Context(), "", "", "k", model.Submit{Stdin: input})
		want(t, err, model.ErrInvalid)
	}
	_, err := s.Claim(t.Context(), model.ClaimRequest{RunnerID: "x"})
	want(t, err, model.ErrInvalid)
}

func want(t *testing.T, err, expected error) {
	t.Helper()
	if !errors.Is(err, expected) {
		t.Fatalf("error = %v, want %v", err, expected)
	}
}

// An isolated queue is essential: tests calling Claim must never acquire work
// from another suite or from an API connected to the same PostgreSQL server.
// Reports below exercise the database protocol, not user-code execution.
type fixture struct {
	*Service
	ctx                     context.Context
	owner, other, workspace string
	req                     model.Submit
}

func postgres(t *testing.T) *fixture {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is required for PostgreSQL integration tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	cfg, err := pgxpool.ParseConfig(url)
	want(t, err, nil)
	admin, err := pgxpool.NewWithConfig(ctx, cfg.Copy())
	want(t, err, nil)
	t.Cleanup(admin.Close)
	schema := fmt.Sprintf("queue_test_%x", []byte(rand.Text()[:12]))
	_, err = admin.Exec(ctx, "CREATE SCHEMA "+schema)
	want(t, err, nil)
	t.Cleanup(func() {
		clean, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		if _, err := admin.Exec(clean, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	want(t, err, nil)
	t.Cleanup(pool.Close)
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer sqlDB.Close()
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, os.DirFS("../../migrations"))
	want(t, err, nil)
	_, err = provider.Up(ctx)
	want(t, err, nil)
	f := &fixture{Service: New(pool), ctx: ctx, req: model.Submit{Revision: 1, Entry: "main.py", Stdin: "输入\n"}}
	f.concurrency, f.queueLimit, f.maxCapacity = 2, 10, 4
	for name, id := range map[string]*string{"anna": &f.owner, "brian": &f.other} {
		want(t, pool.QueryRow(ctx, `INSERT INTO users(username,password_hash) VALUES($1,'test-only')
            RETURNING id`, name).Scan(id), nil)
	}
	want(t, pool.QueryRow(ctx, `INSERT INTO workspaces(owner_id,name,language,files,entry)
        VALUES ($1,'Demo','python','{"main.py":"import helper","helper.py":"v=1"}','main.py')
        RETURNING id`, f.owner).Scan(&f.workspace), nil)
	return f
}

func (f *fixture) create(t *testing.T, key string) model.Run {
	t.Helper()
	r, err := f.Create(f.ctx, f.owner, f.workspace, key, f.req)
	want(t, err, nil)
	return r
}

func (f *fixture) claim(t *testing.T, node string) *model.Job {
	t.Helper()
	job, err := f.Claim(f.ctx, model.ClaimRequest{RunnerID: node, Capacity: 4})
	want(t, err, nil)
	return job
}

func TestPostgresSnapshotsAndOwnership(t *testing.T) {
	f := postgres(t)
	type result struct {
		run model.Run
		err error
	}
	submitted := make(chan result, 4)
	for range cap(submitted) {
		go func() {
			r, err := f.Create(f.ctx, f.owner, f.workspace, "key", f.req)
			submitted <- result{r, err}
		}()
	}
	var first model.Run
	for range cap(submitted) {
		got := <-submitted
		want(t, got.err, nil)
		if first.ID != "" && got.run.ID != first.ID {
			t.Fatal("duplicate submission scheduled another run")
		}
		first = got.run
	}
	if first.Snapshot == nil || first.Snapshot.Files["helper.py"] != "v=1" ||
		first.Snapshot.Stdin != f.req.Stdin || !strings.Contains(first.Snapshot.Template.Image, "@sha256:") ||
		first.Snapshot.Template.Network != "none" || first.Snapshot.Template.Limits.OutputBytes < 1 {
		t.Fatalf("incomplete snapshot: %+v", first.Snapshot)
	}
	modified := f.req
	modified.Stdin = "different"
	_, err := f.Create(f.ctx, f.owner, f.workspace, "key", modified)
	want(t, err, model.ErrKey)
	_, err = f.Retry(f.ctx, f.owner, first.ID, "key")
	want(t, err, model.ErrKey)
	_, err = f.Get(f.ctx, f.other, first.ID)
	want(t, err, model.ErrNotFound)
	_, err = f.Create(f.ctx, f.other, f.workspace, "key", f.req)
	want(t, err, model.ErrNotFound)
	_, err = f.List(f.ctx, f.other, f.workspace)
	want(t, err, model.ErrNotFound)
	_, err = f.Retry(f.ctx, f.other, first.ID, "new")
	want(t, err, model.ErrNotFound)
	_, err = f.Cancel(f.ctx, f.other, first.ID)
	want(t, err, model.ErrNotFound)
	_, err = f.Events(f.ctx, f.other, first.ID, 0)
	want(t, err, model.ErrNotFound)
	var secondSpace string
	want(t, f.db.QueryRow(f.ctx, `INSERT INTO workspaces(owner_id,name,language,files,entry)
		VALUES ($1,'Second','node','{"main.js":"console.log(1)"}','main.js') RETURNING id`,
		f.other).Scan(&secondSpace), nil)
	second, err := f.Create(f.ctx, f.other, secondSpace, "key", model.Submit{Revision: 1, Entry: "main.js"})
	want(t, err, nil)
	if second.ID == first.ID || second.Snapshot.Template.Language != "node" {
		t.Fatal("same idempotency key must have independent user scopes")
	}

	_, err = f.db.Exec(f.ctx, `UPDATE workspaces SET revision=2,files='{"main.py":"v=2"}' WHERE id=$1`, f.workspace)
	want(t, err, nil)
	_, err = f.Create(f.ctx, f.owner, f.workspace, "new", f.req)
	want(t, err, model.ErrConflict)
	if f.create(t, "key").ID != first.ID {
		t.Fatal("a replay after editing should still return the original run")
	}
	retry, err := f.Retry(f.ctx, f.owner, first.ID, "again")
	want(t, err, nil)
	if retry.ID == first.ID || retry.RetryOfRunID != first.ID || !reflect.DeepEqual(retry.Snapshot, first.Snapshot) {
		t.Fatalf("retry did not copy the immutable inputs: %+v", retry)
	}
	history, err := f.List(f.ctx, f.owner, f.workspace)
	want(t, err, nil)
	if len(history) != 2 || history[0].Snapshot != nil {
		t.Fatalf("history = %+v", history)
	}
}

func TestPostgresEventsAndCancellation(t *testing.T) {
	f := postgres(t)
	f.queueLimit, f.maxCapacity = 1, 1
	skip := f.create(t, "cancel")
	_, err := f.Create(f.ctx, f.owner, f.workspace, "too-many", f.req)
	want(t, err, model.ErrQuota)
	cancelled, err := f.Cancel(f.ctx, f.owner, skip.ID)
	want(t, err, nil)
	if cancelled.Status != "cancelled" || !cancelled.Cleaned || f.claim(t, "node") != nil {
		t.Fatal("queued cancellation was not atomic")
	}
	run := f.create(t, "run")
	job := f.claim(t, "node")
	if job == nil || job.Recovery || job.Run.ID != run.ID {
		t.Fatalf("bad claim: %+v", job)
	}
	next := f.create(t, "next")
	report := model.Report{RunnerID: "node", RunID: run.ID, Token: job.Token, SandboxID: "sandbox"}
	send := func(action string, expected error) model.Ack {
		t.Helper()
		report.Action = action
		ack, err := f.Report(f.ctx, report)
		want(t, err, expected)
		return ack
	}
	send("cleaned", model.ErrConflict)
	send("starting", nil)
	send("running", nil)
	send("running", nil)
	report.Chunk, report.Stream, report.Data = 1, "stdout", "hello\x00"
	ack := send("output", nil)
	if ack.LastSeq != 4 || send("output", nil) != ack {
		t.Fatal("duplicate output changed LastSeq")
	}
	report.Data = "changed"
	send("output", model.ErrConflict)
	report.Chunk = 3
	send("output", model.ErrConflict)
	report.Chunk, report.Stream = 2, "stderr"
	report.Data = strings.Repeat("x", job.Run.Snapshot.Template.Limits.OutputBytes)
	send("output", model.ErrQuota)
	report.Data = "错误"
	send("output", nil)
	pending, err := f.Cancel(f.ctx, f.owner, run.ID)
	want(t, err, nil)
	if pending.Status != "running" || !send("heartbeat", nil).CancelRequested {
		t.Fatal("cancellation intent must not mark the sandbox stopped")
	}
	// The process exited successfully before the stop reached the node.
	report.Status, report.ExitCode = "succeeded", new(int)
	ack = send("finish", nil)
	if send("finish", nil) != ack || f.claim(t, "node") != nil {
		t.Fatal("finish replay or release before cleanup")
	}
	report.Status = "cancelled"
	send("finish", model.ErrConflict)
	send("cleaned", nil)
	send("cleaned", nil)
	newService := New(f.db)
	r, err := newService.Get(f.ctx, f.owner, run.ID)
	want(t, err, nil)
	if r.Status != "succeeded" || !r.Cleaned || r.LastSeq != ack.LastSeq || r.LastSeq != 7 {
		t.Fatalf("lost final result: %+v", r)
	}
	for cursor := int64(0); cursor <= r.LastSeq; cursor++ {
		events, err := newService.Events(f.ctx, f.owner, run.ID, cursor)
		want(t, err, nil)
		if int64(len(events)) != r.LastSeq-cursor {
			t.Fatalf("missing events after %d: %+v", cursor, events)
		}
		for i, e := range events {
			if e.Seq != cursor+int64(i)+1 || (e.Seq == 4 && e.Data != "hello?") || (e.Seq == 5 && e.Type != "stderr") {
				t.Fatalf("bad event %+v", e)
			}
		}
	}
	if job := f.claim(t, "node"); job == nil || job.Run.ID != next.ID {
		t.Fatal("cleanup did not return the reserved slot")
	}
}
