// Package httpx provides a retrying http.RoundTripper shared by API clients.
package httpx

import (
	"io"
	"math"
	"net/http"
	"strconv"
	"time"
)

// Retry retries requests that failed for transient reasons: 429 and
// rate-limited 403 responses (any method, the request was not processed), and
// 5xx responses (idempotent methods only, so a repository is never created
// twice after a gateway error).
type Retry struct {
	Base       http.RoundTripper // defaults to http.DefaultTransport
	MaxRetries int               // retries after the first attempt
	MinBackoff time.Duration     // first backoff, doubled on each retry
	MaxWait    time.Duration     // longest single wait; a longer demanded wait is not retried
	Now        func() time.Time  // defaults to time.Now
	Sleep      func(time.Duration)
}

// NewRetry returns a Retry with sensible defaults.
func NewRetry(base http.RoundTripper) *Retry {
	return &Retry{Base: base, MaxRetries: 4, MinBackoff: time.Second, MaxWait: 2 * time.Minute}
}

// RoundTrip implements http.RoundTripper.
func (r *Retry) RoundTrip(req *http.Request) (*http.Response, error) {
	base := r.Base
	if base == nil {
		base = http.DefaultTransport
	}
	for attempt := 0; ; attempt++ {
		resp, err := base.RoundTrip(req)
		if err != nil || attempt >= r.MaxRetries {
			return resp, err
		}
		wait, ok := r.shouldRetry(req, resp, attempt)
		if !ok {
			return resp, nil
		}
		next, err := rewind(req)
		if err != nil {
			return resp, nil
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		r.sleep(wait)
		req = next
	}
}

func (r *Retry) shouldRetry(req *http.Request, resp *http.Response, attempt int) (time.Duration, bool) {
	backoff := r.MinBackoff * time.Duration(math.Pow(2, float64(attempt)))
	switch {
	case resp.StatusCode == http.StatusTooManyRequests,
		resp.StatusCode == http.StatusForbidden && rateLimited(resp):
		wait := r.demanded(resp, backoff)
		return wait, wait <= r.MaxWait
	case resp.StatusCode >= 500 && idempotent(req.Method):
		return backoff, backoff <= r.MaxWait
	}
	return 0, false
}

// demanded returns how long the server asks us to wait, or backoff if unstated.
func (r *Retry) demanded(resp *http.Response, backoff time.Duration) time.Duration {
	if v := resp.Header.Get("Retry-After"); v != "" {
		if secs, err := strconv.Atoi(v); err == nil {
			return time.Duration(secs) * time.Second
		}
	}
	if resp.Header.Get("X-RateLimit-Remaining") == "0" {
		if reset, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			if d := time.Unix(reset, 0).Sub(r.now()) + time.Second; d > 0 {
				return d
			}
		}
	}
	return backoff
}

// rateLimited tells a rate-limit 403 apart from a genuine permission error.
func rateLimited(resp *http.Response) bool {
	return resp.Header.Get("Retry-After") != "" || resp.Header.Get("X-RateLimit-Remaining") == "0"
}

func idempotent(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions:
		return true
	}
	return false
}

func rewind(req *http.Request) (*http.Request, error) {
	next := req.Clone(req.Context())
	if req.Body != nil && req.Body != http.NoBody {
		if req.GetBody == nil {
			return nil, io.ErrUnexpectedEOF
		}
		body, err := req.GetBody()
		if err != nil {
			return nil, err
		}
		next.Body = body
	}
	return next, nil
}

func (r *Retry) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Retry) sleep(d time.Duration) {
	if r.Sleep != nil {
		r.Sleep(d)
		return
	}
	time.Sleep(d)
}
