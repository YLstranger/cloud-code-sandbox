package runner

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"example.com/cloud-code-sandbox/server/internal/model"
	"example.com/cloud-code-sandbox/server/internal/runtime"
)

// Test-only fixture for lifecycle transitions, never used to run code.
type fixture struct {
	runtime.SandboxProvider
	Control
	sync.Mutex
	st            runtime.State
	mode          string
	starts, stops int
	result        model.Report
	bytes         int
	cleaned       bool
	stopped       chan struct{}
}

func (f *fixture) Create(context.Context, string, model.Snapshot) (string, error) {
	f.st = runtime.State{ID: "sandbox", Status: "created"}
	return f.st.ID, nil
}
func (f *fixture) Start(context.Context, string, model.Snapshot) error {
	f.starts++
	f.st.Status = "running"
	if f.mode == "uncertain" {
		return errors.New("start response unavailable")
	}
	return nil
}
func (f *fixture) Inspect(context.Context, string) (runtime.State, error) { return f.st, nil }
func (f *fixture) Stop(context.Context, string) error {
	f.stops++
	f.st.Status = "exited"
	f.st.ExitCode = 137
	close(f.stopped)
	return nil
}
func (f *fixture) Logs(ctx context.Context, _ string, emit func(string, []byte) error) error {
	switch f.mode {
	case "output":
		return emit("stderr", []byte(strings.Repeat("a", 1025)))
	case "cancel", "timeout":
		select {
		case <-f.stopped:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	case "log_error":
		return errors.New("missing frames")
	}
	f.st.Status = "exited"
	f.st.OOM = f.mode == "oom"
	if f.mode == "nonzero" || f.st.OOM {
		f.st.ExitCode = 1
	}
	return emit("stdout", []byte("abc"))
}
func (f *fixture) Remove(context.Context, string) error {
	if f.mode == "failure" {
		return errors.New("unconfirmed removal")
	}
	f.st = runtime.State{}
	return nil
}
func (f *fixture) Report(_ context.Context, r model.Report) (model.Ack, error) {
	f.Lock()
	defer f.Unlock()
	switch r.Action {
	case "finish":
		f.result = r
	case "cleaned":
		f.cleaned = true
	case "output":
		f.bytes += len(r.Data)
	}
	return model.Ack{CancelRequested: f.mode == "cancel" && r.Action == "running"}, nil
}

func TestLifecycleProtocol(t *testing.T) {
	t.Setenv("SANDBOX_OUTPUT_BYTES", "1024")
	t.Setenv("SANDBOX_SECONDS", "1")
	for _, tc := range []struct{ mode, status, reason string }{
		{"ok", "succeeded", ""}, {"failure", "succeeded", ""}, {"nonzero", "failed", "nonzero_exit"},
		{"oom", "failed", "memory_limit"}, {"output", "failed", "output_limit"}, {"cancel", "cancelled", "cancelled"},
		{"log_error", "failed", "log_error"}, {"timeout", "timed_out", "timeout"},
		{"uncertain", "failed", "preparation_failed"}, {"recovery", "lost", "runner_lost"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			f := &fixture{mode: tc.mode, stopped: make(chan struct{})}
			s := &model.Snapshot{Template: runtime.Template("python"), Entry: "x.py", Files: map[string]string{"x.py": ""}}
			j := job{f, f, model.Job{Run: model.Run{ID: "fixture", Snapshot: s}, Recovery: tc.mode == "recovery"}}
			if j.Recovery {
				f.st = runtime.State{Status: "running", ID: "sandbox"}
			}
			err := j.execute(t.Context())
			if (err != nil) != (tc.mode == "failure") || f.cleaned != (err == nil) {
				t.Fatalf("cleanup %v, %v", f.cleaned, err)
			}
			if f.result.Status != tc.status || f.result.Reason != tc.reason {
				t.Fatalf("result %+v", f.result)
			}
			if j.Recovery && f.starts != 0 || !j.Recovery && f.starts != 1 {
				t.Fatal("unexpected start count")
			}
			switch tc.mode {
			case "cancel", "timeout", "recovery", "output", "uncertain":
				if f.stops != 1 {
					t.Fatal("stop not requested")
				}
			}
			if tc.mode == "output" && (f.bytes != 1024 || !f.result.Truncated) {
				t.Fatal("output cap")
			}
			if tc.mode == "log_error" && !f.result.OutputIncomplete {
				t.Fatal("lost output hidden")
			}
		})
	}
}

func TestSplitUTF8(t *testing.T) {
	var got string
	d := decoder{7, map[string][]byte{}, func(_ string, s string) error { got += s; return nil }}
	for _, b := range []byte("你好\xff") {
		if err := d.push("stdout", []byte{b}); err != nil {
			t.Fatal(err)
		}
	}
	if got != "你好?" || !errors.Is(d.push("stderr", []byte{0}), errOutput) {
		t.Fatal(got)
	}
}

func TestRejectUntrustedEndpoint(t *testing.T) {
	for _, ep := range []string{"http://example.com", "http://127.0.0.1@host", "https://host/path", "https://host#token"} {
		if _, err := NewClient(ep, strings.Repeat("x", 32), "node", 2); err == nil {
			t.Fatal(ep)
		}
	}
}
func (f *fixture) List(context.Context) ([]runtime.State, error) {
	return []runtime.State{{CreatedAt: time.Now(), ID: "fresh"}, {CreatedAt: time.Now().Add(-2 * time.Minute), ID: "expired"}}, nil
}
func TestOrphanThreshold(t *testing.T) {
	f := &fixture{stopped: make(chan struct{})}
	if err := Reap(t.Context(), f); err != nil || f.stops != 1 {
		t.Fatal(err)
	}
}
