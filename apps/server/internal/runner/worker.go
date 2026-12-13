package runner

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"example.com/cloud-code-sandbox/server/internal/model"
	"example.com/cloud-code-sandbox/server/internal/runtime"
)

var (
	errCancel       = errors.New("cancelled")
	errTimeout      = errors.New("timeout")
	errDisconnected = errors.New("control unavailable")
)

type job struct {
	provider runtime.SandboxProvider
	control  Control
	model.Job
}

func Serve(ctx context.Context, p runtime.SandboxProvider, c Control, slots int) error {
	if err := p.Check(ctx); err != nil {
		return fmt.Errorf("runner failed capability check: %w", err)
	}
	var workers sync.WaitGroup
	defer workers.Wait()
	for range slots {
		workers.Go(func() {
			for ctx.Err() == nil {
				claim, err := c.Claim(ctx)
				if err == nil && claim != nil {
					if err = (job{p, c, *claim}).execute(ctx); err != nil {
						log.Printf("run %s: %v", claim.Run.ID, err)
					}
					continue
				}
				delay := 600 * time.Millisecond
				if err != nil {
					log.Printf("claim: %v", err)
					delay = 3 * time.Second
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(delay):
				}
			}
		})
	}
	<-ctx.Done()
	return nil
}

func (j job) report(ctx context.Context, r model.Report) (model.Ack, error) {
	r.Token, r.RunID = j.Token, j.Run.ID
	return j.control.Report(ctx, r)
}

func (j job) monitor(ctx context.Context, halt context.CancelCauseFunc) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		ack, err := j.report(ctx, model.Report{Action: "heartbeat"})
		if err != nil {
			halt(errDisconnected)
			return
		}
		if ack.CancelRequested {
			halt(errCancel)
			return
		}
	}
}

func (j job) execute(parent context.Context) error {
	// Stop and inspect even if the process is shutting down or the API vanished.
	ctx, closeJob := context.WithTimeout(context.Background(), 50*time.Second)
	defer closeJob()
	if j.Recovery {
		return j.recover(ctx)
	}
	life, halt := context.WithCancelCause(parent)
	defer halt(nil)
	go j.monitor(life, halt)
	prep, endPrep := context.WithTimeout(life, 12*time.Second)
	defer endPrep()
	s := j.Run.Snapshot
	if s == nil || runtime.Validate(*s) != nil {
		return j.abort(ctx, model.Report{Status: "failed", Reason: "invalid_template"})
	}
	id, err := j.provider.Create(prep, j.Run.ID, *s)
	if err == nil {
		var ack model.Ack
		ack, err = j.report(prep, model.Report{Action: "starting", SandboxID: id})
		if ack.CancelRequested {
			halt(errCancel)
		}
		if err == nil && prep.Err() == nil {
			err = j.provider.Start(prep, id, *s)
		} else if err == nil {
			err = prep.Err()
		}
	}
	if err != nil {
		log.Printf("run %s preparation: %v", j.Run.ID, err)
		result := model.Report{Status: "failed", Reason: "preparation_failed", OutputIncomplete: true}
		if errors.Is(context.Cause(life), errCancel) {
			result.Status, result.Reason = "cancelled", "cancelled"
		}
		return j.abort(ctx, result)
	}
	start := time.Now().UTC()
	timer := time.AfterFunc(time.Duration(s.Template.Limits.Seconds)*time.Second, func() { halt(errTimeout) })
	defer timer.Stop()
	ack, err := j.report(ctx, model.Report{Action: "running", StartedAt: &start})
	if err != nil {
		halt(errDisconnected)
	}
	if ack.CancelRequested {
		halt(errCancel)
	}

	logCtx, endLog := context.WithCancel(ctx)
	defer endLog()
	done := make(chan error, 1)
	go func() { done <- j.collect(logCtx, id, s.Template.Limits.OutputBytes, halt) }()
	var readErr error
	var signaled, drained bool
	select {
	case readErr = <-done:
		drained = true
	case <-life.Done():
	}
	cause := context.Cause(life)
	state, err := j.provider.Inspect(ctx, j.Run.ID)
	if err != nil || state.ID != id {
		_ = j.provider.Stop(ctx, id)
		return fmt.Errorf("cannot confirm sandbox identity or state: %v", err)
	}
	if state.Status != "exited" && state.Status != "dead" {
		if err = j.provider.Stop(ctx, id); err != nil {
			return err
		}
		signaled = true
		state, err = j.provider.Inspect(ctx, j.Run.ID)
		if err != nil || state.ID != id || state.Status != "exited" && state.Status != "dead" {
			return errors.New("stop not confirmed")
		}
	}
	if !drained {
		select {
		case readErr = <-done:
		case <-time.After(6 * time.Second):
			endLog()
			readErr = context.DeadlineExceeded
		}
	}
	result := model.Report{Status: "succeeded", ExitCode: &state.ExitCode}
	if !state.FinishedAt.IsZero() {
		result.FinishedAt = &state.FinishedAt
	}
	switch {
	case errors.Is(cause, errOutput) || errors.Is(readErr, errOutput):
		result.Status, result.Reason, result.Truncated = "failed", "output_limit", true
	case state.OOM:
		result.Status, result.Reason = "failed", "memory_limit"
	case signaled && errors.Is(cause, errCancel) && state.ExitCode == 137:
		result.Status, result.Reason = "cancelled", "cancelled"
	case signaled && errors.Is(cause, errTimeout) && state.ExitCode == 137:
		result.Status, result.Reason = "timed_out", "timeout"
	case signaled && (errors.Is(cause, errDisconnected) || parent.Err() != nil):
		result.Status, result.Reason, result.OutputIncomplete = "lost", "runner_lost", true
	case readErr != nil:
		result.Status, result.Reason = "failed", "log_error"
	case state.ExitCode != 0:
		result.Status, result.Reason = "failed", "nonzero_exit"
	}
	if readErr != nil && !errors.Is(readErr, errOutput) {
		result.OutputIncomplete = true
	}
	halt(nil)
	return j.finish(ctx, state.ID, result)
}

