package runtime

import (
	"context"
	"errors"
	"fmt"
	"path"
	"runtime"
	"strings"
	"time"

	"example.com/cloud-code-sandbox/server/internal/model"
	"github.com/google/uuid"
)

type runtimeConfig struct{ Path, RuntimeType string }

type capabilities struct {
	OSType                                                       string
	Runtimes                                                     map[string]runtimeConfig
	MemoryLimit, SwapLimit, CpuCfsQuota, CpuCfsPeriod, PidsLimit bool
}

func (c capabilities) validate() error {
	r, ok := c.Runtimes["runsc"]
	if !ok || c.OSType != "linux" || (path.Base(r.Path) != "runsc" && r.RuntimeType != "io.containerd.runsc.v1") {
		return errors.New("Linux Docker with registered runsc required")
	}
	if !c.MemoryLimit || !c.SwapLimit || !c.CpuCfsQuota || !c.CpuCfsPeriod || !c.PidsLimit {
		return errors.New("Docker cannot enforce memory, swap, CPU or PID limits")
	}
	return nil
}

// Check runs fixed probes via the very same API and images as production.
// An image lookup must succeed locally: the runner has no pull/build path.
func (d *engine) Check(ctx context.Context) error {
	if runtime.GOOS != "linux" {
		return errors.New("sandbox execution requires Linux with Docker and gVisor/runsc")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var info capabilities
	if err := d.call(ctx, "GET", "/info", nil, &info); err != nil {
		return err
	}
	if err := info.validate(); err != nil {
		return err
	}
	for _, s := range []model.Snapshot{
		{Template: Template("python"), Files: map[string]string{"main.py": "import sys; print(sys.stdin.read(), sys.version.split()[0])"}, Entry: "main.py", Stdin: "probe"},
		{Template: Template("node"), Files: map[string]string{"main.js": "console.log(require('node:fs').readFileSync(0, 'utf8'), process.versions.node)"}, Entry: "main.js", Stdin: "probe"},
	} {
		if err := Validate(s); err != nil {
			return err
		}
		if err := d.call(ctx, "GET", "/images/"+s.Template.Image+"/json", nil, nil); err != nil {
			return fmt.Errorf("required image %s: %w", s.Template.Image, err)
		}
		if err := d.probe(ctx, s); err != nil {
			return fmt.Errorf("runsc %s: %w", s.Template.Language, err)
		}
	}
	return nil
}

func (d *engine) probe(ctx context.Context, s model.Snapshot) (err error) {
	run := uuid.NewString()
	defer func() {
		// Reconcile even ambiguous create/start results. Probes own only their
		// generated run ID. Startup must fail if cleanup cannot be confirmed.
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		st, lookupErr := d.Inspect(cleanup, run)
		err = errors.Join(err, lookupErr)
		if st.ID != "" {
			err = errors.Join(err, d.Stop(cleanup, st.ID), d.Remove(cleanup, st.ID))
		}
	}()
	id, err := d.Create(ctx, run, s)
	if err != nil {
		return err
	}
	if err := d.Start(ctx, id, s); err != nil {
		return err
	}
	var got strings.Builder
	if err := d.Logs(ctx, id, func(stream string, b []byte) error {
		if stream != "stdout" || got.Len()+len(b) > 128 {
			return errors.New("unexpected runtime probe output")
		}
		_, _ = got.Write(b)
		return nil
	}); err != nil {
		return err
	}
	state, err := d.Inspect(ctx, run)
	if err != nil {
		return err
	}
	if state.Status != "exited" || state.ExitCode != 0 || got.String() != "probe "+s.Template.Version+"\n" {
		return errors.New("image version, bootstrap, isolation or stdio probe failed")
	}
	return nil
}
