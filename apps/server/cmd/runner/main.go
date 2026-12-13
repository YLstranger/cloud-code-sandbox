package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"example.com/cloud-code-sandbox/server/internal/runner"
	"example.com/cloud-code-sandbox/server/internal/runtime"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	p := runtime.New()
	if len(os.Args) > 1 {
		deadline, stop := context.WithTimeout(ctx, 45*time.Second)
		defer stop()
		var err error
		switch os.Args[1] {
		case "check":
			err = p.Check(deadline)
		case "reap":
			err = runner.Reap(deadline, p)
		default:
			log.Fatal("usage: runner [check|reap]")
		}
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println("runner", os.Args[1], "ok")
		return
	}
	capacity := 2
	if raw := os.Getenv("RUNNER_CAPACITY"); raw != "" {
		capacity, _ = strconv.Atoi(raw)
	}
	c, err := runner.NewClient(os.Getenv("API_URL"), os.Getenv("RUNNER_TOKEN"), os.Getenv("RUNNER_ID"), capacity)
	if err != nil {
		log.Fatal(err)
	}
	if err = runner.Serve(ctx, p, c, capacity); err != nil {
		log.Fatal(err)
	}
}
