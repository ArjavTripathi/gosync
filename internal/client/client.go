package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"fileshare/internal/protocol"
)

type HTTPError struct {
	Status int
	Body   string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("server returned %d: %s", e.Status, e.Body)
}

type Client struct {
	base  string
	token string
	hc    *http.Client
}

func New(base, token string) *Client {
	return &Client{base: strings.TrimRight(base, "/"), token: token, hc: &http.Client{}}
}

func (c *Client) request(ctx context.Context, method, path string, body io.Reader, size int64, contentType string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	if size >= 0 {
		req.ContentLength = size
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, &HTTPError{Status: resp.StatusCode, Body: strings.TrimSpace(string(msg))}
	}
	return resp, nil
}

func (c *Client) doJSON(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	size := int64(-1)
	ct := ""
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body, size, ct = bytes.NewReader(b), int64(len(b)), "application/json"
	}
	resp, err := c.request(ctx, method, path, body, size, ct)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decode %s response: %w", path, err)
	}
	return nil
}

func (c *Client) Push(ctx context.Context, req protocol.PushRequest) (protocol.PushResponse, error) {
	var resp protocol.PushResponse
	err := c.doJSON(ctx, http.MethodPost, "/v1/push", req, &resp)
	return resp, err
}

func (c *Client) Pull(ctx context.Context, since uint64, limit int) (protocol.PullResponse, error) {
	var resp protocol.PullResponse
	err := c.doJSON(ctx, http.MethodGet, fmt.Sprintf("/v1/changes?since=%d&limit=%d", since, limit), nil, &resp)
	return resp, err
}

func (c *Client) Missing(ctx context.Context, hashes []string) ([]string, error) {
	var resp protocol.MissingResponse
	err := c.doJSON(ctx, http.MethodPost, "/v1/blobs/missing", protocol.MissingRequest{Hashes: hashes}, &resp)
	return resp.Missing, err
}

func (c *Client) Upload(ctx context.Context, hash string, r io.Reader, size int64) error {
	resp, err := c.request(ctx, http.MethodPut, "/v1/blobs/"+hash, r, size, "application/octet-stream")
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

func (c *Client) Download(ctx context.Context, hash string) (io.ReadCloser, error) {
	resp, err := c.request(ctx, http.MethodGet, "/v1/blobs/"+hash, nil, -1, "")
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func (c *Client) Subscribe(ctx context.Context, onHead func(seq uint64)) error {
	resp, err := c.request(ctx, http.MethodGet, "/v1/events", nil, -1, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	event := ""
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			event = ""
			continue
		}
		if name, ok := strings.CutPrefix(line, "event: "); ok {
			event = strings.TrimSpace(name)
			continue
		}
		if data, ok := strings.CutPrefix(line, "data: "); ok && (event == "head" || event == "") {
			if n, err := strconv.ParseUint(strings.TrimSpace(data), 10, 64); err == nil {
				onHead(n)
			}
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return io.ErrUnexpectedEOF
}
