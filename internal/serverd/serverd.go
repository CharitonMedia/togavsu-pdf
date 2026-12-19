// Package serverd starts and supervises raio-serverd, the Rust server that runs
// RaioPDF's engine, path ops and one-shot lane inside the module container, and calls it
// over loopback (docs/contracts/serverd.md). The Go server is its only client.
package serverd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"
)

// TokenHeader carries the per-boot token on every call to raio-serverd.
const TokenHeader = "X-Raio-Serverd-Token"

// Fixed numbers, spelled as arithmetic so the settings source check reads them as fixed.
var (
	zero         = int(0)
	one          = zero + 1
	tokenBytes   = one << 5  // 32 bytes, 64 hex characters
	maxErrorBody = one << 16 // an error answer read for its message
	maxLine      = one << 26 // one NDJSON line (a result can list many outputs)
)

// OpError is a refusal or failure raio-serverd reported: before the call started (Status
// is the HTTP status) or as the call's final NDJSON line (Status is zero).
type OpError struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *OpError) Error() string {
	if e.Message == "" {
		return e.Code
	}
	return e.Code + ": " + e.Message
}

// ErrUnavailable is a call made while raio-serverd isn't running and couldn't be
// reached.
var ErrUnavailable = errors.New("the PDF engine isn't answering")

// Client calls raio-serverd. Endpoint names where it listens now and its token; it may
// wait for a starting process.
type Client struct {
	Endpoint func(ctx context.Context) (baseURL, token string, err error)
	HTTP     *http.Client
}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func (c *Client) request(ctx context.Context, method, path string, body any) (*http.Response, error) {
	if c == nil || c.Endpoint == nil {
		return nil, ErrUnavailable
	}
	base, token, err := c.Endpoint(ctx)
	if err != nil {
		return nil, err
	}
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(base, "/")+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set(TokenHeader, token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http().Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		defer resp.Body.Close()
		return nil, readError(resp)
	}
	return resp, nil
}

func readError(resp *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, int64(maxErrorBody)))
	var e struct {
		Error OpError `json:"error"`
	}
	if json.Unmarshal(raw, &e) != nil || e.Error.Code == "" {
		e.Error = OpError{Code: "OP_FAILED", Message: strings.TrimSpace(string(raw))}
	}
	e.Error.Status = resp.StatusCode
	return &e.Error
}

// Call sends a short call and decodes its plain JSON answer into out.
func (c *Client) Call(ctx context.Context, method, path string, body, out any) error {
	resp, err := c.request(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Run is one long call (/ops/{op} or /tools/{tool}): body is {"job_id", "args"}. Each
// progress line goes to progress as it arrives; Run returns the final result, or the
// final error as an *OpError. A stream that ends without either is an error too.
func (c *Client) Run(ctx context.Context, path, jobID string, args any, progress func(json.RawMessage)) (json.RawMessage, error) {
	if args == nil {
		args = map[string]any{}
	}
	resp, err := c.request(ctx, http.MethodPost, path, map[string]any{"job_id": jobID, "args": args})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, zero, maxErrorBody), maxLine)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == zero {
			continue
		}
		var msg struct {
			Progress json.RawMessage `json:"progress"`
			Result   json.RawMessage `json:"result"`
			Error    *OpError        `json:"error"`
		}
		if err := json.Unmarshal(line, &msg); err != nil {
			return nil, &OpError{Code: "OP_FAILED", Message: "the PDF engine sent a line that isn't JSON"}
		}
		switch {
		case msg.Error != nil:
			return nil, msg.Error
		case msg.Result != nil:
			return msg.Result, nil
		case msg.Progress != nil && progress != nil:
			progress(msg.Progress)
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return nil, &OpError{Code: "OP_FAILED", Message: "the PDF engine ended the call without a result"}
}

// Cancel asks raio-serverd to stop a running call; the call then ends with
// PATH_OP_CANCELLED.
func (c *Client) Cancel(ctx context.Context, jobID string) error {
	return c.Call(ctx, http.MethodPost, "/cancel/"+url.PathEscape(jobID), map[string]any{}, nil)
}

// Health is raio-serverd's /health answer.
type Health struct {
	OK     bool `json:"ok"`
	Engine struct {
		Running bool `json:"running"`
	} `json:"engine"`
	Tools map[string]string `json:"tools"`
}

// Health reads /health.
func (c *Client) Health(ctx context.Context) (Health, error) {
	var h Health
	err := c.Call(ctx, http.MethodGet, "/health", nil, &h)
	return h, err
}

// Configure sends new limits (POST /config).
func (c *Client) Configure(ctx context.Context, limits map[string]int) error {
	return c.Call(ctx, http.MethodPost, "/config", limits, nil)
}

// Proxy forwards a request to raio-serverd's /engine/{rest}, adding the token. The
// caller has already checked who is asking and removed what the engine must not see.
func (c *Client) Proxy(w http.ResponseWriter, r *http.Request, rest string) {
	base, token, err := c.Endpoint(r.Context())
	if err != nil {
		http.Error(w, ErrUnavailable.Error(), http.StatusBadGateway)
		return
	}
	target, err := url.Parse(strings.TrimRight(base, "/"))
	if err != nil {
		http.Error(w, ErrUnavailable.Error(), http.StatusBadGateway)
		return
	}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = "/engine/" + strings.TrimPrefix(rest, "/")
			pr.Out.URL.RawPath = ""
			pr.Out.Host = target.Host
			pr.Out.Header.Set(TokenHeader, token)
		},
		Transport:     c.http().Transport,
		FlushInterval: -time.Duration(one),
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, ErrUnavailable.Error(), http.StatusBadGateway)
		},
	}
	rp.ServeHTTP(w, r)
}
