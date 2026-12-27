package files

import (
	"context"
	"os"
	"testing"
)

func TestVoiceLocal(t *testing.T) {
	path := os.Getenv("TGPT_TEST_AUDIO")
	if path == "" {
		t.Skip("нет контрольной записи")
	}
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	text, e := Voice(context.Background(), b)
	if e != nil {
		t.Fatal(e)
	}
	t.Log(text)
}
