package runtime

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"example.com/cloud-code-sandbox/server/internal/model"
)

func sample() model.Snapshot {
	return model.Snapshot{Template: Template("python"), Entry: "main.py", Files: map[string]string{"main.py": "print('hello')"}, Stdin: "input"}
}

func TestRejectForgedPolicy(t *testing.T) {
	for _, mutate := range []func(*model.Snapshot){
		func(s *model.Snapshot) { s.Template.Network = "host" },
		func(s *model.Snapshot) { s.Template.Image = "local:latest" },
		func(s *model.Snapshot) { s.Template.Limits.Seconds++ },
		func(s *model.Snapshot) { s.Stdin = strings.Repeat("x", 65537) },
		func(s *model.Snapshot) { s.Files["../bad.py"] = "print(1)" },
		func(s *model.Snapshot) { s.Entry = "/bin/sh" },
	} {
		s := sample()
		mutate(&s)
		if Validate(s) == nil {
			t.Fatal("accepted untrusted policy")
		}
	}
}

func TestEngineRequirements(t *testing.T) {
	c := capabilities{"linux", map[string]runtimeConfig{"runsc": {Path: "/usr/local/bin/runsc"}}, true, true, true, true, true}
	if err := c.validate(); err != nil {
		t.Fatal(err)
	}
	c.SwapLimit = false
	if c.validate() == nil {
		t.Fatal("accepted unbounded swap")
	}
	c.SwapLimit = true
	c.Runtimes = map[string]runtimeConfig{"runsc": {Path: "/usr/bin/runc"}}
	if c.validate() == nil {
		t.Fatal("accepted a renamed runc")
	}
	c.Runtimes = map[string]runtimeConfig{"runc": {Path: "runc"}}
	if c.validate() == nil {
		t.Fatal("accepted unisolated runtime")
	}
}

func TestEngineConfig(t *testing.T) {
	for _, lang := range []string{"python", "node"} {
		tmpl := Template(lang)
		raw, err := json.Marshal(config(testRun, tmpl))
		if err != nil {
			t.Fatal(err)
		}
		var c container
		if err := json.Unmarshal(raw, &c.Config); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &c); err != nil {
			t.Fatal(err)
		}
		if err := c.checkPolicy(tmpl); err != nil {
			t.Fatal(err)
		}
		c.HostConfig.Binds = []string{"/:/host"}
		if c.checkPolicy(tmpl) == nil {
			t.Fatal("host mount accepted")
		}
	}
}

func record(stream byte, s string) []byte {
	h := []byte{stream, 0, 0, 0}
	return append(binary.BigEndian.AppendUint32(h, uint32(len(s))), s...)
}

func TestFramingAndGaps(t *testing.T) {
	var buf bytes.Buffer
	buf.Write(record(1, "sta"))
	buf.Write(record(1, "rt\nA"))
	buf.Write(record(2, "\x00B"))
	var got string
	if err := drain(&buf, "start", func(stream string, p []byte) error { got += stream + string(p); return nil }); err != nil {
		t.Fatal(err)
	}
	if got != "stdoutAstderr\x00B" {
		t.Fatal(got)
	}
	for _, bad := range [][]byte{
		nil, record(1, "incomplete"), record(2, "start\n"),
		append(record(1, "start\n"), 0), append(record(1, "start\n"), record(2, "error")[:8]...),
		append(record(1, "start\n"), record(3, "daemon error")...),
		append(record(1, "start\n"), []byte{1, 0, 0, 0, 255, 255, 255, 255}...),
	} {
		if err := drain(bytes.NewReader(bad), "start", func(string, []byte) error { return nil }); err == nil {
			t.Fatalf("accepted incomplete stream %q", bad)
		}
	}
}

const testRun = "f42c8ef0-cc21-4a0f-85cc-65407ee95bef"

var testID = strings.Repeat("a", 64)

type redirectEngine struct{ target *url.URL }

