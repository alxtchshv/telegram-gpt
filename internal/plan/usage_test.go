package plan

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestUsageStream(t *testing.T) {
	data := `data: {"type":"codex.rate_limits","rate_limits":{"primary":{"used_percent":70,"window_minutes":300,"reset_at":123}}}
data: {"type":"response.output_text.delta","delta":"ok"}
data: {"type":"response.completed","response":{"usage":{"input_tokens":11,"output_tokens":5}}}
`
	var got int64
	var limits Limits
	m := Meter{Record: func(n *int64) {
		if n != nil {
			got += *n
		}
	}, Limits: func(l Limits) { limits = l }}
	answer, e := readMetered(strings.NewReader(data), nil, m)
	if e != nil || answer != "ok" || got != 16 || !limits.Primary.Valid() || limits.Primary.Reset != 123 {
		t.Fatal(answer, e, got, limits)
	}
	_, e = readMetered(strings.NewReader(`data: {"type":"response.failed","response":{"error":{"code":"usage_limit_reached","resets_in_seconds":90}}}`), nil, m)
	var limit *Limited
	if !errors.As(e, &limit) || !limit.Exhausted || time.Until(limit.Retry) < time.Minute {
		t.Fatal(e)
	}
}
func TestQuotaHeaders(t *testing.T) {
	h := http.Header{}
	h.Set("x-codex-primary-window-minutes", "10080")
	if headerWindow(h, "x-codex-primary").Valid() {
		t.Fatal("missing percent")
	}
	h.Set("x-codex-primary-used-percent", "0")
	if !headerWindow(h, "x-codex-primary").Valid() {
		t.Fatal("zero usage")
	}
	h.Set("Retry-After", "88")
	now := time.Now()
	l := failure{}.limit(h, now)
	if l.Exhausted || l.Retry.Sub(now) != 88*time.Second {
		t.Fatal(l)
	}
}

func TestPlanErrors(t *testing.T) {
	_, err := readStream(strings.NewReader(`data: {"type":"response.failed","response":{"error":{"code":"subscription_sharing_usage_limit_exceeded"}}}`), nil)
	var l *Limited
	if !errors.As(err, &l) || !l.Exhausted || !l.Retry.IsZero() {
		t.Fatal(err)
	}
	_, err = readStream(strings.NewReader(`data: {"type":"response.failed","response":{"error":{"code":"subscription_sharing_usage_unavailable"}}}`), nil)
	if !errors.Is(err, ErrUsageUnavailable) {
		t.Fatal(err)
	}
}
