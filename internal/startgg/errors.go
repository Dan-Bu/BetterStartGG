package startgg

import (
	"errors"
	"fmt"
	"strings"
)

// ErrorKind classifies failures so callers (poller, outbox) can decide
// whether to retry, back off, re-authenticate or give up.
type ErrorKind int

const (
	KindUnknown    ErrorKind = iota
	KindNetwork              // request did not complete (offline, DNS, timeout, 5xx)
	KindRateLimit            // start.gg rejected the request for exceeding 80 req/60s
	KindComplexity           // query would return more than 1000 objects
	KindAuth                 // token missing, invalid, expired or lacking scope
	KindNotFound             // requested object does not exist / not visible
	KindGraphQL              // query-level error reported by the API
	KindDecode               // valid JSON of an unexpected shape (a bug; never retried)
)

func (k ErrorKind) String() string {
	switch k {
	case KindNetwork:
		return "network"
	case KindRateLimit:
		return "rate_limit"
	case KindComplexity:
		return "complexity"
	case KindAuth:
		return "auth"
	case KindNotFound:
		return "not_found"
	case KindGraphQL:
		return "graphql"
	case KindDecode:
		return "decode"
	default:
		return "unknown"
	}
}

// Error is returned by Client for every failed request.
type Error struct {
	Kind    ErrorKind
	Status  int    // HTTP status, 0 if the request never got a response
	Message string // message from start.gg or the transport
	Op      string // GraphQL operation name
	Err     error  // underlying error, if any
}

func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString("startgg")
	if e.Op != "" {
		b.WriteString(" ")
		b.WriteString(e.Op)
	}
	fmt.Fprintf(&b, ": %s", e.Kind)
	if e.Status != 0 {
		fmt.Fprintf(&b, " (HTTP %d)", e.Status)
	}
	if e.Message != "" {
		b.WriteString(": ")
		b.WriteString(e.Message)
	}
	return b.String()
}

func (e *Error) Unwrap() error { return e.Err }

// Temporary reports whether retrying the same request later may succeed.
func (e *Error) Temporary() bool {
	return e.Kind == KindNetwork || e.Kind == KindRateLimit
}

// KindOf returns the ErrorKind of err, or KindUnknown if err is not an *Error.
func KindOf(err error) ErrorKind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return KindUnknown
}

// classifyMessage maps start.gg error messages to a kind. start.gg reports
// rate limiting and complexity as {"success":false,"message":"..."} bodies.
func classifyMessage(msg string) ErrorKind {
	m := strings.ToLower(msg)
	switch {
	case strings.Contains(m, "rate limit"):
		return KindRateLimit
	case strings.Contains(m, "complexity"):
		return KindComplexity
	case strings.Contains(m, "invalid authentication"),
		strings.Contains(m, "unauthorized"),
		strings.Contains(m, "not authorized"),
		strings.Contains(m, "permission"),
		strings.Contains(m, "token"):
		return KindAuth
	case strings.Contains(m, "not found"):
		return KindNotFound
	default:
		return KindUnknown
	}
}

func classifyStatus(status int) ErrorKind {
	switch {
	case status == 429:
		return KindRateLimit
	case status == 401 || status == 403:
		return KindAuth
	case status == 404:
		return KindNotFound
	case status >= 500:
		return KindNetwork
	default:
		return KindUnknown
	}
}
