package diary

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
)

func TestHeaderConfig(t *testing.T) {
	cfg := Config{Username: "demo", Password: "test"}
	c, err := New(cfg)
	if err != nil || c.headers.Get("User-Agent") != userAgent || c.headers.Get("Device-Token") != "" {
		t.Fatal("defaults")
	}
	for _, raw := range []string{"null", "[]", "{", `{"Accept":42}`, `{"Accept":"a","accept":"b"}`, `{"User-Agent":"private-x\r\ny"}`, `{"Device-Token":null}`, `{}{}`} {
		cfg.HeadersJSON = raw
		if _, err := New(cfg); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal("invalid configuration")
		}
	}
	for _, name := range []string{"tOkEn", "Cookie", "Authorization", "Host", "Content-Length", "Sign", "Connection"} {
		cfg.HeadersJSON = `{"` + name + `":"private-x"}`
		if _, err := New(cfg); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal("reserved header")
		}
	}
	cfg.HeadersJSON = `{"Device-Token":"fixture"}`
	c, err = New(cfg)
	if err != nil || c.headers.Get("Device-Token") != "fixture" {
		t.Fatal("JSON device")
	}
	cfg.DeviceToken = "bad\nvalue"
	if _, err := New(cfg); err == nil {
		t.Fatal("invalid device")
	}
}

func TestFixedHeadersAndRefresh(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	defer slog.SetDefault(old)
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	calls := 0
	transport := roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Device-Token") != "private-device" || r.Header.Get("User-Agent") != "private-agent" || r.Header.Get("App-Version") == "" || r.Header.Get("Anonymous-Token") != "private-anon" {
			t.Fatal("merge")
		}
		body := sample
		switch calls {
		case 1, 3:
			var b map[string]string
			if r.Header.Get("Token") != "" || json.NewDecoder(r.Body).Decode(&b) != nil || b["app_key"] != "fixture" {
				t.Fatal("login")
			}
			mac := hmac.New(sha1.New, []byte(appSecret))
			mac.Write([]byte("fixture" + b["context_params"]))
			raw, err := base64.StdEncoding.DecodeString(b["context_params"])
			var ctx map[string]string
			expectedKey := ""
			if calls == 3 {
				expectedKey = "key-private-first"
			}
			if err != nil || json.Unmarshal(raw, &ctx) != nil || ctx["user_key"] != expectedKey || ctx["device_token"] != "private-device" || ctx["token"] != "" || b["sign"] != base64.StdEncoding.EncodeToString(mac.Sum(nil)) {
				t.Fatal("signed context")
			}
			body = `{"code":0,"data":{"token":"private-first","user":{"user_key":"key-private-first"}}}`
			if calls == 3 {
				body = `{"code":0,"data":{"token":"private-next","user":{"user_key":"key-private-next"}}}`
			}
		case 2:
			if r.Header.Get("Token") != "private-first" {
				t.Fatal("initial session")
			}
			body = `{"code":700}`
		case 4:
			if r.Header.Get("Token") != "private-next" {
				t.Fatal("refresh")
			}
		default:
			t.Fatal("extra request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	c, err := New(Config{Username: "demo", Password: "test", DeviceToken: "private-device", HeadersJSON: `{"device-token":"fallback","user-agent":"private-agent","Anonymous-Token":"private-anon","App-Key":"fixture"}`, HTTPClient: &http.Client{Transport: transport}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Day(context.Background(), "2026-01-02")
	if err != nil || calls != 4 || strings.Contains(logs.String(), "private-") {
		t.Fatal("refresh or redaction")
	}
}
