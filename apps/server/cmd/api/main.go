package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"example.com/cloud-code-sandbox/server/internal/catalog"
	"example.com/cloud-code-sandbox/server/internal/execution"
	"example.com/cloud-code-sandbox/server/internal/identity"
	"example.com/cloud-code-sandbox/server/internal/platform/db"
	"example.com/cloud-code-sandbox/server/internal/platform/httpapi"
	"example.com/cloud-code-sandbox/server/migrations"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}
func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if os.Getenv("DATABASE_URL") == "" {
		log.Fatal("DATABASE_URL required")
	}
	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatal("invalid DATABASE_URL")
	}
	defer pool.Close()
	if len(os.Args) > 1 {
		ctx, stop := context.WithTimeout(ctx, 30*time.Second)
		defer stop()
		if err := admin(ctx, pool, os.Args[1]); err != nil {
			log.Fatal(err)
		}
		return
	}
	cfg := httpapi.Config{Origin: env("WEB_ORIGIN", "http://127.0.0.1:5173"), RunnerID: env("RUNNER_ID", "local-1"), RunnerToken: os.Getenv("RUNNER_TOKEN")}
	u, err := url.Parse(cfg.Origin)
	if err != nil || u.Host == "" || u.Scheme+"://"+u.Host != cfg.Origin || u.Scheme != "https" && (u.Scheme != "http" || (u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1")) {
		log.Fatal("WEB_ORIGIN requires HTTPS or local HTTP, without path")
	}
	if len(cfg.RunnerToken) < 32 || catalog.Template("python").Language == "" {
		log.Fatal("RUNNER_TOKEN requires >=32 bytes and sandbox limits must be valid")
	}
	days, err := strconv.Atoi(env("RETENTION_DAYS", "7"))
	if err != nil || days < 1 || days > 3650 {
		log.Fatal("RETENTION_DAYS must be between 1 and 3650")
	}
	gin.SetMode(gin.ReleaseMode)
	srv := &http.Server{Addr: env("API_ADDR", "127.0.0.1:8080"), Handler: httpapi.New(pool, cfg),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 75 * time.Second}
	go maintain(ctx, pool, time.Duration(days)*24*time.Hour)
	go func() {
		<-ctx.Done()
		stop, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		_ = srv.Shutdown(stop)
	}()
	log.Println("API listening on", srv.Addr)
	if err = srv.ListenAndServe(); err != http.ErrServerClosed {
		log.Fatal(err)
	}
}

func maintain(parent context.Context, pool *pgxpool.Pool, retention time.Duration) {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		ctx, cancel := context.WithTimeout(parent, 8*time.Second)
		if err := execution.New(pool).Sweep(ctx, retention); err != nil {
			log.Printf("queue maintenance failed: %T", err)
		}
		_ = db.New(pool).PruneAttempts(ctx)
		_, _ = pool.Exec(ctx, "DELETE FROM sessions WHERE expiry < now()")
		cancel()
		select {
		case <-parent.Done():
			return
		case <-tick.C:
		}
	}
}

func admin(ctx context.Context, pool *pgxpool.Pool, cmd string) error {
	switch cmd {
	case "migrate":
		sqlDB := stdlib.OpenDBFromPool(pool)
		defer sqlDB.Close()
		goose.SetBaseFS(migrations.Files)
		if err := goose.SetDialect("postgres"); err != nil {
			return err
		}
		return goose.UpContext(ctx, sqlDB, ".")
	case "init-users":
		var credentials []string
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			for i, name := range []string{"alice", "bob"} {
				key := fmt.Sprintf("INITIAL_PASSWORD_%d", i+1)
				pass, err := identity.Create(ctx, db.New(tx), name, os.Getenv(key))
				if err != nil {
					return err
				}
				if os.Getenv(key) == "" {
					credentials = append(credentials, name+" "+pass)
				}
			}
			return nil
		})
		if err == nil {
			for _, pair := range credentials {
				fmt.Println(pair)
			}
		}
		return err
	default:
		return fmt.Errorf("usage: api [migrate|init-users]")
	}
}
