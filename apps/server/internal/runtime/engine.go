package runtime

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"time"

	"example.com/cloud-code-sandbox/server/internal/model"
)

const (
	daemonURL = "http://docker/v1.47"
	managed   = "io.cloud-code-sandbox.managed"
	runKey    = "io.cloud-code-sandbox.run-id"
	markerKey = "io.cloud-code-sandbox.start-marker"
	prefix    = "ccs-run-"
	socket    = "/var/run/docker.sock"
)

var (
	//go:embed bootstrap/python.py
	pythonBoot string
	//go:embed bootstrap/node.js
	nodeBoot string

	runPattern  = regexp.MustCompile("^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$")
	idPattern   = regexp.MustCompile("^[0-9a-f]{64}$")
	errMissing  = errors.New("Docker resource not found")
	errIdentity = errors.New("unverified sandbox identity")
)

type engine struct{ client *http.Client }

// New uses the local trusted socket only. HTTP_PROXY, DOCKER_HOST and user
// parameters cannot redirect Engine API requests.
func New() SandboxProvider {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", socket)
		},
		ResponseHeaderTimeout: 6 * time.Second,
		IdleConnTimeout:       30 * time.Second,
	}
	return &engine{client: &http.Client{
		Transport:     transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (d *engine) request(ctx context.Context, method, path string, value any, upgrade bool) (io.ReadCloser, error) {
	var body io.Reader
	if value != nil {
		data, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, daemonURL+path, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if upgrade {
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "tcp")
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Docker API: %w", err)
	}
	if upgrade && resp.StatusCode == http.StatusSwitchingProtocols ||
		!upgrade && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp.Body, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return nil, errMissing
	}
	var problem struct{ Message string }
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&problem)
	return nil, fmt.Errorf("Docker API %s %s: %s %s", method, path, resp.Status, problem.Message)
}

func (d *engine) call(ctx context.Context, method, path string, value, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	body, err := d.request(ctx, method, path, value, false)
	if err != nil {
		return err
	}
	defer body.Close()
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(body, 8<<20)).Decode(out)
}

func tmpfs(sizeMiB int) string {
	return fmt.Sprintf("rw,noexec,nosuid,nodev,size=%dm,mode=1777,nr_inodes=2048", sizeMiB)
}

func config(run string, t model.Template) map[string]any {
	l := t.Limits
	cmd := []string{"/usr/local/bin/python3", "-I", "-S", "-c", pythonBoot}
	if t.Language == "node" {
		cmd = []string{"/usr/local/bin/node", "-e", nodeBoot}
	}
	return map[string]any{
		"Image": t.Image, "User": "65532:65532", "WorkingDir": "/tmp",
		"Entrypoint": []string{"/usr/bin/timeout", "--foreground", "--signal=KILL", strconv.Itoa(l.Seconds + 2)},
		"Cmd":        cmd, "OpenStdin": true, "StdinOnce": true, "Tty": false, "NetworkDisabled": true,
		"Labels": map[string]string{managed: "v1", runKey: run, markerKey: rand.Text()},
		"HostConfig": map[string]any{
			"Runtime": "runsc", "NetworkMode": "none", "IpcMode": "none", "PidMode": "",
			"ReadonlyRootfs": true, "Privileged": false,
			"CapDrop": []string{"ALL"}, "SecurityOpt": []string{"no-new-privileges"},
			"Memory": int64(l.MemoryMiB) << 20, "MemorySwap": int64(l.MemoryMiB) << 20,
			"NanoCpus": int64(l.CPUs) * 1_000_000_000, "PidsLimit": l.Pids,
			"Tmpfs": map[string]string{"/tmp": tmpfs(l.DiskMiB)},
			"Ulimits": []map[string]any{
				{"Name": "nofile", "Soft": 256, "Hard": 256},
				{"Name": "nproc", "Soft": l.Pids, "Hard": l.Pids},
				{"Name": "core", "Soft": 0, "Hard": 0},
			},
			"RestartPolicy": map[string]string{"Name": "no"},
			// Binary records preserve arbitrary bytes across stdout/stderr frames.
			"LogConfig": map[string]any{"Type": "local", "Config": map[string]string{"max-size": "8m", "max-file": "2", "compress": "false"}},
		},
	}
}

func (d *engine) Create(ctx context.Context, run string, s model.Snapshot) (string, error) {
	if !runPattern.MatchString(run) {
		return "", errIdentity
	}
	if err := Validate(s); err != nil {
		return "", err
	}
	existing, err := d.Inspect(ctx, run)
	if err != nil {
		return "", err
	}
	if existing.ID != "" {
		return "", errors.New("existing sandbox must be reconciled, never started again")
	}
	var result struct {
		ID       string
		Warnings []string
	}
	err = d.call(ctx, "POST", "/containers/create?name="+prefix+run, config(run, s.Template), &result)
	if err != nil {
		return "", err
	}
	if !idPattern.MatchString(result.ID) {
		return "", errIdentity
	}
	if len(result.Warnings) > 0 {
		// A daemon may silently ignore an unavailable cgroup. Fail closed.
		return result.ID, fmt.Errorf("Docker rejected sandbox policy: %v", result.Warnings)
	}
	return result.ID, nil
}

