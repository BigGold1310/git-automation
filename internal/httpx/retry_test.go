package httpx

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type step struct {
	status  int
	headers map[string]string
}

type fakeBase struct {
	steps  []step
	calls  int
	bodies []string
}

func (f *fakeBase) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		b, _ := io.ReadAll(req.Body)
		f.bodies = append(f.bodies, string(b))
	}
	s := f.steps[min(f.calls, len(f.steps)-1)]
	f.calls++
	h := http.Header{}
	for k, v := range s.headers {
		h.Set(k, v)
	}
	return &http.Response{StatusCode: s.status, Header: h, Body: io.NopCloser(strings.NewReader("")), Request: req}, nil
}

func newRetry(base http.RoundTripper, sleeps *[]time.Duration) *Retry {
	r := NewRetry(base)
	r.Sleep = func(d time.Duration) { *sleeps = append(*sleeps, d) }
	r.Now = func() time.Time { return time.Unix(1000, 0) }
	return r
}

func do(t *testing.T, rt http.RoundTripper, method, body string) *http.Response {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, "http://example.test/x", rd)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestRetries5xxOnGetWithBackoff(t *testing.T) {
	base := &fakeBase{steps: []step{{status: 502}, {status: 503}, {status: 200}}}
	var sleeps []time.Duration
	resp := do(t, newRetry(base, &sleeps), http.MethodGet, "")
	if resp.StatusCode != 200 || base.calls != 3 {
		t.Fatalf("status=%d calls=%d", resp.StatusCode, base.calls)
	}
	if len(sleeps) != 2 || sleeps[0] != time.Second || sleeps[1] != 2*time.Second {
		t.Errorf("backoff = %v", sleeps)
	}
}

func TestDoesNotRetry5xxOnPost(t *testing.T) {
	base := &fakeBase{steps: []step{{status: 502}, {status: 201}}}
	var sleeps []time.Duration
	resp := do(t, newRetry(base, &sleeps), http.MethodPost, `{"name":"x"}`)
	if resp.StatusCode != 502 || base.calls != 1 {
		t.Fatalf("POST must not be retried on 5xx: status=%d calls=%d", resp.StatusCode, base.calls)
	}
}

func TestRetriesRateLimitOnPostAndResendsBody(t *testing.T) {
	base := &fakeBase{steps: []step{{status: 429, headers: map[string]string{"Retry-After": "7"}}, {status: 201}}}
	var sleeps []time.Duration
	resp := do(t, newRetry(base, &sleeps), http.MethodPost, `{"name":"x"}`)
	if resp.StatusCode != 201 || base.calls != 2 {
		t.Fatalf("status=%d calls=%d", resp.StatusCode, base.calls)
	}
	if len(sleeps) != 1 || sleeps[0] != 7*time.Second {
		t.Errorf("sleeps = %v, want Retry-After of 7s", sleeps)
	}
	if len(base.bodies) != 2 || base.bodies[0] != base.bodies[1] || base.bodies[1] == "" {
		t.Errorf("body not resent: %q", base.bodies)
	}
}

func TestRateLimited403WaitsUntilReset(t *testing.T) {
	base := &fakeBase{steps: []step{
		{status: 403, headers: map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "1030"}},
		{status: 200},
	}}
	var sleeps []time.Duration
	resp := do(t, newRetry(base, &sleeps), http.MethodGet, "")
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	if len(sleeps) != 1 || sleeps[0] != 31*time.Second {
		t.Errorf("sleeps = %v, want 31s", sleeps)
	}
}

func TestPermission403IsNotRetried(t *testing.T) {
	base := &fakeBase{steps: []step{{status: 403}, {status: 200}}}
	var sleeps []time.Duration
	resp := do(t, newRetry(base, &sleeps), http.MethodGet, "")
	if resp.StatusCode != 403 || base.calls != 1 {
		t.Fatalf("status=%d calls=%d", resp.StatusCode, base.calls)
	}
}

func TestGivesUpWhenWaitExceedsMax(t *testing.T) {
	base := &fakeBase{steps: []step{{status: 429, headers: map[string]string{"Retry-After": "3600"}}, {status: 200}}}
	var sleeps []time.Duration
	resp := do(t, newRetry(base, &sleeps), http.MethodGet, "")
	if resp.StatusCode != 429 || base.calls != 1 || len(sleeps) != 0 {
		t.Fatalf("status=%d calls=%d sleeps=%v", resp.StatusCode, base.calls, sleeps)
	}
}

func TestStopsAfterMaxRetries(t *testing.T) {
	base := &fakeBase{steps: []step{{status: 500}}}
	var sleeps []time.Duration
	r := newRetry(base, &sleeps)
	r.MaxRetries = 2
	resp := do(t, r, http.MethodGet, "")
	if resp.StatusCode != 500 || base.calls != 3 {
		t.Fatalf("status=%d calls=%d", resp.StatusCode, base.calls)
	}
}
