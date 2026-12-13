package httpapi_test

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	goruntime "runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"example.com/cloud-code-sandbox/server/internal/identity"
	"example.com/cloud-code-sandbox/server/internal/model"
	"example.com/cloud-code-sandbox/server/internal/platform/db"
	"example.com/cloud-code-sandbox/server/internal/platform/httpapi"
	"example.com/cloud-code-sandbox/server/internal/runner"
	"example.com/cloud-code-sandbox/server/internal/runtime"
	"github.com/gin-gonic/gin"
)

// TestLiveRunsc sends all programs through HTTP, the PostgreSQL queue and the
// production Runner. It requires a dedicated, preconfigured Linux execution node.
func TestLiveRunsc(t *testing.T) {
	if os.Getenv("SANDBOX_LIVE_TEST") != "1" {
		t.Skip("set SANDBOX_LIVE_TEST=1 only on a controlled Linux runsc test node")
	}
	if goruntime.GOOS != "linux" {
		t.Fatal("live checks require Linux with Docker and runsc")
	}
	if os.Getenv("TEST_DATABASE_URL") == "" {
		t.Fatal("live runsc checks require a dedicated TEST_DATABASE_URL")
	}
	gin.SetMode(gin.TestMode)
	pool := database(t)
	cfg := httpapi.Config{Origin: "http://127.0.0.1:5173", RunnerID: "live-" + rand.Text(), RunnerToken: rand.Text() + rand.Text()}
	api := httptest.NewServer(httpapi.New(pool, cfg))
	t.Cleanup(api.Close)
	node, err := runner.NewClient(api.URL, cfg.RunnerToken, cfg.RunnerID, 1)
	must(t, err)
	provider := runtime.New()
	ctx, stop := context.WithTimeout(t.Context(), 175*time.Second)
	done := make(chan struct{})
	var serveErr error
	go func() {
		defer close(done)
		serveErr = runner.Serve(ctx, provider, node, 1)
	}()

	var ids []string
	t.Cleanup(func() {
		stop()
		select {
		case <-done:
			if serveErr != nil {
				t.Errorf("Runner: %v", serveErr)
			}
		case <-time.After(20 * time.Second):
			t.Error("Runner did not stop")
		}
		// On test failure only reconcile IDs created by this test. Never prune
		// a machine's other jobs, even on an explicitly designated test host.
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for _, id := range ids {
			st, err := provider.Inspect(cleanup, id)
			if err != nil {
				t.Error(err)
				continue
			}
			if st.ID != "" {
				t.Errorf("leaked sandbox for run %s", id)
				if err := provider.Stop(cleanup, st.ID); err != nil {
					t.Error(err)
				}
				if err := provider.Remove(cleanup, st.ID); err != nil {
					t.Error(err)
				}
			}
		}
	})

	jar, err := cookiejar.New(nil)
	must(t, err)
	b := browser{t, api.URL, &http.Client{Jar: jar, Timeout: 8 * time.Second}}
	password, err := identity.Create(ctx, db.New(pool), "live_user", "")
	must(t, err)
	body := func(v any) string {
		payload, err := json.Marshal(v)
		must(t, err)
		return string(payload)
	}
	b.call("POST", "/api/login", body(model.Login{Username: "live_user", Password: password}), "", 200)
	request := func(method, path string, payload any, dst any) {
		t.Helper()
		must(t, ctx.Err())
		data := ""
		if payload != nil {
			data = body(payload)
		}
		result := b.call(method, path, data, "", 200)
		must(t, json.Unmarshal([]byte(result), dst))
	}

	const stdin = "你好\n第二行"
	for _, lang := range []string{"python", "node"} {
		var w model.Workspace
		request("POST", "/api/workspaces", model.NewWorkspace{Name: "Live " + lang, Language: lang}, &w)
		path := "/api/workspaces/" + w.ID
		limit := runtime.Template(lang).Limits.OutputBytes
		var helper, source, exception, sleep, overflow, child string
		if lang == "python" {
			helper = "lib/tag.py"
			source = "import sys\nfrom lib.tag import tag\nprint(tag+sys.stdin.read())\nprint('diagnostic',file=sys.stderr)"
			exception = "raise RuntimeError('live-exception')"
			sleep = "import time; time.sleep(25)"
			overflow = fmt.Sprintf("import sys,time\nfor i in range(%d): print('x'*2047,file=(sys.stdout,sys.stderr)[i%%2])\ntime.sleep(25)", limit/2048+3)
			child = "import subprocess,sys,time\nsubprocess.Popen([sys.executable,'-c',\"import time; print('ready',flush=True); time.sleep(25)\"])\ntime.sleep(25)"
		} else {
			helper = "lib/tag.js"
			source = "console.log(require('./lib/tag')+require('node:fs').readFileSync(0,'utf8'));console.error('diagnostic')"
			exception = "throw new Error('live-exception')"
			sleep = "setTimeout(()=>{},25000)"
			overflow = fmt.Sprintf("for(let i=0;i<%d;i++)(i%%2?console.error:console.log)('x'.repeat(2047));setTimeout(()=>{},25000)", limit/2048+3)
			child = "require('node:child_process').spawn(process.execPath,['-e',\"console.log('ready');setTimeout(()=>{},25000)\"],{stdio:'inherit'});setTimeout(()=>{},25000)"
		}
		for _, tc := range []struct{ name, code, status, reason string }{
			{"multi-file", source, "succeeded", ""},
			{"exception", exception, "failed", "nonzero_exit"},
			{"timeout", sleep, "timed_out", "timeout"},
			{"output", overflow, "failed", "output_limit"},
			{"cancel", child, "cancelled", "cancelled"},
		} {
			t.Logf("%s/%s", lang, tc.name)
			files := map[string]string{w.Entry: tc.code, helper: map[string]string{"python": "tag='✓'", "node": "module.exports='✓'"}[lang]}
			request("PUT", path, model.SaveWorkspace{Name: w.Name, Entry: w.Entry, Files: files, Revision: w.Revision}, &w)
			var submitted model.Run
			payload := body(model.Submit{Entry: w.Entry, Revision: w.Revision, Stdin: stdin})
			must(t, json.Unmarshal([]byte(b.call("POST", path+"/runs", payload, rand.Text(), 200)), &submitted))
			ids = append(ids, submitted.ID)
			route := "/api/runs/" + submitted.ID
			var cursor int64
			if tc.name == "cancel" {
				// Observe real-time output before cancelling a running child process.
				cursor = waitForReady(t, ctx, b, route)
				state, err := provider.Inspect(ctx, submitted.ID)
				must(t, err)
				if state.Status != "running" {
					t.Fatalf("expected live sandbox, got %+v", state)
				}
				var pending model.Run
				request("POST", route+"/cancel", nil, &pending)
				if !pending.CancelRequested {
					t.Fatal("cancel intent missing")
				}
			}
			var r model.Run
			for {
				request("GET", route, nil, &r)
				if r.FinishedAt != nil && r.Cleaned {
					break
				}
				select {
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-done:
					t.Fatalf("Runner stopped before completing %s: %v", r.ID, serveErr)
				case <-time.After(125 * time.Millisecond):
				}
			}
			if r.Status != tc.status || r.Reason != tc.reason || r.StartedAt == nil || r.SandboxID == "" ||
				r.ExitCode == nil || r.OutputIncomplete || r.Truncated != (tc.name == "output") {
				t.Fatalf("%s/%s: unexpected outcome %+v", lang, tc.name, r)
			}
			state, err := provider.Inspect(ctx, r.ID)
			must(t, err)
			if state.ID != "" {
				t.Fatalf("reported cleaned but %s exists", state.ID)
			}
			out, diag := readLiveEvents(t, b, route, r, cursor)
			switch tc.name {
			case "multi-file":
				if *r.ExitCode != 0 || out != "✓"+stdin+"\n" || diag != "diagnostic\n" {
					t.Fatalf("exit %d stdout %q stderr %q", *r.ExitCode, out, diag)
				}
			case "exception":
				if *r.ExitCode != 1 || !strings.Contains(diag, "live-exception") {
					t.Fatalf("unexpected exception: %d %q", *r.ExitCode, diag)
				}
			case "output":
				if len(out)+len(diag) != limit {
					t.Fatalf("expected exactly %d bytes, got %d", limit, len(out)+len(diag))
				}
			case "timeout":
				elapsed := r.FinishedAt.Sub(*r.StartedAt)
				budget := time.Duration(runtime.Template(lang).Limits.Seconds) * time.Second
				if *r.ExitCode == 0 || elapsed < budget-250*time.Millisecond || elapsed > budget+4*time.Second {
					t.Fatalf("unexpected timeout result after %s (budget %s), exit %d", elapsed, budget, *r.ExitCode)
				}
			case "cancel":
				if *r.ExitCode == 0 || out != "" || !r.CancelRequested {
					t.Fatalf("stop not confirmed: %d %q", *r.ExitCode, out)
				}
			}
		}
	}
}