type container struct {
	ID, Name string
	Created  time.Time
	State    struct {
		Status                string
		OOMKilled             bool
		ExitCode              int
		StartedAt, FinishedAt time.Time
	}
	Config struct {
		Labels      map[string]string
		User, Image string
	}
	HostConfig struct {
		Runtime, NetworkMode, IpcMode, PidMode string
		ReadonlyRootfs, Privileged             bool
		Memory, MemorySwap, NanoCpus           int64
		PidsLimit                              int
		CapDrop, CapAdd, SecurityOpt, Binds    []string
		Tmpfs                                  map[string]string
		Devices, Mounts                        []json.RawMessage
	}
}

func (c container) state() State {
	return State{ID: c.ID, RunID: c.Config.Labels[runKey], Status: c.State.Status,
		OOM: c.State.OOMKilled, ExitCode: c.State.ExitCode, CreatedAt: c.Created,
		StartedAt: c.State.StartedAt, FinishedAt: c.State.FinishedAt}
}

func (c container) checkPolicy(t model.Template) error {
	h := c.HostConfig
	l := t.Limits
	if c.Config.Image != t.Image || c.Config.User != "65532:65532" || h.Runtime != "runsc" ||
		h.NetworkMode != "none" || (h.PidMode != "" && h.PidMode != "private") || h.IpcMode != "none" || h.Privileged || !h.ReadonlyRootfs ||
		h.Memory != int64(l.MemoryMiB)<<20 || h.MemorySwap != h.Memory || h.NanoCpus != int64(l.CPUs)*1_000_000_000 ||
		h.PidsLimit != l.Pids || !slices.Contains(h.CapDrop, "ALL") || len(h.CapAdd)+len(h.Binds)+len(h.Devices)+len(h.Mounts) != 0 ||
		!slices.Contains(h.SecurityOpt, "no-new-privileges") || len(h.Tmpfs) != 1 || h.Tmpfs["/tmp"] != tmpfs(l.DiskMiB) {
		return errors.New("Docker did not preserve the sandbox policy")
	}
	return nil
}

func (d *engine) lookup(ctx context.Context, id string) (container, error) {
	byID := idPattern.MatchString(id)
	if !byID && (len(id) <= len(prefix) || id[:len(prefix)] != prefix || !runPattern.MatchString(id[len(prefix):])) {
		return container{}, errIdentity
	}
	var c container
	if err := d.call(ctx, "GET", "/containers/"+id+"/json", nil, &c); err != nil {
		return container{}, err
	}
	labels := c.Config.Labels
	if !idPattern.MatchString(c.ID) || (byID && id != c.ID) || (!byID && "/"+id != c.Name) ||
		labels[managed] != "v1" || !runPattern.MatchString(labels[runKey]) || c.Name != "/"+prefix+labels[runKey] {
		return container{}, errIdentity
	}
	return c, nil
}

func (d *engine) Inspect(ctx context.Context, run string) (State, error) {
	if !runPattern.MatchString(run) {
		return State{}, errIdentity
	}
	c, err := d.lookup(ctx, prefix+run)
	if errors.Is(err, errMissing) {
		return State{}, nil
	}
	return c.state(), err
}

func (d *engine) List(ctx context.Context) ([]State, error) {
	filter, _ := json.Marshal(map[string][]string{"label": {managed + "=v1"}})
	var list []struct{ ID string }
	if err := d.call(ctx, "GET", "/containers/json?all=1&filters="+url.QueryEscape(string(filter)), nil, &list); err != nil {
		return nil, err
	}
	out := make([]State, 0, len(list))
	for _, item := range list {
		c, err := d.lookup(ctx, item.ID)
		if errors.Is(err, errMissing) || errors.Is(err, errIdentity) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, c.state())
	}
	return out, nil
}

func (d *engine) Stop(ctx context.Context, id string) error {
	c, err := d.lookup(ctx, id)
	if errors.Is(err, errMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	if inactive(c.State.Status) {
		return nil
	}
	killErr := d.call(ctx, "POST", "/containers/"+c.ID+"/kill?signal=KILL", nil, nil)
	_, err = d.waitStopped(ctx, c.ID, 3*time.Second)
	if errors.Is(err, errMissing) || err == nil {
		return nil
	}
	return errors.Join(killErr, err)
}

func inactive(status string) bool {
	return status == "exited" || status == "dead" || status == "created"
}

func (d *engine) waitStopped(ctx context.Context, id string, limit time.Duration) (State, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for {
		c, err := d.lookup(ctx, id)
		if err != nil {
			return State{}, err
		}
		if inactive(c.State.Status) {
			return c.state(), nil
		}
		select {
		case <-ctx.Done():
			return State{}, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// Never force-delete a running job. Name checks and full immutable IDs protect
// unrelated containers even if a name is concurrently reused.
func (d *engine) Remove(ctx context.Context, id string) error {
	c, err := d.lookup(ctx, id)
	if err == nil {
		if !inactive(c.State.Status) {
			return errors.New("sandbox still active")
		}
		err = d.call(ctx, "DELETE", "/containers/"+c.ID+"?v=1", nil, nil)
	}
	if errors.Is(err, errMissing) {
		return nil
	}
	return err
}
