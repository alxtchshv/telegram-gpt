package plan

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"net/http"
	"strings"
	"time"
)

func request(ctx context.Context, token, path string, body io.Reader) (io.ReadCloser, error) {
	method := "GET"
	if body != nil {
		method = "POST"
	}
	r, e := http.NewRequestWithContext(ctx, method, resource+path, body)
	if e != nil {
		return nil, e
	}
	r.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "text/event-stream")
	}
	c := *client
	c.Timeout = 2 * time.Minute
	res, e := c.Do(r)
	if e != nil {
		return nil, errors.New("запрос прерван или сеть недоступна")
	}
	if m := meter(ctx); m.Limits != nil {
		m.Limits(Limits{headerWindow(res.Header, "x-codex-primary"), headerWindow(res.Header, "x-codex-secondary")})
	}
	if res.StatusCode == 503 {
		defer res.Body.Close()
		var body struct{ Error failure }
		if json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&body) == nil && body.Error.Code == "subscription_sharing_usage_unavailable" {
			return nil, ErrUsageUnavailable
		}
		return nil, fmt.Errorf("%s HTTP 503", path)
	}
	if res.StatusCode == 429 {
		defer res.Body.Close()
		return nil, limitError(res)
	}
	if res.StatusCode != 200 {
		res.Body.Close()
		return nil, fmt.Errorf("%s HTTP %d, остановка без повтора", path, res.StatusCode)
	}
	return res.Body, nil
}

func stream(r io.Reader) (string, error) {
	return readStream(r, nil)
}
func readStream(r io.Reader, update func(string)) (string, error) {
	return readMetered(r, update, Meter{})
}
func readMetered(r io.Reader, update func(string), m Meter) (string, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(nil, 4<<20)
	var out strings.Builder
	for sc.Scan() {
		line, ok := strings.CutPrefix(sc.Text(), "data:")
		if !ok {
			continue
		}
		var ev event
		if json.Unmarshal([]byte(line), &ev) != nil {
			return "", errors.New("некорректное событие SSE")
		}
		if e := ev.observe(m); e != nil {
			return "", e
		}
		switch ev.Type {
		case "response.output_text.delta":
			out.WriteString(ev.Delta)
			if update != nil {
				update(out.String())
			}
		case "response.completed":
			if out.Len() > 0 {
				return strings.TrimSpace(out.String()), nil
			}
			return "", errors.New("нет текстовых событий")
		case "response.failed", "response.incomplete", "error":
			return "", errors.New("ошибка генерации")
		}
	}
	if sc.Err() != nil {
		return "", sc.Err()
	}
	return "", errors.New("поток оборвался до response.completed")
}

func samplePDF() []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	content := "BT /F1 32 Tf 40 100 Td (MAPLE73) Tj ET\n"
	objects := []string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>", "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 320 200] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>", fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(content), content), "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"}
	var offsets []int
	for i, obj := range objects {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	start := b.Len()
	b.WriteString("xref\n0 6\n0000000000 65535 f \n")
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", start)
	return b.Bytes()
}

type part map[string]string

func probe(ctx context.Context, token, action string) error {
	if action != "models" && action != "test-plan-only" {
		return errors.New("неизвестная команда")
	}
	body, e := request(ctx, token, "/models", nil)
	if e != nil {
		return e
	}
	defer body.Close()
	var catalog struct {
		Models []struct {
			Visibility, Slug string
			Name             string          `json:"display_name"`
			Efforts          json.RawMessage `json:"supported_reasoning_levels"`
		}
	}
	if json.NewDecoder(io.LimitReader(body, 8<<20)).Decode(&catalog) != nil {
		return errors.New("ошибка каталога")
	}
	model := ""
	for _, m := range catalog.Models {
		if m.Visibility == "list" && m.Slug != "" {
			fmt.Printf("%q (%q) %s\n", m.Name, m.Slug, m.Efforts)
			if model == "" {
				model = m.Slug
			}
		}
	}
	if model == "" {
		return errors.New("нет доступных моделей")
	}
	if action == "models" {
		return nil
	}
	img := image.NewRGBA(image.Rect(0, 0, 256, 256))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{0, 0, 255, 255}), image.Point{}, draw.Src)
	var buf bytes.Buffer
	if e = png.Encode(&buf, img); e != nil {
		return e
	}
	for _, tc := range []struct {
		name, prompt, want string
		file               part
	}{
		{"Текст", "Return only OK", "OK", nil},
		{"PNG", "Name the color of this image in one English word.", "BLUE", part{"type": "input_image", "image_url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())}},
		{"PDF", "Return only the code printed in the PDF.", "MAPLE73", part{"type": "input_file", "filename": "sample.pdf", "file_data": "data:application/pdf;base64," + base64.StdEncoding.EncodeToString(samplePDF())}},
	} {
		parts := []part{{"type": "input_text", "text": tc.prompt}}
		if tc.file != nil {
			parts = append(parts, tc.file)
		}
		data, e := json.Marshal(map[string]any{"model": model, "store": false, "stream": true, "input": []any{map[string]any{"role": "user", "content": parts}}})
		if e != nil {
			return e
		}
		fmt.Println(tc.name, model)
		r, e := request(ctx, token, "/responses", bytes.NewReader(data))
		if e != nil {
			return e
		}
		answer, e := stream(r)
		r.Close()
		if e != nil {
			return e
		}
		if !strings.EqualFold(answer, tc.want) {
			return errors.New("ответ не совпал с контрольным")
		}
		fmt.Println("Получены текстовые события и response.completed, ответ верный")
	}
	return nil
}
