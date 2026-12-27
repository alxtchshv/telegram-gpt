package files

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"io"
	"os"
	"os/exec"
	"time"
)

//go:embed read.py
var script string

//go:embed export.py
var exportScript string

func Convert(ctx context.Context, ext string, input []byte) ([]byte, error) {
	return run(ctx, script, ext, input)
}
func Export(ctx context.Context, ext string, input []byte) ([]byte, error) {
	return run(ctx, exportScript, ext, input)
}
func run(ctx context.Context, program, ext string, input []byte) ([]byte, error) {
	if len(input) > 20<<20 || len(ext) > 32 {
		return nil, errors.New("слишком большой файл")
	}
	dir, e := os.MkdirTemp("", "tgpt-")
	if e != nil {
		return nil, e
	}
	defer os.RemoveAll(dir)
	ctx, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	cmd := exec.CommandContext(ctx, "python3", "-I", "-c", program, ext)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/usr/bin:/bin:/opt/homebrew/bin:/usr/local/bin", "HOME=" + dir, "LANG=C.UTF-8", "TMPDIR=" + dir}
	cmd.Stdin = bytes.NewReader(input)
	pipe, e := cmd.StdoutPipe()
	if e != nil {
		return nil, e
	}
	if e = cmd.Start(); e != nil {
		return nil, e
	}
	limit := int64(180000)
	if ext == ".heic" || program == exportScript {
		limit = 20 << 20
	}
	b, e := io.ReadAll(io.LimitReader(pipe, limit+1))
	if e != nil || int64(len(b)) > limit || len(bytes.TrimSpace(b)) == 0 {
		stop()
		cmd.Wait()
		return nil, errors.New("файл пуст или слишком велик")
	}
	return b, cmd.Wait()
}
