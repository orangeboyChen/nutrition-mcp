package diary

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionRestartAndFailure(t *testing.T) {
	calls := 0
	cfg := Config{Username: "demo", Password: "test", SessionDB: filepath.Join(t.TempDir(), "private", "session.db")}
	cfg.HTTPClient = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		body := sample
		status := 200
		switch calls {
		case 1, 4:
			if r.URL.Path != loginPath {
				t.Fatal("expected login")
			}
			body = `{"code":0,"data":{"token":"test-session","user":{"user_key":"test-key"}}}`
		case 2, 3, 5:
			if r.URL.Path != Endpoint || r.Header.Get("Token") != "test-session" || r.Header.Get("User-Key") != "test-key" {
				t.Fatal("missing session")
			}
			if calls != 2 {
				status = 503
			}
		default:
			t.Fatal("extra request")
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	for i := range 3 {
		c, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if i == 2 {
			if c.login.current != nil {
				t.Fatal("failed session persisted")
			}
		} else {
			_, err = c.Day(context.Background(), "2026-01-02")
			if (err != nil) != (i == 1) {
				t.Fatal("wrong read result")
			}
			if i == 1 && c.login.current != nil {
				t.Fatal("failed session in memory")
			}
		}
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 5 {
		t.Fatal("wrong number of requests")
	}
}
