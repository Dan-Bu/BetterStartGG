// Package startgg is a small, typed client for the start.gg GraphQL API.
//
// It implements genqlient's graphql.Client, so the generated operation
// functions (see queries/) run through this transport and get:
//   - per-token rate limiting with priorities (see Limiter),
//   - errors classified into ErrorKind (see Error),
//   - safe automatic retries (reads only; writes only when start.gg
//     rejected them before executing, i.e. on rate limiting).
package startgg

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Khan/genqlient/graphql"
)

// Endpoint is start.gg's GraphQL endpoint.
const Endpoint = "https://api.start.gg/gql/alpha"

// TokenSource supplies the bearer token for each request.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

// StaticToken is a fixed token, e.g. a personal developer token.
type StaticToken string

func (t StaticToken) Token(context.Context) (string, error) {
	if t == "" {
		return "", &Error{Kind: KindAuth, Message: "no token configured"}
	}
	return string(t), nil
}

// Options configures a Client. Zero values pick sensible defaults.
type Options struct {
	Endpoint   string
	HTTPClient *http.Client
	Limiter    *Limiter // share one Limiter per token
	MaxRetries int      // retries for temporary failures; default 3
	// Backoff returns the wait before retry n (starting at 1). Default: 1s, 2s, 4s…
	Backoff func(n int) time.Duration
}

// Client talks to start.gg with one token. Create one Client per token:
// start.gg's rate limit is per token.
type Client struct {
	endpoint   string
	http       *http.Client
	tokens     TokenSource
	limiter    *Limiter
	maxRetries int
	backoff    func(int) time.Duration
}

var _ graphql.Client = (*Client)(nil)

// New returns a Client using tokens for authentication.
func New(tokens TokenSource, opts Options) *Client {
	c := &Client{
		endpoint:   opts.Endpoint,
		http:       opts.HTTPClient,
		tokens:     tokens,
		limiter:    opts.Limiter,
		maxRetries: opts.MaxRetries,
		backoff:    opts.Backoff,
	}
	if c.endpoint == "" {
		c.endpoint = Endpoint
	}
	if c.http == nil {
		c.http = &http.Client{Timeout: 20 * time.Second}
	}
	if c.limiter == nil {
		c.limiter = DefaultLimiter()
	}
	if c.maxRetries == 0 {
		c.maxRetries = 3
	}
	if c.backoff == nil {
		c.backoff = func(n int) time.Duration { return time.Second << (n - 1) }
	}
	return c
}

// Limiter exposes the client's limiter (for stats on the TO dashboard).
func (c *Client) Limiter() *Limiter { return c.limiter }

type priorityKey struct{}

// WithPriority marks requests made with ctx. Without it, queries are
// PriorityInteractive and mutations PriorityMutation.
func WithPriority(ctx context.Context, p Priority) context.Context {
	return context.WithValue(ctx, priorityKey{}, p)
}

// MakeRequest implements graphql.Client.
func (c *Client) MakeRequest(ctx context.Context, req *graphql.Request, resp *graphql.Response) error {
	mutation := isMutation(req.Query)
	prio := PriorityInteractive
	if mutation {
		prio = PriorityMutation
	}
	if p, ok := ctx.Value(priorityKey{}).(Priority); ok {
		prio = p
	}

	body, err := json.Marshal(req)
	if err != nil {
		return &Error{Kind: KindUnknown, Op: req.OpName, Message: "encode request", Err: err}
	}

	for attempt := 0; ; attempt++ {
		err = c.do(ctx, prio, req.OpName, body, resp)
		if err == nil {
			return nil
		}
		var e *Error
		if !errors.As(err, &e) || attempt >= c.maxRetries || !retryable(e, mutation) {
			return err
		}
		if e.Kind == KindRateLimit {
			c.limiter.Pause(c.backoff(attempt + 1))
		}
		select {
		case <-time.After(c.backoff(attempt + 1)):
		case <-ctx.Done():
			return err
		}
	}
}

// retryable: reads retry on any temporary error. Writes only retry when
// start.gg refused them up front (rate limit); a network error on a write
// may mean it was applied, so the caller (outbox) must reconcile first.
func retryable(e *Error, mutation bool) bool {
	if mutation {
		return e.Kind == KindRateLimit
	}
	return e.Temporary()
}

func (c *Client) do(ctx context.Context, prio Priority, op string, body []byte, resp *graphql.Response) error {
	if err := c.limiter.Wait(ctx, prio); err != nil {
		return &Error{Kind: KindNetwork, Op: op, Message: "cancelled while waiting for rate limit", Err: err}
	}
	token, err := c.tokens.Token(ctx)
	if err != nil {
		var e *Error
		if errors.As(err, &e) {
			return err
		}
		return &Error{Kind: KindAuth, Op: op, Message: "get token", Err: err}
	}

	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return &Error{Kind: KindUnknown, Op: op, Err: err}
	}
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("Accept", "application/json")
	hreq.Header.Set("Authorization", "Bearer "+token)

	hresp, err := c.http.Do(hreq)
	if err != nil {
		return &Error{Kind: KindNetwork, Op: op, Message: err.Error(), Err: err}
	}
	defer hresp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(hresp.Body, 32<<20))
	if err != nil {
		return &Error{Kind: KindNetwork, Op: op, Status: hresp.StatusCode, Message: "read body", Err: err}
	}
	return decode(op, hresp.StatusCode, raw, resp)
}

// decode maps a start.gg HTTP response into resp or an *Error.
func decode(op string, status int, raw []byte, resp *graphql.Response) error {
	// start.gg reports some failures as {"success":false,"message":"..."}.
	var envelope struct {
		Success *bool  `json:"success"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &envelope)
	if envelope.Success != nil && !*envelope.Success {
		kind := classifyMessage(envelope.Message)
		if kind == KindUnknown {
			kind = classifyStatus(status)
		}
		if kind == KindUnknown {
			kind = KindGraphQL
		}
		return &Error{Kind: kind, Op: op, Status: status, Message: envelope.Message}
	}

	if status < 200 || status >= 300 {
		kind := classifyStatus(status)
		if kind == KindUnknown {
			kind = KindNetwork
		}
		return &Error{Kind: kind, Op: op, Status: status, Message: snippet(raw)}
	}

	if err := json.Unmarshal(raw, resp); err != nil {
		// Not JSON at all (captive portal, proxy error page) is a network
		// problem; JSON of the wrong shape is a bug that retrying won't fix.
		kind := KindNetwork
		if json.Valid(raw) {
			kind = KindDecode
		}
		return &Error{Kind: kind, Op: op, Status: status, Message: "cannot decode response: " + snippet(raw), Err: err}
	}
	if len(resp.Errors) > 0 {
		msg := resp.Errors.Error()
		kind := classifyMessage(msg)
		if kind == KindUnknown {
			kind = KindGraphQL
		}
		return &Error{Kind: kind, Op: op, Status: status, Message: msg, Err: resp.Errors}
	}
	return nil
}

func isMutation(query string) bool {
	q := strings.TrimSpace(query)
	// Skip leading comments.
	for strings.HasPrefix(q, "#") {
		if i := strings.IndexByte(q, '\n'); i >= 0 {
			q = strings.TrimSpace(q[i+1:])
		} else {
			return false
		}
	}
	return strings.HasPrefix(q, "mutation")
}

func snippet(b []byte) string {
	const max = 200
	s := strings.TrimSpace(string(b))
	if len(s) > max {
		return fmt.Sprintf("%s…", s[:max])
	}
	return s
}