func (j job) stop(ctx context.Context) (runtime.State, error) {
	st, err := j.provider.Inspect(ctx, j.Run.ID)
	if err != nil || st.ID == "" {
		return st, err
	}
	if j.Run.SandboxID != "" && st.ID != j.Run.SandboxID {
		return st, errors.New("sandbox changed")
	}
	return st, j.provider.Stop(ctx, st.ID)
}

func (j job) recover(ctx context.Context) error {
	st, err := j.stop(ctx)
	if err != nil {
		return err
	}
	if j.Run.FinishedAt != nil {
		return j.clean(ctx, st.ID)
	}
	return j.finish(ctx, st.ID, model.Report{Status: "lost", Reason: "runner_lost", OutputIncomplete: true})
}

func (j job) abort(ctx context.Context, r model.Report) error {
	st, err := j.stop(ctx)
	if err != nil {
		return err
	}
	if st.ID != "" && !st.StartedAt.IsZero() {
		r.OutputIncomplete = true
	}
	return j.finish(ctx, st.ID, r)
}

func (j job) finish(ctx context.Context, id string, r model.Report) error {
	r.Action = "finish"
	_, err := j.report(ctx, r)
	if err != nil {
		// Never send a cleanup acknowledgement on an uncertain terminal result.
		// A future recovery lease can confirm absence without re-executing.
		if id != "" {
			err = errors.Join(err, j.provider.Remove(ctx, id))
		}
		return err
	}
	return j.clean(ctx, id)
}
func (j job) clean(ctx context.Context, id string) error {
	if id != "" {
		if err := j.provider.Remove(ctx, id); err != nil {
			return err
		}
	}
	st, err := j.provider.Inspect(ctx, j.Run.ID)
	if err != nil {
		return err
	}
	if st.ID != "" {
		return errors.New("removal not confirmed")
	}
	_, err = j.report(ctx, model.Report{Action: "cleaned"})
	return err
}

// Reap is run by a separate timer, even while the control plane is down.
// The 90s threshold exceeds the maximum preparation, execution and drain time.
func Reap(ctx context.Context, p runtime.SandboxProvider) error {
	list, err := p.List(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, st := range list {
		if st.CreatedAt.IsZero() || time.Since(st.CreatedAt) < 90*time.Second {
			continue
		}
		if err := p.Stop(ctx, st.ID); err != nil {
			failures = append(failures, err)
			continue
		}
		if err := p.Remove(ctx, st.ID); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
