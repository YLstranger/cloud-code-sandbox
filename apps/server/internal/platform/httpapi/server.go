// Package httpapi adapts public and runner HTTP requests to domain operations.
package httpapi

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"example.com/cloud-code-sandbox/server/internal/catalog"
	"example.com/cloud-code-sandbox/server/internal/execution"
	"example.com/cloud-code-sandbox/server/internal/identity"
	"example.com/cloud-code-sandbox/server/internal/model"
	"example.com/cloud-code-sandbox/server/internal/workspace"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Config struct{ Origin, RunnerID, RunnerToken string }
type server struct {
	auth *identity.Service
	work workspace.Service
	runs *execution.Service
	cfg  Config
}

func New(pool *pgxpool.Pool, cfg Config) http.Handler {
	s := server{identity.New(pool, strings.HasPrefix(cfg.Origin, "https://")), workspace.Service{DB: pool}, execution.New(pool), cfg}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	mux.HandleFunc("GET /health/ready", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM runs WHERE false").Scan(new(int)); err != nil {
			http.Error(w, "database unavailable or not migrated", 503)
			return
		}
		w.WriteHeader(204)
	})
	web := gin.New()
	web.Use(gin.Recovery())
	_ = web.SetTrustedProxies(nil)
	web.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Header("X-Content-Type-Options", "nosniff")
		if c.Request.Method != "GET" && (c.GetHeader("Origin") == "" || c.GetHeader("Origin") != cfg.Origin || c.GetHeader("X-Sandbox-Request") != "1") {
			reject(c, 403, "csrf", "请求来源无效，请从本站重试")
		}
	})
	web.POST("/api/login", func(c *gin.Context) {
		var in model.Login
		if decode(c, &in) {
			reply(c)(s.auth.Login(c.Request.Context(), c.ClientIP(), in))
		}
	})
	a := web.Group("/api", func(c *gin.Context) {
		ctx := c.Request.Context()
		id := s.auth.GetString(ctx, "id")
		if id == "" {
			reject(c, 401, "unauthorized", "请先登录")
			return
		}
		c.Set("owner", id)
		if v := c.Param("id"); v != "" && uuid.Validate(v) != nil {
			failure(c, model.ErrNotFound)
		}
	})
	a.GET("/me", func(c *gin.Context) {
		c.JSON(200, model.User{ID: owner(c), Username: s.auth.GetString(c.Request.Context(), "username")})
	})
	a.POST("/logout", func(c *gin.Context) { noContent(c, s.auth.Destroy(c.Request.Context())) })
	a.GET("/templates", func(c *gin.Context) {
		c.JSON(200, []model.Template{catalog.Template("python"), catalog.Template("node")})
	})
	a.GET("/workspaces", func(c *gin.Context) { reply(c)(s.work.List(c.Request.Context(), owner(c))) })
	a.POST("/workspaces", func(c *gin.Context) {
		var in model.NewWorkspace
		if decode(c, &in) {
			reply(c)(s.work.Create(c.Request.Context(), owner(c), in))
		}
	})
	a.GET("/workspaces/:id", func(c *gin.Context) { reply(c)(s.work.Get(c.Request.Context(), owner(c), c.Param("id"))) })
	a.PUT("/workspaces/:id", func(c *gin.Context) {
		var in model.SaveWorkspace
		if decode(c, &in) {
			reply(c)(s.work.Save(c.Request.Context(), owner(c), c.Param("id"), in))
		}
	})
	a.DELETE("/workspaces/:id", func(c *gin.Context) { noContent(c, s.work.Delete(c.Request.Context(), owner(c), c.Param("id"))) })
	a.GET("/workspaces/:id/runs", func(c *gin.Context) { reply(c)(s.runs.List(c.Request.Context(), owner(c), c.Param("id"))) })
	a.POST("/workspaces/:id/runs", func(c *gin.Context) {
		var in model.Submit
		if decode(c, &in) {
			reply(c)(s.runs.Create(c.Request.Context(), owner(c), c.Param("id"), c.GetHeader("Idempotency-Key"), in))
		}
	})
	a.GET("/runs/:id", func(c *gin.Context) { reply(c)(s.runs.Get(c.Request.Context(), owner(c), c.Param("id"))) })
	a.POST("/runs/:id/retry", func(c *gin.Context) {
		reply(c)(s.runs.Retry(c.Request.Context(), owner(c), c.Param("id"), c.GetHeader("Idempotency-Key")))
	})
	a.POST("/runs/:id/cancel", func(c *gin.Context) { reply(c)(s.runs.Cancel(c.Request.Context(), owner(c), c.Param("id"))) })
	a.GET("/runs/:id/events", s.stream)
	mux.Handle("/api/", s.auth.LoadAndSave(web))

	internal := gin.New()
	internal.Use(gin.Recovery(), func(c *gin.Context) {
		if len(cfg.RunnerToken) < 32 || subtle.ConstantTimeCompare([]byte(c.GetHeader("Authorization")), []byte("Bearer "+cfg.RunnerToken)) != 1 {
			reject(c, 401, "runner_auth", "节点认证失败")
		}
	})
	internal.POST("/internal/claim", func(c *gin.Context) {
		var in model.ClaimRequest
		if !decode(c, &in) || !s.node(c, in.RunnerID) {
			return
		}
		job, err := s.runs.Claim(c.Request.Context(), in)
		if job == nil {
			noContent(c, err)
			return
		}
		reply(c)(job, err)
	})
	internal.POST("/internal/report", func(c *gin.Context) {
		var in model.Report
		if !decode(c, &in) || !s.node(c, in.RunnerID) {
			return
		}
		if uuid.Validate(in.RunID) != nil {
			failure(c, model.ErrInvalid)
			return
		}
		reply(c)(s.runs.Report(c.Request.Context(), in))
	})
	mux.Handle("/internal/", internal)
	return mux
}
func (s server) node(c *gin.Context, id string) bool {
	if id == "" || id != s.cfg.RunnerID {
		reject(c, 403, "wrong_node", "节点标识错误")
		return false
	}
	return true
}
func owner(c *gin.Context) string { return c.GetString("owner") }
func decode(c *gin.Context, dst any) bool {
	b, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20))
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err != nil || !utf8.Valid(b) || dec.Decode(dst) != nil || dec.Decode(new(any)) != io.EOF {
		failure(c, model.ErrInvalid)
		return false
	}
	return true
}
func noContent(c *gin.Context, err error) {
	if err != nil {
		failure(c, err)
		return
	}
	c.Status(204)
}
func reply(c *gin.Context) func(any, error) {
	return func(v any, err error) {
		if err != nil {
			failure(c, err)
			return
		}
		c.JSON(200, v)
	}
}
func reject(c *gin.Context, status int, code, msg string) {
	c.AbortWithStatusJSON(status, model.Error{Code: code, Message: msg})
}
func failure(c *gin.Context, err error) {
	switch {
	case errors.Is(err, model.ErrInvalid):
		reject(c, 400, "invalid_input", "请检查名称、文件路径、入口和数据大小")
	case errors.Is(err, model.ErrNotFound):
		reject(c, 404, "not_found", "记录不存在或已过期")
	case errors.Is(err, model.ErrActive):
		reject(c, 409, "active_runs", "工作区仍有待执行或运行中的任务，请先取消或等待完成")
	case errors.Is(err, model.ErrConflict):
		reject(c, 409, "conflict", "版本冲突，请保留本地修改并重新加载")
	case errors.Is(err, model.ErrLease):
		reject(c, 409, "lease", "租约无效或已过期")
	case errors.Is(err, model.ErrKey):
		reject(c, 409, "idempotency_conflict", "请求标识已用于其他内容或记录已过期")
	case errors.Is(err, model.ErrQuota):
		reject(c, 429, "quota_exceeded", "已达到运行配额，请稍后重试")
	case errors.Is(err, identity.ErrCredentials):
		reject(c, 401, "credentials", "用户名或密码错误")
	case errors.Is(err, identity.ErrRate):
		reject(c, 429, "rate_limit", "登录过于频繁，请一分钟后重试")
	default:
		log.Printf("%s: %T", c.FullPath(), err)
		reject(c, 503, "unavailable", "服务暂时不可用，请稍后重试")
	}
}

