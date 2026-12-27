package files

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

func Voice(ctx context.Context, data []byte) (string, error) {
	home, e := os.UserHomeDir()
	if e != nil {
		return "", e
	}
	model := filepath.Join(home, ".config", "telegram-gpt", "whisper.bin")
	if _, e = os.Stat(model); e != nil {
		return "", e
	}
	dir, e := os.MkdirTemp("", "voice-")
	if e != nil {
		return "", e
	}
	defer os.RemoveAll(dir)
	ctx, stop := context.WithTimeout(ctx, 55*time.Second)
	defer stop()
	run := func(name string, args ...string) error {
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Dir = dir
		cmd.Stdin = bytes.NewReader(data)
		cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + dir, "PATH=/usr/bin:/bin:/opt/homebrew/bin:/usr/local/bin"}
		return cmd.Run()
	}
	if e = run("ffmpeg", "-v", "error", "-nostdin", "-protocol_whitelist", "pipe", "-f", "ogg", "-i", "pipe:0", "-t", "121", "-ar", "16000", "-ac", "1", "voice.wav"); e != nil {
		return "", e
	}
	st, e := os.Stat(filepath.Join(dir, "voice.wav"))
	if e != nil || st.Size() > 120*32000+512 {
		return "", errors.New("голосовое длиннее двух минут")
	}
	if e = run("whisper-cli", "-ng", "-m", model, "-l", "auto", "-f", "voice.wav", "-otxt", "-of", "result"); e != nil {
		return "", e
	}
	b, e := os.ReadFile(filepath.Join(dir, "result.txt"))
	if e != nil || len(bytes.TrimSpace(b)) == 0 {
		return "", errors.New("речь не распознана")
	}
	return string(b), nil
}
