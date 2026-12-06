package startgg

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Khan/genqlient/graphql"
)

func testClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return New(StaticToken("tok"), Options{
		Endpoint: srv.URL,
		Limiter:  NewLimiter(1000, time.Minute, nil),
		Backoff:  func(int) time.Duration { return time.Millisecond },
	})
}

type eventData struct {
	Event struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"event"`
}

func run(c *Client, query string) (*eventData, error) {
	var data eventData
	resp := &graphql.Response{Data: &data}
	err := c.MakeRequest(context.Background(), &graphql.Request{Query: query, OpName: "Op"}, resp)
	return &data, err
}

func TestClientSuccessSendsAuthAndBody(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer tok" {
			t.Errorf("auth header %q", got)
		}
		var body map[string]any
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		if body["operationName"] != "Op" {
			t.Errorf("operationName %v", body["operationName"])
		}
		io.WriteString(w, `{"data":{"event":{"id":"1","name":"Ultimate Singles"}}}`)
	})
	d, err := run(c, "query Op { event { id name } }")
	if err != nil {
		t.Fatal(err)
	}
	if d.Event.Name != "Ultimate Singles" {
		t.Fatalf("got %+v", d)
	}
}

func TestClientErrorMapping(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		kind   ErrorKind
	}{
		{"rate limit envelope", 200, `{"success":false,"message":"Rate limit exceeded - api-token"}`, KindRateLimit},
		{"complexity", 200, `{"success":false,"message":"Query complexity too high. A maximum of 1000 objects may be returned by each request. (actual: 1235)"}`, KindComplexity},
		{"http 401", 401, `{}`, KindAuth},
		{"http 429", 429, `{}`, KindRateLimit},
		{"http 502", 502, `bad gateway`, KindNetwork},
		{"graphql error", 200, `{"data":null,"errors":[{"message":"Cannot query field \"foo\""}]}`, KindGraphQL},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			})
			c.maxRetries = -1 // no retries: test mapping only
			_, err := run(c, "query Op { event { id } }")
			if got := KindOf(err); got != tc.kind {
				t.Fatalf("kind=%v want %v (err=%v)", got, tc.kind, err)
			}
		})
	}
}

func TestClientRetriesReadsOnTemporaryErrors(t *testing.T) {
	var calls atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(503)
			return
		}
		io.WriteString(w, `{"data":{"event":{"id":"1"}}}`)
	})
	if _, err := run(c, "query Op { event { id } }"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatalf("calls=%d want 3", calls.Load())
	}
}

func TestClientDoesNotRetryMutationsOnNetworkErrors(t *testing.T) {
	var calls atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(503)
	})
	_, err := run(c, "mutation Op { reportBracketSet(setId: 1, winnerId: 2) { id } }")
	if KindOf(err) != KindNetwork {
		t.Fatalf("err=%v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("mutation sent %d times, want 1", calls.Load())
	}
}

func TestClientRetriesMutationsOnRateLimit(t *testing.T) {
	var calls atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			io.WriteString(w, `{"success":false,"message":"Rate limit exceeded - api-token"}`)
			return
		}
		io.WriteString(w, `{"data":{"event":{"id":"1"}}}`)
	})
	if _, err := run(c, "# comment\nmutation Op { x }"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls=%d want 2", calls.Load())
	}
}

func TestIsMutation(t *testing.T) {
	for q, want := range map[string]bool{
		"mutation X { a }":           true,
		"  \n mutation X { a }":      true,
		"# c\n# d\nmutation X { a }": true,
		"query X { a }":              false,
		"{ a }":                      false,
	} {
		if got := isMutation(q); got != want {
			t.Errorf("isMutation(%q)=%v", q, got)
		}
	}
}

func TestClientDoesNotRetryDecodeErrors(t *testing.T) {
	var calls atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		io.WriteString(w, `{"data":{"event":{"id":{"unexpected":"object"}}}}`)
	})
	_, err := run(c, "query Op { event { id } }")
	if KindOf(err) != KindDecode {
		t.Fatalf("err=%v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls=%d want 1", calls.Load())
	}
}

func TestClientNonJSONBodyIsNetworkError(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<html>Hotel Wi-Fi login</html>`)
	})
	c.maxRetries = -1
	_, err := run(c, "query Op { event { id } }")
	if KindOf(err) != KindNetwork {
		t.Fatalf("err=%v", err)
	}
}
