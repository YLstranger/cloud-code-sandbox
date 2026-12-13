package httpapi_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"example.com/cloud-code-sandbox/server/internal/identity"
	"example.com/cloud-code-sandbox/server/internal/model"
	"example.com/cloud-code-sandbox/server/internal/platform/db"
	"example.com/cloud-code-sandbox/server/internal/platform/httpapi"
	"example.com/cloud-code-sandbox/server/internal/runner"
	"example.com/cloud-code-sandbox/server/migrations"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func database(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to run real HTTP/PostgreSQL checks")
	}
	ctx := t.Context()
	cfg, err := pgxpool.ParseConfig(dsn)
	must(t, err)
	root, err := pgxpool.NewWithConfig(ctx, cfg.Copy())
	must(t, err)
	t.Cleanup(root.Close)
	schema := fmt.Sprintf("http_test_%x", rand.Text()[:12])
	_, err = root.Exec(ctx, "CREATE SCHEMA "+schema)
	must(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_, err := root.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
		if err != nil {
			t.Error(err)
		}
	})
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	must(t, err)
	t.Cleanup(pool.Close)
	d := stdlib.OpenDBFromPool(pool)
	defer d.Close()
	provider, err := goose.NewProvider(goose.DialectPostgres, d, migrations.Files)
	must(t, err)
	_, err = provider.Up(ctx)
	must(t, err)
	return pool
}

type browser struct {
	t   *testing.T
	url string
	h   *http.Client
}

func (b browser) call(method, path, body, key string, expected int) string {
	b.t.Helper()
	r, err := http.NewRequestWithContext(b.t.Context(), method, b.url+path, strings.NewReader(body))
	must(b.t, err)
	r.Header.Set("Origin", "http://127.0.0.1:5173")
	if key != "omit" {
		r.Header.Set("X-Sandbox-Request", "1")
	}
	if method == "POST" {
		r.Header.Set("Idempotency-Key", key)
	} else if key != "" {
		r.Header.Set("Last-Event-ID", key)
	}
	res, err := b.h.Do(r)
	must(b.t, err)
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	must(b.t, err)
	if res.StatusCode != expected {
		b.t.Fatalf("%s %s: HTTP %d, expected %d: %s", method, path, res.StatusCode, expected, data)
	}
	return string(data)
}