// Read only committed events. Bound each connection so reauthentication and
// proxy disconnects never interfere with the lifecycle of an execution.
func (s server) stream(c *gin.Context) {
	id := c.Param("id")
	after, err := strconv.ParseInt(c.DefaultQuery("after", "0"), 10, 64)
	if v := c.GetHeader("Last-Event-ID"); v != "" {
		after, err = strconv.ParseInt(v, 10, 64)
	}
	if err != nil || after < 0 {
		failure(c, model.ErrInvalid)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 45*time.Second)
	defer cancel()
	tick := time.NewTicker(350 * time.Millisecond)
	defer tick.Stop()
	for {
		events, complete, err := s.runs.EventPage(ctx, owner(c), id, after)
		if err != nil {
			if !c.Writer.Written() {
				failure(c, err)
			}
			return
		}
		if !c.Writer.Written() {
			c.Header("Content-Type", "text/event-stream")
			c.Header("X-Accel-Buffering", "no")
			c.Writer.Flush()
		}
		for _, e := range events {
			data, _ := json.Marshal(e)
			if _, err = fmt.Fprintf(c.Writer, "id: %d\ndata: %s\n\n", e.Seq, data); err != nil {
				return
			}
			after = e.Seq
		}
		c.Writer.Flush()
		if complete {
			return
		}
		if len(events) == 256 {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
