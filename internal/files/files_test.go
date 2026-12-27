package files

import (
	"archive/zip"
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestIsolatedRead(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	f, _ := z.Create("word/document.xml")
	f.Write([]byte("<document><p><t>Hello</t></p></document>"))
	z.Close()
	v, e := Convert(context.Background(), ".docx", b.Bytes())
	if e != nil || strings.TrimSpace(string(v)) != "Hello" {
		t.Fatal(string(v), e)
	}
	if _, e = Convert(context.Background(), ".docx", []byte("bad")); e == nil {
		t.Fatal("accepted invalid file")
	}
}
