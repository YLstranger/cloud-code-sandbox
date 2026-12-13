// Package runner coordinates short jobs without access to the database.
package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"example.com/cloud-code-sandbox/server/internal/model"
)

type Control interface {
	Claim(context.Context) (*model.Job, error)
	Report(context.Context, model.Report) (model.Ack, error)
}

type Client struct {
	endpoint, token, id string
	capacity            int
	http                *http.Client
}

func NewClient(endpoint, token, id string, capacity int) (*Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || endpoint != u.Scheme+"://"+u.Host ||
		(u.Scheme != "https" && (u.Scheme != "http" || u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost")) ||
		len(token) < 32 || id == "" || len(id) > 128 || capacity < 1 || capacity > 64 {
		return nil, errors.New("invalid API_URL (HTTPS or loopback), RUNNER_ID, RUNNER_TOKEN or capacity")
	}
	h := &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Client{endpoint, token, id, capacity, h}, nil
}

func (c *Client) post(ctx context.Context, path string, v, out any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.endpoint+"/internal/"+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if path == "claim" && res.StatusCode == 204 {
		return nil
	}
	if res.StatusCode != 200 {
		return fmt.Errorf("internal %s: HTTP %d", path, res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 3<<20)).Decode(out)
}

func (c *Client) Claim(ctx context.Context) (*model.Job, error) {
	var j *model.Job
	err := c.post(ctx, "claim", model.ClaimRequest{RunnerID: c.id, Capacity: c.capacity}, &j)
	if err != nil {
		return nil, err
	}
	return j, nil
}

func (c *Client) Report(ctx context.Context, in model.Report) (model.Ack, error) {
	in.RunnerID = c.id
	var ack model.Ack
	// Only retry immutable reports. A failed claim is resolved by lease recovery.
	err := c.post(ctx, "report", in, &ack)
	if err != nil && ctx.Err() == nil {
		err = c.post(ctx, "report", in, &ack)
	}
	return ack, err
}