func waitForReady(t *testing.T, ctx context.Context, b browser, route string) int64 {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, "GET", b.url+route+"/events", nil)
	must(t, err)
	client := &http.Client{Jar: b.h.Jar, Timeout: 20 * time.Second}
	res, err := client.Do(req)
	must(t, err)
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("SSE HTTP %d", res.StatusCode)
	}
	scanner := bufio.NewScanner(res.Body)
	var output strings.Builder
	for scanner.Scan() {
		data, ok := strings.CutPrefix(scanner.Text(), "data: ")
		if !ok {
			continue
		}
		var e model.RunEvent
		must(t, json.Unmarshal([]byte(data), &e))
		if e.Type == "stdout" {
			output.WriteString(e.Data)
		}
		if output.String() == "ready\n" && e.Seq > 0 {
			return e.Seq
		}
	}
	must(t, scanner.Err())
	t.Fatal("no child-started marker")
	return 0
}

func readLiveEvents(t *testing.T, b browser, route string, r model.Run, seq int64) (string, string) {
	t.Helper()
	feed := b.call("GET", route+"/events", "", strconv.FormatInt(seq, 10), 200)
	var out, diag strings.Builder
	var final string
	for _, block := range strings.Split(strings.TrimSpace(feed), "\n\n") {
		id, payload, ok := strings.Cut(block, "\ndata: ")
		if !ok {
			t.Fatalf("invalid SSE frame at %d", seq+1)
		}
		var e model.RunEvent
		must(t, json.Unmarshal([]byte(payload), &e))
		seq++
		if id != fmt.Sprintf("id: %d", seq) || e.Seq != seq {
			t.Fatalf("unexpected SSE id %q / %d", id, e.Seq)
		}
		switch e.Type {
		case "stdout":
			out.WriteString(e.Data)
		case "stderr":
			diag.WriteString(e.Data)
		case "status":
			final = e.Data
		default:
			t.Fatalf("unexpected event type %s", e.Type)
		}
	}
	if seq != r.LastSeq || final != r.Status {
		t.Fatalf("SSE ended at %d/%s, expected %d/%s", seq, final, r.LastSeq, r.Status)
	}
	return out.String(), diag.String()
}
