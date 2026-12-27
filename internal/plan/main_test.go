package plan

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCallback(t *testing.T) {
	for _, c := range []struct {
		query, known string
		ok           bool
	}{
		{"state=x&code=c&client_id=a", "", true}, {"state=x&code=c", "a", true},
		{"state=x&code=c", "", false}, {"state=y&code=c", "a", false}, {"state=x&code=c&client_id=b", "a", false}, {"state=x&error=access_denied&code=c", "a", false}, {"state=x&code=c&code=b", "a", false},
	} {
		v, _ := url.ParseQuery(c.query)
		_, _, e := callback(v, "x", c.known)
		if (e == nil) != c.ok {
			t.Error(c.query)
		}
	}
}
func TestStream(t *testing.T) {
	delta := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"A\"}\n\n"
	end := "data: {\"type\":\"response.completed\"}\n"
	if a, e := stream(strings.NewReader(delta + delta + end)); a != "AA" || e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{delta, end, delta + "data: {\"type\":\"response.failed\"}\n" + end} {
		if _, e := stream(strings.NewReader(bad)); e == nil {
			t.Fatal("accepted incomplete stream")
		}
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.json")
	s, e := load(path)
	if e != nil {
		t.Fatal(e)
	}
	st, e := os.Stat(path)
	if e != nil || st.Mode().Perm() != 0600 {
		t.Fatal("permissions")
	}
	s.Subject = "account"
	s.Client = "client"
	s.Tokens = tokens{Access: "old", Refresh: "initial", Scope: scopes, ID: "retained"}
	old := client.Transport
	defer func() { client.Transport = old }()
	client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != issuer+"/api/accounts/oauth/token" || r.FormValue("client_id") != "client" || r.FormValue("resource") != resource || r.Form.Has("scope") || r.FormValue("refresh_token") != "initial" {
			t.Fatal("form")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"access_token":"new","refresh_token":"rotated","token_type":"Bearer","expires_in":3600}`))}, nil
	})
	if e = s.exchange(context.Background(), path, "", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {s.Tokens.Refresh}}); e != nil {
		t.Fatal(e)
	}
	next, e := load(path)
	if e != nil || next.Host != s.Host || next.Tokens.Refresh != "rotated" || next.Tokens.ID != "retained" || next.authorized() != nil {
		t.Fatal("rotation")
	}
	next.Tokens.Scope = "openid"
	if next.authorized() == nil {
		t.Fatal("missing permission")
	}
}
