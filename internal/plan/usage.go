package plan

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"time"
)

type Window struct {
	Used    *float64 `json:"used_percent"`
	Minutes int      `json:"window_minutes"`
	Reset   int64    `json:"reset_at"`
}
type Limits struct{ Primary, Secondary Window }
type Meter struct {
	Record func(*int64)
	Limits func(Limits)
}
type meterKey struct{}

func WithMeter(ctx context.Context, m Meter) context.Context {
	return context.WithValue(ctx, meterKey{}, m)
}
func meter(ctx context.Context) Meter { m, _ := ctx.Value(meterKey{}).(Meter); return m }
func (w Window) Valid() bool {
	return (w.Minutes == 300 || w.Minutes == 10080) && w.Used != nil && *w.Used >= 0 && *w.Used <= 100 && !math.IsNaN(*w.Used)
}
func headerWindow(h http.Header, prefix string) Window {
	used, e := strconv.ParseFloat(h.Get(prefix+"-used-percent"), 64)
	if e != nil {
		return Window{}
	}
	minutes, _ := strconv.Atoi(h.Get(prefix + "-window-minutes"))
	reset, _ := strconv.ParseInt(h.Get(prefix+"-reset-at"), 10, 64)
	return Window{&used, minutes, reset}
}

var ErrUsageUnavailable = errors.New("usage unavailable")

type Limited struct {
	Retry     time.Time
	Exhausted bool
}

func (*Limited) Error() string { return "OpenAI HTTP 429" }

type failure struct {
	Code, Type string
	Reset      int64 `json:"resets_at"`
	After      int64 `json:"resets_in_seconds"`
}

func (f failure) limited() bool {
	return f.Code == "rate_limit_exceeded" || f.Type == "rate_limit_exceeded" || f.exhausted()
}
func (f failure) exhausted() bool {
	return f.Code == "subscription_sharing_usage_limit_exceeded" || f.Type == "subscription_sharing_usage_limit_exceeded" || f.Code == "usage_limit_reached" || f.Type == "usage_limit_reached" || f.Code == "insufficient_quota"
}
func (f failure) limit(h http.Header, now time.Time) *Limited {
	t := time.Unix(f.Reset, 0)
	if !t.After(now) && f.After > 0 && f.After <= 31*86400 {
		t = now.Add(time.Duration(f.After) * time.Second)
	}
	if !t.After(now) {
		v := h.Get("Retry-After")
		if n, e := strconv.Atoi(v); e == nil && n > 0 && n <= 31*86400 {
			t = now.Add(time.Duration(n) * time.Second)
		} else {
			t, _ = http.ParseTime(v)
		}
	}
	if !t.After(now) || t.After(now.Add(31*24*time.Hour)) {
		t = time.Time{}
	}
	return &Limited{Retry: t, Exhausted: f.exhausted()}
}
func limitError(res *http.Response) error {
	var body struct{ Error failure }
	if err := json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&body); err != nil {
		body.Error = failure{}
	}
	return body.Error.limit(res.Header, time.Now())
}

type event struct {
	Type, Delta, Code string
	Error             failure
	Rate              Limits `json:"rate_limits"`
	Response          struct {
		Error failure
		Usage struct {
			Total *int64 `json:"total_tokens"`
			In    *int64 `json:"input_tokens"`
			Out   *int64 `json:"output_tokens"`
		}
	}
}

func (ev event) observe(m Meter) error {
	switch ev.Type {
	case "codex.rate_limits":
		if m.Limits != nil {
			m.Limits(ev.Rate)
		}
	case "response.completed", "response.incomplete", "response.failed", "error":
		u := ev.Response.Usage
		if m.Record != nil && (ev.Type == "response.completed" || u.Total != nil || u.In != nil) {
			if u.Total == nil && u.In != nil && u.Out != nil && *u.In >= 0 && *u.Out >= 0 {
				n := *u.In + *u.Out
				u.Total = &n
			}
			if u.Total != nil && (*u.Total < 0 || *u.Total > 1e10) {
				u.Total = nil
			}
			m.Record(u.Total)
		}
		for _, f := range []failure{ev.Response.Error, ev.Error, {Code: ev.Code}} {
			if f.Code == "subscription_sharing_usage_unavailable" || f.Type == "subscription_sharing_usage_unavailable" {
				return ErrUsageUnavailable
			}
			if f.limited() {
				return f.limit(nil, time.Now())
			}
		}
	}
	return nil
}
