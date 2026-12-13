package runner

import (
	"bytes"
	"context"
	"errors"
	"time"
	"unicode/utf8"

	"example.com/cloud-code-sandbox/server/internal/model"
)

var errOutput = errors.New("output_limit")

// Keep a partial UTF-8 rune per file descriptor. Count raw bytes first and
// replace invalid input with a single ASCII byte to preserve the hard cap.
type decoder struct {
	remaining int
	tail      map[string][]byte
	send      func(string, string) error
}

func (d *decoder) push(stream string, data []byte) error {
	n := min(d.remaining, len(data))
	d.remaining -= n
	b := append(d.tail[stream], data[:n]...)
	d.tail[stream] = nil
	var out bytes.Buffer
	for len(b) > 0 {
		if !utf8.FullRune(b) {
			d.tail[stream] = append([]byte(nil), b...)
			break
		}
		r, k := utf8.DecodeRune(b)
		if k == 1 && (r == 0 || r == utf8.RuneError) {
			out.WriteByte('?')
		} else {
			out.Write(b[:k])
		}
		b = b[k:]
	}
	if out.Len() > 0 {
		if err := d.send(stream, out.String()); err != nil {
			return err
		}
	}
	if n < len(data) {
		return errOutput
	}
	return nil
}

type packet struct{ stream, data string }

// Aggregate tiny writes so that a program printing one character at a time
// cannot force an unbounded number of PostgreSQL transactions.
func (j job) collect(ctx context.Context, id string, limit int, halt context.CancelCauseFunc) error {
	q := make(chan packet, 64)
	done := make(chan error, 1)
	read, closeRead := context.WithCancel(ctx)
	defer closeRead()
	go func() {
		d := decoder{limit, make(map[string][]byte), func(stream, data string) error {
			select {
			case q <- packet{stream, data}:
				return nil
			case <-read.Done():
				return read.Err()
			}
		}}
		err := j.provider.Logs(read, id, d.push)
		if err != nil {
			halt(err)
		}
		for _, stream := range []string{"stdout", "stderr"} {
			if len(d.tail[stream]) != 0 {
				_ = d.send(stream, "?")
			}
		}
		done <- err
		close(q)
	}()
	tick := time.NewTicker(60 * time.Millisecond)
	defer tick.Stop()
	var chunk int64
	var out, stderr bytes.Buffer
	flush := func(stream string, b *bytes.Buffer) error {
		for b.Len() > 0 {
			n := min(32768, b.Len())
			for n < b.Len() && !utf8.RuneStart(b.Bytes()[n]) {
				n--
			}
			chunk++
			if _, err := j.report(ctx, model.Report{Action: "output", Chunk: chunk, Stream: stream, Data: string(b.Next(n))}); err != nil {
				return err
			}
		}
		return nil
	}
	for {
		var eof bool
		select {
		case <-ctx.Done():
			return ctx.Err()
		case p, ok := <-q:
			if !ok {
				eof = true
			} else {
				if p.stream == "stdout" {
					out.WriteString(p.data)
				} else {
					stderr.WriteString(p.data)
				}
				if out.Len()+stderr.Len() < 32768 {
					continue
				}
			}
		case <-tick.C:
		}
		if err := flush("stdout", &out); err != nil {
			return err
		}
		if err := flush("stderr", &stderr); err != nil {
			return err
		}
		if eof {
			return <-done
		}
	}
}
