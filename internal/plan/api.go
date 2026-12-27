package plan

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
)

type Model struct {
	Slug, Visibility string
	Name             string                    `json:"display_name"`
	Levels           []struct{ Effort string } `json:"supported_reasoning_levels"`
}

var mu sync.Mutex

func access(ctx context.Context) (string, error) {
	mu.Lock()
	defer mu.Unlock()
	var token string
	e := withSession(ctx, "bot", func(t string) error { token = t; return nil })
	return token, e
}
func Models(ctx context.Context) ([]Model, error) {
	t, e := access(ctx)
	if e != nil {
		return nil, e
	}
	r, e := request(ctx, t, "/models", nil)
	if e != nil {
		return nil, e
	}
	defer r.Close()
	var catalog struct{ Models []Model }
	if e = json.NewDecoder(io.LimitReader(r, 8<<20)).Decode(&catalog); e != nil {
		return nil, e
	}
	var visible []Model
	for _, m := range catalog.Models {
		if m.Visibility == "list" && m.Slug != "" {
			visible = append(visible, m)
		}
	}
	if len(visible) == 0 {
		return nil, errors.New("нет моделей")
	}
	return visible, nil
}

type Message struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

func Generate(ctx context.Context, model, effort, instructions string, messages []Message, update func(string)) (string, error) {
	t, e := access(ctx)
	if e != nil {
		return "", e
	}
	payload := map[string]any{"model": model, "store": false, "stream": true, "instructions": instructions, "input": messages}
	if effort != "" {
		payload["reasoning"] = map[string]string{"effort": effort}
	}
	b, e := json.Marshal(payload)
	if e != nil {
		return "", e
	}
	r, e := request(ctx, t, "/responses", bytes.NewReader(b))
	if e != nil {
		return "", e
	}
	defer r.Close()
	return readMetered(r, update, meter(ctx))
}