// Internal reports are explicit protocol fixtures. No interpreter runs here.
func TestPostgresBrowserAndNodeProtocol(t *testing.T) {
	gin.SetMode(gin.TestMode)
	pool := database(t)
	ctx := t.Context()
	cfg := httpapi.Config{Origin: "http://127.0.0.1:5173", RunnerID: "unit-node", RunnerToken: rand.Text() + rand.Text()}
	start := func() *httptest.Server {
		s := httptest.NewServer(httpapi.New(pool, cfg))
		t.Cleanup(s.Close)
		return s
	}
	srv := start()
	login := func(name string) browser {
		jar, err := cookiejar.New(nil)
		must(t, err)
		b := browser{t, srv.URL, &http.Client{Jar: jar, Timeout: 5 * time.Second}}
		pass, err := identity.Create(ctx, db.New(pool), name, "")
		must(t, err)
		payload := fmt.Sprintf(`{"username":%q,"password":%q}`, name, pass)
		b.call("POST", "/api/login", payload, "omit", 403)
		b.call("POST", "/api/login", payload, "", 200)
		b.call("GET", "/api/me", "", "", 200)
		return b
	}
	a, b := login("alice"), login("bob")
	a.call("GET", "/health/ready", "", "", 204)
	a.call("POST", "/internal/claim", "{}", "", 401)
	a.call("POST", "/api/workspaces", `{"name":"app","language":"python","owner_id":"client"}`, "", 400)
	var w model.Workspace
	must(t, json.Unmarshal([]byte(a.call("POST", "/api/workspaces", `{"name":"测试","language":"python"}`, "", 200)), &w))
	path := "/api/workspaces/" + w.ID
	b.call("GET", path, "", "", 404)
	b.call("DELETE", path, "", "", 404)
	save := `{"revision":1,"name":"two","entry":"main.py","files":{"main.py":"import lib","lib.py":"print(1)"}}`
	b.call("PUT", path, save, "", 404)
	a.call("PUT", path, strings.Replace(save, "lib.py", "../lib.py", 1), "", 400)
	a.call("PUT", path, save, "", 200)
	a.call("PUT", path, save, "", 409)
	submit := `{"entry":"main.py","revision":2,"stdin":"你好"}`
	var run model.Run
	must(t, json.Unmarshal([]byte(a.call("POST", path+"/runs", submit, "submit", 200)), &run))
	route := "/api/runs/" + run.ID
	b.call("POST", path+"/runs", submit, "other", 404)
	b.call("GET", path+"/runs", "", "", 404)
	b.call("GET", route, "", "", 404)
	b.call("GET", route+"/events", "", "", 404)
	b.call("POST", route+"/cancel", "", "", 404)
	b.call("POST", route+"/retry", "", "retry", 404)
	a.call("DELETE", path, "", "", 409)
	a.call("POST", path+"/runs", strings.Replace(submit, "你好", "xx", 1), "submit", 409)
	if !strings.Contains(a.call("POST", path+"/runs", submit, "submit", 200), run.ID) {
		t.Fatal("duplicate submit")
	}
	node := func() *runner.Client {
		c, err := runner.NewClient(srv.URL, cfg.RunnerToken, cfg.RunnerID, 2)
		must(t, err)
		return c
	}
	j, err := node().Claim(ctx)
	must(t, err)
	if j == nil || j.Run.ID != run.ID || j.Recovery {
		t.Fatal("unexpected claim")
	}
	report := func(r model.Report) model.Ack {
		r.Token, r.RunID = j.Token, run.ID
		ack, err := node().Report(ctx, r)
		must(t, err)
		return ack
	}
	report(model.Report{Action: "starting", SandboxID: "protocol-fixture"})
	report(model.Report{Action: "running"})
	first := model.Report{Action: "output", Chunk: 1, Stream: "stdout", Data: "fixture1"}
	cursor := report(first).LastSeq
	srv.Close()
	srv = start()
	a.url = srv.URL
	a.call("GET", "/api/me", "", "", 200)
	again, err := node().Claim(ctx)
	must(t, err)
	if again != nil {
		t.Fatal("re-executed after API restart")
	}
	if report(first).LastSeq != cursor {
		t.Fatal("duplicate event")
	}
	report(model.Report{Action: "output", Chunk: 2, Stream: "stderr", Data: "fixture2"})
	rc := 5
	last := report(model.Report{Action: "finish", Status: "failed", Reason: "nonzero_exit", ExitCode: &rc})
	report(model.Report{Action: "cleaned"})
	events := a.call("GET", route+"/events?after=0", "", fmt.Sprint(cursor), 200)
	if strings.Contains(events, "fixture1") || strings.Count(events, "fixture2") != 1 || !strings.Contains(events, fmt.Sprintf("id: %d\n", last.LastSeq)) {
		t.Fatalf("bad cursor replay %q", events)
	}
	a.call("POST", "/api/logout", "", "", 204)
	a.call("GET", route, "", "", 401)
	// The two successful logins above count towards the per-IP budget.
	for i := range 11 {
		expected := 401
		if i == 10 {
			expected = 429
		}
		a.call("POST", "/api/login", `{"username":"nobody","password":"invalid"}`, "", expected)
	}
}

func TestUnavailableDatabase(t *testing.T) {
	gin.SetMode(gin.TestMode)
	p, err := pgxpool.New(t.Context(), "postgres://localhost:1/unavailable?connect_timeout=1")
	must(t, err)
	defer p.Close()
	srv := httpapi.New(p, httpapi.Config{})
	for route, status := range map[string]int{"/health/live": 204, "/health/ready": 503} {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest("GET", route, nil))
		if w.Code != status {
			t.Fatalf("%s returned %d", route, w.Code)
		}
	}
}
