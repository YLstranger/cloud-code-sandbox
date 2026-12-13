package execution

import (
	"fmt"
	"testing"
	"time"

	"example.com/cloud-code-sandbox/server/internal/model"
)

func TestPostgresParallelClaims(t *testing.T) {
	f := postgres(t)
	for i := range 4 {
		f.create(t, fmt.Sprint(i))
	}
	type result struct {
		job *model.Job
		err error
	}
	responses := make(chan result, 6)
	for i := range cap(responses) {
		go func() {
			job, err := f.Claim(f.ctx, model.ClaimRequest{RunnerID: fmt.Sprint(i), Capacity: 3})
			responses <- result{job, err}
		}()
	}
	seen := map[string]bool{}
	for range cap(responses) {
		got := <-responses
		want(t, got.err, nil)
		if got.job != nil {
			if seen[got.job.Run.ID] {
				t.Fatal("double claim")
			}
			seen[got.job.Run.ID] = true
		}
	}
	if len(seen) != 2 {
		t.Fatalf("user concurrency 2: %d claimed", len(seen))
	}
}

func TestPostgresCancelRacingClaim(t *testing.T) {
	f := postgres(t)
	run := f.create(t, "race")
	type result struct {
		job *model.Job
		err error
	}
	claimed := make(chan result, 1)
	go func() {
		j, err := f.Claim(f.ctx, model.ClaimRequest{RunnerID: "node", Capacity: 1})
		claimed <- result{j, err}
	}()
	cancelled, err := f.Cancel(f.ctx, f.owner, run.ID)
	want(t, err, nil)
	outcome := <-claimed
	want(t, outcome.err, nil)
	if !cancelled.CancelRequested || f.claim(t, "other") != nil {
		t.Fatal("cancellation was lost or the same task was claimed twice")
	}
	if outcome.job == nil {
		if cancelled.Status != "cancelled" || !cancelled.Cleaned {
			t.Fatal("queue cancellation did not finish in the transaction")
		}
		return
	}
	if cancelled.Status != "starting" || cancelled.Cleaned {
		t.Fatal("claimed run was treated as a queue cancellation")
	}
	req := model.Report{RunnerID: "node", RunID: run.ID, Token: outcome.job.Token, Action: "heartbeat"}
	ack, err := f.Report(f.ctx, req)
	want(t, err, nil)
	if !ack.CancelRequested {
		t.Fatal("node did not receive pending cancellation")
	}
}

func TestPostgresRecoveryWithoutSweep(t *testing.T) {
	f := postgres(t)
	run := f.create(t, "first")
	job := f.claim(t, "node")
	if job == nil {
		t.Fatal("claim unavailable")
	}
	_, err := f.db.Exec(f.ctx, `UPDATE runs SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1`, run.ID)
	want(t, err, nil)
	repair := f.claim(t, "node")
	if repair == nil || !repair.Recovery || repair.Token == job.Token {
		t.Fatal("missing recovery lease")
	}
	req := model.Report{RunnerID: "node", RunID: run.ID, Token: repair.Token, Action: "finish", Status: "lost", Reason: "runner_lost"}
	ack, err := f.Report(f.ctx, req)
	want(t, err, nil)
	req.Action = "cleaned"
	_, err = f.Report(f.ctx, req)
	want(t, err, nil)
	current, err := f.Get(f.ctx, f.owner, run.ID)
	want(t, err, nil)
	if current.Status != "lost" || !current.OutputIncomplete || current.LastSeq != ack.LastSeq ||
		!current.Cleaned || f.claim(t, "node") != nil {
		t.Fatalf("incorrect result after crash recovery: %+v", current)
	}
}

