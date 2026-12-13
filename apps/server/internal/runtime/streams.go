package runtime

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"example.com/cloud-code-sandbox/server/internal/model"
)

// Attach before starting. Only the fixed bootstrap is present at this point.
// Credentials, source and stdin never enter Docker argv, labels or host paths.
func (d *engine) Start(ctx context.Context, id string, s model.Snapshot) error {
	if err := Validate(s); err != nil {
		return err
	}
	c, err := d.lookup(ctx, id)
	if err != nil {
		return err
	}
	marker := c.Config.Labels[markerKey]
	if c.State.Status != "created" || !c.State.StartedAt.IsZero() || marker == "" {
		return errors.New("refusing to restart an existing sandbox")
	}
	if err := c.checkPolicy(s.Template); err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{"files": s.Files, "entry": s.Entry, "stdin": s.Stdin, "marker": marker})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	path := "/containers/" + c.ID
	pipe, err := d.request(ctx, "POST", path+"/attach?stream=1&stdin=1&stdout=1&stderr=1", nil, true)
	if err != nil {
		return err
	}
	defer pipe.Close()
	stop := context.AfterFunc(ctx, func() { _ = pipe.Close() })
	defer stop()
	input, ok := pipe.(io.Writer)
	if !ok {
		return errors.New("Docker attach did not yield a duplex stream")
	}
	if err := d.call(ctx, "POST", path+"/start", nil, nil); err != nil {
		// A failed HTTP request does not prove the process wasn't started.
		// Never resubmit /start. The caller must reconcile and stop the instance.
		state, probeErr := d.lookup(ctx, c.ID)
		return errors.Join(fmt.Errorf("start uncertain (%s): %w", state.State.Status, err), probeErr)
	}
	if _, err := input.Write(append(payload, '\n')); err != nil {
		return err
	}
	// Only release the staged program after both attach and the durable
	// Docker log stream have observed the marker. This prevents the first
	// user stderr bytes racing ahead of the marker on Docker's separate pipes.
	if _, err = readMarker(pipe, marker); err != nil {
		return err
	}
	history, err := d.request(ctx, "GET", logsURL(c.ID), nil, false)
	if err != nil {
		return err
	}
	_, err = readMarker(history, marker)
	_ = history.Close()
	if err != nil {
		return err
	}
	_, err = io.WriteString(input, "run\n")
	return err
}

// Docker's non-TTY framing is [stream,0,0,0,big-endian uint32 length] + bytes.
// Reject daemon diagnostics and incomplete frames, instead of merging them into
// a user's stderr or claiming a complete log.
func frame(r io.Reader) (string, []byte, error) {
	var h [8]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return "", nil, err
	}
	n := binary.BigEndian.Uint32(h[4:])
	if h[0] < 1 || h[0] > 2 || h[1]|h[2]|h[3] != 0 || n > 1<<20 {
		return "", nil, errors.New("invalid Docker stream frame")
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(r, data); err != nil {
		return "", nil, fmt.Errorf("truncated Docker stream: %w", err)
	}
	return [...]string{"", "stdout", "stderr"}[h[0]], data, nil
}

// A fresh random prefix allows detection of missing initial records after log
// rotation, even after the original runner process has disappeared.
func readMarker(r io.Reader, marker string) ([]byte, error) {
	want := []byte(marker + "\n")
	if marker == "" {
		return nil, errIdentity
	}
	for {
		stream, data, err := frame(r)
		if err != nil {
			return nil, fmt.Errorf("missing sandbox bootstrap output: %w", err)
		}
		n := min(len(data), len(want))
		if stream != "stdout" || !bytes.Equal(want[:n], data[:n]) {
			return nil, errors.New("bootstrap failed or Docker log prefix unavailable")
		}
		want = want[n:]
		if len(want) == 0 {
			return data[n:], nil
		}
	}
}

func drain(r io.Reader, marker string, emit func(string, []byte) error) error {
	data, err := readMarker(r, marker)
	if err != nil {
		return err
	}
	stream := "stdout"
	for {
		if len(data) > 0 {
			if err := emit(stream, data); err != nil {
				return err
			}
		}
		stream, data, err = frame(r)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func logsURL(id string) string {
	return "/containers/" + id + "/logs?stdout=1&stderr=1&follow=1&tail=all"
}

func (d *engine) Logs(ctx context.Context, id string, emit func(string, []byte) error) error {
	c, err := d.lookup(ctx, id)
	if err != nil {
		return err
	}
	r, err := d.request(ctx, "GET", logsURL(c.ID), nil, false)
	if err != nil {
		return err
	}
	defer r.Close()
	if err := drain(r, c.Config.Labels[markerKey], emit); err != nil {
		return err
	}
	// EOF from a severed or stopped daemon is not proof of completion.
	state, err := d.waitStopped(ctx, c.ID, time.Second)
	if err != nil {
		return fmt.Errorf("sandbox logs ended without exit confirmation: %w", err)
	}
	if state.Status != "exited" {
		return errors.New("no confirmed exit after sandbox logs")
	}
	return nil
}
