package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"example.com/cloud-code-sandbox/server/internal/model"
	"github.com/google/uuid"
)

// These bodies are exclusively sent through the real Docker/runsc provider.
// Even on the opt-in test node, each pressure case is finite and has an
// independent per-job deadline and bounded cleanup.
func TestRunsc(t *testing.T) {
	if os.Getenv("SANDBOX_ISOLATION_TEST") != "1" {
		t.Skip("requires a dedicated Linux node; set SANDBOX_ISOLATION_TEST=1 there")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Second)
	defer cancel()
	d := New()
	if err := d.Check(ctx); err != nil {
		t.Fatal(err)
	}

	launch := func(t *testing.T, s model.Snapshot) (context.Context, string, string) {
		t.Helper()
		job, stop := context.WithTimeout(ctx, 20*time.Second)
		run := uuid.NewString()
		t.Cleanup(func() {
			stop()
			cleanup, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			st, err := d.Inspect(cleanup, run)
			if err != nil {
				t.Error(err)
				return
			}
			if st.ID == "" {
				return
			}
			if err := d.Stop(cleanup, st.ID); err != nil {
				t.Error(err)
			}
			if err := d.Remove(cleanup, st.ID); err != nil {
				t.Error(err)
			}
			if st, err = d.Inspect(cleanup, run); err != nil || st.ID != "" {
				t.Errorf("leaked sandbox %s: %v", run, err)
			}
		})
		id, err := d.Create(job, run, s)
		if err != nil {
			t.Fatal(err)
		}
		if err = d.Start(job, id, s); err != nil {
			t.Fatal(err)
		}
		return job, run, id
	}
	execute := func(t *testing.T, s model.Snapshot) (State, string, string) {
		t.Helper()
		job, run, id := launch(t, s)
		var out, diagnostics strings.Builder
		err := d.Logs(job, id, func(stream string, b []byte) error {
			if out.Len()+diagnostics.Len()+len(b) > s.Template.Limits.OutputBytes {
				return errors.New("unexpected output overflow")
			}
			if stream == "stdout" {
				out.Write(b)
			} else {
				diagnostics.Write(b)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		st, err := d.Inspect(job, run)
		if err != nil || st.Status != "exited" {
			t.Fatalf("exit not observed %+v %v", st, err)
		}
		if err := d.Start(job, id, s); err == nil {
			t.Fatal("restarted completed sandbox")
		}
		return st, out.String(), diagnostics.String()
	}
	py := func(code string) model.Snapshot {
		s := sample()
		s.Files[s.Entry] = code
		return s
	}
	expect := func(t *testing.T, code string) {
		t.Helper()
		st, _, diag := execute(t, py(code))
		if st.ExitCode != 0 {
			t.Fatalf("%+v: %s", st, diag)
		}
	}
	for _, s := range []model.Snapshot{
		{Template: Template("python"), Entry: "main.py", Files: map[string]string{
			"lib/util.py": "tag='✓'",
			"main.py":     "import sys\nfrom lib.util import tag\nprint(tag+sys.stdin.read())\nprint('diagnostic',file=sys.stderr)\nsys.exit(7)",
		}},
		{Template: Template("node"), Entry: "main.js", Files: map[string]string{
			"lib/util.js": "module.exports='✓'",
			"main.js":     "console.log(require('./lib/util')+require('node:fs').readFileSync(0,'utf8'));console.error('diagnostic');process.exitCode=7",
		}},
	} {
		s.Stdin = "你好\nEOF"
		t.Run(s.Template.Language, func(t *testing.T) {
			st, out, diag := execute(t, s)
			if st.ExitCode != 7 || out != "✓你好\nEOF\n" || diag != "diagnostic\n" {
				t.Fatalf("%+v %q %q", st, out, diag)
			}
			s.Files[s.Entry] = map[string]string{"python": "raise RuntimeError('boom')", "node": "throw Error('boom')"}[s.Template.Language]
			st, _, diag = execute(t, s)
			if st.ExitCode == 0 || !strings.Contains(diag, "boom") {
				t.Fatalf("%+v %q", st, diag)
			}
		})
	}
	t.Run("network-rootfs-and-other-job", func(t *testing.T) {
		peer, run, id := launch(t, py(`
import socket,time,subprocess,sys
open('/tmp/private','w').write('peer')
s=socket.socket()
s.bind(('127.0.0.1',24001))
s.listen()
p=subprocess.Popen([sys.executable,'-c','import time;time.sleep(20)'])
print('listening',flush=True)
time.sleep(20)`))
		ready := errors.New("peer ready")
		if err := d.Logs(peer, id, func(_ string, p []byte) error {
			if strings.Contains(string(p), "listening") {
				return ready
			}
			return fmt.Errorf("unexpected peer output %q", p)
		}); !errors.Is(err, ready) {
			t.Fatal(err)
		}
		expect(t, `
import os,socket
assert os.geteuid()==65532
assert os.statvfs('/').f_flag & os.ST_RDONLY
assert not os.path.exists('/var/run/docker.sock')
assert not os.path.exists('/tmp/private')
assert not any(key in os.environ for key in ('RUNNER_TOKEN','DATABASE_URL','SESSION_SECRET'))
assert all(name=='lo' for _,name in socket.if_nameindex())
for host,port in [('192.0.2.1',443),('169.254.169.254',80),('127.0.0.1',8080),('127.0.0.1',5432),('127.0.0.1',24001)]:
    try:
        socket.create_connection((host,port),timeout=.3)
    except OSError:
        continue
    raise AssertionError('network reachable')
`)
		// A fresh client has no in-memory handles from the original provider.
		recovered := New()
		states, err := recovered.List(peer)
		if err != nil || !slices.ContainsFunc(states, func(st State) bool { return st.ID == id && st.RunID == run && st.Status == "running" }) {
			t.Fatalf("peer was not alive throughout test: %v", err)
		}
		if err := recovered.Stop(peer, id); err != nil {
			t.Fatal(err)
		}
		st, err := recovered.Inspect(peer, run)
		if err != nil || st.Status != "exited" || st.ExitCode == 0 {
			t.Fatalf("stop not confirmed: %+v %v", st, err)
		}
		if err := recovered.Remove(peer, id); err != nil {
			t.Fatal(err)
		}
	})
	l := Template("python").Limits
	t.Run("write-limit", func(t *testing.T) {
		expect(t, fmt.Sprintf(`
import errno
try:
    with open('/tmp/limit','wb',buffering=0) as f:
        for _ in range(%d):
            f.write(b'x'*(1024*1024))
except OSError as exc:
    assert exc.errno==errno.ENOSPC
else:
    raise AssertionError('tmpfs quota missing')
`, l.DiskMiB+2))
	})
	t.Run("cpu", func(t *testing.T) {
		expect(t, `
import os,time
start=time.monotonic()
pids=[]
for _ in range(3):
    child=os.fork()
    if child==0:
        while time.monotonic()-start<1.8:
            pass
        os._exit(0)
    pids.append(child)
for pid in pids:
    assert os.waitpid(pid,0)[1]==0
r=os.times()
usage=(r.children_user+r.children_system)/(time.monotonic()-start)
assert 0.05 < usage < 1.45, usage
`)
	})
	t.Run("memory-and-swap", func(t *testing.T) {
		st, _, diag := execute(t, py(fmt.Sprintf("chunks=[bytearray(1024*1024) for _ in range(%d)]", l.MemoryMiB+32)))
		if st.ExitCode == 0 || !st.OOM {
			t.Fatalf("no OOM recorded: %+v %q", st, diag)
		}
	})
	t.Run("pids", func(t *testing.T) {
		expect(t, fmt.Sprintf(`
import errno,os,signal,time
pids=[]
try:
    for _ in range(%d):
        pid=os.fork()
        if pid==0:
            time.sleep(5)
            os._exit(0)
        pids.append(pid)
except OSError as exc:
    assert exc.errno==errno.EAGAIN and pids
else:
    raise AssertionError('process quota missing')
finally:
    for pid in pids:
        os.kill(pid,signal.SIGKILL)
        os.waitpid(pid,0)
`, l.Pids))
	})
	t.Run("threads", func(t *testing.T) {
		expect(t, fmt.Sprintf(`
import threading
done=threading.Event()
threads=[]
try:
    for _ in range(%d):
        t=threading.Thread(target=done.wait,args=(5,))
        t.start()
        threads.append(t)
except RuntimeError:
    assert threads
else:
    raise AssertionError('thread quota missing')
finally:
    done.set()
`, l.Pids))
	})
	t.Run("combined-output", func(t *testing.T) {
		job, _, id := launch(t, py("import sys,time\nfor i in range(300): print('x'*4095,file=[sys.stdout,sys.stderr][i%2])\ntime.sleep(5)"))
		n := 0
		limit := errors.New("output limit")
		err := d.Logs(job, id, func(_ string, b []byte) error {
			n += len(b)
			if n > l.OutputBytes {
				return limit
			}
			return nil
		})
		if !errors.Is(err, limit) {
			t.Fatalf("expected output overflow %d %v", n, err)
		}
		if err := d.Stop(job, id); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("independent-timeout", func(t *testing.T) {
		st, _, _ := execute(t, py("import time;time.sleep(30)"))
		elapsed := st.FinishedAt.Sub(st.StartedAt)
		if st.ExitCode == 0 || elapsed < time.Duration(l.Seconds)*time.Second || elapsed > time.Duration(l.Seconds+5)*time.Second {
			t.Fatalf("watchdog failed: %+v %v", st, elapsed)
		}
	})
	t.Run("missing-image", func(t *testing.T) {
		err := d.(*engine).call(ctx, "GET", "/images/sha256:"+strings.Repeat("0", 64)+"/json", nil, nil)
		if !errors.Is(err, errMissing) {
			t.Fatalf("missing image not rejected: %v", err)
		}
	})
}