func TestPostgresExpiredLeaseAndRetention(t *testing.T) {
	f := postgres(t)
	f.concurrency = 1
	first := f.create(t, "first")
	second := f.create(t, "second")
	job := f.claim(t, "node")
	if job == nil || job.Run.ID != first.ID {
		t.Fatal("first claim unavailable")
	}
	old := model.Report{RunID: first.ID, RunnerID: "node", Token: job.Token, Action: "starting", SandboxID: "sandbox"}
	_, err := f.Report(f.ctx, old)
	want(t, err, nil)
	expire := func() {
		t.Helper()
		_, err := f.db.Exec(f.ctx, `UPDATE runs SET lease_until=clock_timestamp()-interval '1 minute' WHERE id=$1`, first.ID)
		want(t, err, nil)
	}
	expire()
	_, err = f.Report(f.ctx, old)
	want(t, err, model.ErrLease)
	if f.claim(t, "other") != nil {
		t.Fatal("stale node's capacity was freed prematurely")
	}
	repair := f.claim(t, "node")
	if repair == nil || !repair.Recovery || repair.Token == job.Token ||
		repair.Run.ID != first.ID || repair.Run.SandboxID != "sandbox" {
		t.Fatalf("unexpected recovery lease: %+v", repair)
	}
	_, err = f.Report(f.ctx, old)
	want(t, err, model.ErrLease)
	during := old
	during.Token = repair.Token
	_, err = f.Report(f.ctx, during)
	want(t, err, model.ErrLease)
	during.Action, during.Status = "finish", "succeeded"
	_, err = f.Report(f.ctx, during)
	want(t, err, model.ErrLease)

	// Simulate the recovery process going away before reporting any result.
	expire()
	want(t, f.Sweep(f.ctx, time.Hour), nil)
	lost, err := f.Get(f.ctx, f.owner, first.ID)
	want(t, err, nil)
	if lost.Status != "lost" || !lost.OutputIncomplete || lost.Cleaned ||
		lost.FinishedAt == nil || f.claim(t, "other") != nil {
		t.Fatalf("incorrectly reconciled lease: %+v", lost)
	}
	repair = f.claim(t, "node")
	if repair == nil || !repair.Recovery || repair.Run.Status != "lost" {
		t.Fatal("terminal orphan not discoverable")
	}
	_, err = f.Report(f.ctx, model.Report{RunID: first.ID, RunnerID: "node", Token: repair.Token, Action: "cleaned"})
	want(t, err, nil)
	if next := f.claim(t, "other"); next == nil || next.Recovery || next.Run.ID != second.ID {
		t.Fatal("expected a new run after cleanup; no automatic replay")
	}

	_, err = f.db.Exec(f.ctx, `UPDATE runs SET finished_at=clock_timestamp()-interval '1 day' WHERE id=$1`, first.ID)
	want(t, err, nil)
	want(t, f.Sweep(f.ctx, time.Hour), nil)
	_, err = f.Get(f.ctx, f.owner, first.ID)
	want(t, err, model.ErrNotFound)
	_, err = f.Create(f.ctx, f.owner, f.workspace, "first", f.req)
	want(t, err, model.ErrKey)
	_, err = f.Retry(f.ctx, f.owner, first.ID, "retry")
	want(t, err, model.ErrNotFound)
	var events int
	want(t, f.db.QueryRow(f.ctx, `SELECT count(*) FROM run_events WHERE run_id=$1`, first.ID).Scan(&events), nil)
	if events != 0 || f.create(t, "third").Snapshot.Files["helper.py"] != "v=1" {
		t.Fatal("retention leaked events or removed saved source")
	}
}

func TestPostgresRunnerReasons(t *testing.T) {
	f := postgres(t)
	for _, tc := range []struct {
		status, reason string
		truncated      bool
	}{
		{"failed", "preparation_failed", false},
		{"failed", "output_limit", true},
		{"timed_out", "timeout", false},
		{"cancelled", "cancelled", false},
	} {
		run := f.create(t, tc.reason)
		job := f.claim(t, "node")
		if job == nil || job.Run.ID != run.ID {
			t.Fatal("claim unavailable")
		}
		r := model.Report{RunnerID: "node", RunID: run.ID, Token: job.Token, SandboxID: "sandbox"}
		if tc.reason != "preparation_failed" {
			for _, action := range []string{"starting", "running"} {
				r.Action = action
				_, err := f.Report(f.ctx, r)
				want(t, err, nil)
			}
		}
		r.Action, r.Status, r.Reason = "finish", tc.status, tc.reason
		if tc.status == "cancelled" {
			_, err := f.Report(f.ctx, r)
			want(t, err, model.ErrConflict)
			_, err = f.Cancel(f.ctx, f.owner, run.ID)
			want(t, err, nil)
		}
		_, err := f.Report(f.ctx, r)
		want(t, err, nil)
		r.Action = "cleaned"
		_, err = f.Report(f.ctx, r)
		want(t, err, nil)
		got, err := f.Get(f.ctx, f.owner, run.ID)
		want(t, err, nil)
		if got.Status != tc.status || got.Reason != tc.reason || got.Truncated != tc.truncated || !got.Cleaned {
			t.Fatalf("bad terminal metadata: %+v", got)
		}
	}
}