func (tr redirectEngine) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.URL.Host = tr.target.Host
	return http.DefaultTransport.RoundTrip(r)
}

// The protocol fixture never invokes an interpreter or Docker. It exercises
// HTTP/1.1 upgrade, one-shot start, replay and ID-checked cleanup.
func testEngine(t *testing.T, handler http.HandlerFunc) *engine {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	addr, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return &engine{client: &http.Client{Transport: redirectEngine{addr}}}
}

func TestRefuseUnownedContainer(t *testing.T) {
	d := testEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unsafe operation: %s", r.Method)
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"Id": testID, "Name": "/" + prefix + testRun})
	})
	if !errors.Is(d.Stop(t.Context(), testID), errIdentity) || !errors.Is(d.Remove(t.Context(), testID), errIdentity) {
		t.Fatal("unlabeled container accepted")
	}
	if !errors.Is(d.Remove(t.Context(), "../bad"), errIdentity) {
		t.Fatal("invalid ID accepted")
	}
}

func TestProtocol(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, uncertain := range []bool{false, true} {
		t.Run(fmt.Sprintf("uncertain=%t", uncertain), func(t *testing.T) {
			s := sample()
			cfg := config(testRun, s.Template)
			marker := cfg["Labels"].(map[string]string)[markerKey]
			var started, streams atomic.Int32
			attachDone := make(chan struct{})
			d := testEngine(t, func(w http.ResponseWriter, r *http.Request) {
				path := strings.TrimPrefix(r.URL.Path, "/v1.47/containers/"+testID)
				switch path {
				case "/json":
					status := "created"
					if started.Load() > 0 {
						status = "exited"
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"ID": testID, "Name": "/" + prefix + testRun,
						"Config": cfg, "HostConfig": cfg["HostConfig"], "State": map[string]string{"Status": status}})
				case "/attach":
					defer close(attachDone)
					conn, rw, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					defer conn.Close()
					_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
					_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
					var input struct {
						Marker, Entry, Stdin string
						Files                map[string]string
					}
					err = json.NewDecoder(rw.Reader).Decode(&input)
					if uncertain {
						return
					}
					if err != nil || input.Marker != marker || input.Entry != s.Entry || input.Stdin != s.Stdin || input.Files[s.Entry] != s.Files[s.Entry] {
						t.Errorf("bad input frame: %v", err)
						return
					}
					_, _ = conn.Write(record(1, marker+"\n"))
					action, err := rw.Reader.ReadString('\n')
					if action == "\n" {
						action, err = rw.Reader.ReadString('\n')
					}
					if err != nil || action != "run\n" {
						t.Errorf("missing release signal: %q %v", action, err)
					}
				case "/start":
					started.Add(1)
					if uncertain {
						w.WriteHeader(500)
					} else {
						w.WriteHeader(204)
					}
				case "/logs":
					_, _ = w.Write(record(1, marker+"\n"))
					if streams.Add(1) == 1 {
						// The bootstrap is waiting for our release signal. The
						// readiness reader must close a live HTTP stream.
						w.(http.Flusher).Flush()
						select {
						case <-r.Context().Done():
						case <-ctx.Done():
						}
						return
					}
					_, _ = w.Write(record(2, "error"))
				default:
					t.Errorf("unexpected operation: %s", r.URL)
					w.WriteHeader(400)
				}
			})
			err := d.Start(ctx, testID, s)
			if (err != nil) != uncertain {
				t.Fatalf("start: %v", err)
			}
			select {
			case <-attachDone:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if d.Start(ctx, testID, s) == nil || started.Load() != 1 {
				t.Fatal("duplicate start")
			}
			if uncertain {
				return
			}
			var got string
			err = d.Logs(ctx, testID, func(stream string, p []byte) error { got += stream + string(p); return nil })
			if err != nil || got != "stderrerror" {
				t.Fatalf("replay: %q %v", got, err)
			}
		})
	}
}
