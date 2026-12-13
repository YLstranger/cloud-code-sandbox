package runtime

import (
	"context"
	"time"

	"example.com/cloud-code-sandbox/server/internal/model"
)

// SandboxProvider manipulates named, isolated instances; never retry Start after
// an ambiguous result. Inspect by run ID instead. A missing instance yields State{}.
type SandboxProvider interface {
	Check(context.Context) error
	Create(context.Context, string, model.Snapshot) (string, error)
	Start(context.Context, string, model.Snapshot) error
	Inspect(context.Context, string) (State, error)
	Logs(context.Context, string, func(string, []byte) error) error
	Stop(context.Context, string) error
	Remove(context.Context, string) error
	List(context.Context) ([]State, error)
}

type State struct {
	ID, RunID, Status                string
	OOM                              bool
	ExitCode                         int
	CreatedAt, StartedAt, FinishedAt time.Time
}
