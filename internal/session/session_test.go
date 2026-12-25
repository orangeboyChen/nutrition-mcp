package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestImportOnlyExistingSession(t *testing.T) {
	for _, test := range []struct{ name, capture, want string }{
		{"diary", "1. 请求内容 Request:\nGET /app-interface/v1/record/eating_and_sport_detail?record_on=2026-01-02&token=sample-query-token HTTP/1.1\nHost: diary.example\nToken: sample-header-token\n\n2. 响应内容 Response:\n{}", "sample-header-token"},
		{"login", "1. 请求内容 Request:\nPOST /app-interface/v1/account/password_login HTTP/1.1\nHost: diary.example\n\n{\"password\":\"must-not-be-used\"}\n2. 响应内容 Response:\nHTTP/1.1 200 OK\n\n{\"code\":0,\"data\":{\"token\":\"new-sample-token\"}}", "new-sample-token"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := FromStream([]byte(test.capture), "diary.example")
			if err != nil || got != test.want {
				t.Fatalf("import failed: %v", err)
			}
			if _, err := FromStream([]byte(test.capture), "other.example"); err == nil {
				t.Fatal("accepted another host")
			}
		})
	}
}

func TestImportRejectsFailureAndOtherEndpoints(t *testing.T) {
	for _, capture := range []string{
		"1. 请求内容 Request:\nPOST /app-interface/v1/account/password_login HTTP/1.1\nHost: diary.example\n2. 响应内容 Response:\n{\"code\":401,\"data\":{\"token\":\"sample\"}}",
		"1. 请求内容 Request:\nPOST /write HTTP/1.1\nHost: diary.example\nToken: sample\n2. 响应内容 Response:\n{}",
	} {
		if _, err := FromStream([]byte(capture), "diary.example"); err == nil {
			t.Fatal("accepted unsupported or failed capture")
		}
	}
}

func TestFileRotationAndPrivateCreation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.token")
	if err := WriteNew(path, "first-sample-token"); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0600 {
		t.Fatal("session file is not private")
	}
	if err := WriteNew(path, "second-sample-token"); err == nil {
		t.Fatal("overwrote existing session")
	}
	source := File(path)
	if got, err := source(); err != nil || got != "first-sample-token" {
		t.Fatal("initial read failed")
	}
	if err := os.WriteFile(path, []byte("second-sample-token\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := source(); err != nil || got != "second-sample-token" {
		t.Fatal("rotation was not read")
	}
	for _, invalid := range []string{"", "token\r\nInjected: yes", strings.Repeat("x", 16385)} {
		if _, err := Static(invalid)(); err == nil {
			t.Fatal("accepted invalid token")
		}
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 17000)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := source(); err == nil {
		t.Fatal("accepted oversized secret")
	}
}
