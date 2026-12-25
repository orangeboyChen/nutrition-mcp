package diary

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/orangeboyChen/nutrition-mcp/internal/session"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const sample = `{"code":0,"data":{"record_on":"2026-01-02","eating_calories":120.5,"eating_list":{"breakfast":{"total_calories":120.5,"eating_items":[{"id":17,"food_name":"Sample oats","code":"sample","record_on":"2026-01-02","amount":1.5,"unit_name":"cup","calory":100},{"id":"18","food_name":"Sample fruit","amount":25,"unit_name":"克","calory":20.5}]},"dinner":{"total_calories":0,"eating_items":[]},"sport":{"eating_items":[{"food_name":"must-not-be-food"}]}},"nutrients":{"protein":{"intake":null,"max":20,"percent":0.2},"fat":{"intake":0}},"marketing":{"secret":"must-not-be-returned"},"token":"must-not-be-returned"}}`

func newTestClient(t *testing.T, fn roundTrip) *Client {
	t.Helper()
	c, err := New(Config{BaseURL: "https://diary.example", Token: session.Static("synthetic-session-token"), HTTPClient: &http.Client{Transport: fn}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRequestAndNormalization(t *testing.T) {
	c := newTestClient(t, func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Host != "diary.example" || r.URL.Path != Endpoint || r.URL.Query().Get("record_on") != "2026-01-02" {
			t.Fatal("unexpected request")
		}
		if len(r.URL.Query()) != 1 || r.Header.Get("Token") != "synthetic-session-token" || r.Header.Get("Cookie") != "" {
			t.Fatal("credential placement is incorrect")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(sample)), Header: make(http.Header)}, nil
	})
	day, err := c.Day(context.Background(), "2026-01-02")
	if err != nil {
		t.Fatal(err)
	}
	if len(day.Meals) != 2 || len(day.Meals[0].Foods) != 2 {
		t.Fatal("wrong meal or food count")
	}
	foods := day.Meals[0].Foods
	if foods[0].WeightGrams != nil || *foods[0].Amount != 1.5 || foods[0].Unit != "cup" {
		t.Fatal("original quantity was changed")
	}
	if foods[1].WeightGrams == nil || *foods[1].WeightGrams != 25 || foods[1].ID != "18" {
		t.Fatal("gram or ID mapping failed")
	}
	if day.Nutrients["protein"].Intake != nil || day.Nutrients["fat"].Intake == nil || *day.Nutrients["fat"].Intake != 0 {
		t.Fatal("missing nutrient was confused with zero")
	}
	if _, ok := day.Nutrients["carbohydrate"]; ok {
		t.Fatal("invented missing nutrient")
	}
	if day.Nutrients["fat"].Unit != nil {
		t.Fatal("invented nutrient unit")
	}
	if c.Status().State != "connected" || c.Status().LastSuccess == nil {
		t.Fatal("successful connection not tracked")
	}
}

func TestFailuresDoNotLeakResponseOrSession(t *testing.T) {
	for _, test := range []struct {
		name       string
		status     int
		body, want string
	}{
		{"auth", 401, "synthetic-session-token", "reauthorization_required"},
		{"business-auth", 200, `{"errors":[{"code":700,"message":"synthetic-session-token"}]}`, "reauthorization_required"},
		{"forbidden", 403, "private user data", "access_denied"},
		{"rate", 429, "private user data", "rate_limited"},
		{"html", 200, "private user data", "invalid_response"},
		{"shape", 200, `{"code":0,"data":{"record_on":"2026-01-03","eating_list":{}}}`, "unexpected_response_schema"},
		{"null", 200, `{"code":0,"data":null}`, "unexpected_response_schema"},
		{"no-code", 200, `{"data":{}}`, "invalid_response"},
		{"oversized", 200, strings.Repeat("x", maxResponse+1), "response_too_large"},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := newTestClient(t, func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: test.status, Body: io.NopCloser(strings.NewReader(test.body))}, nil
			})
			_, err := c.Day(context.Background(), "2026-01-02")
			var api *Error
			if !errors.As(err, &api) || api.Kind != test.want {
				t.Fatalf("wrong failure: %v", err)
			}
			if strings.Contains(err.Error(), "synthetic-session-token") || strings.Contains(err.Error(), "private user data") {
				t.Fatal("private data leaked")
			}
		})
	}
}

func TestTransportErrorsAndConcurrency(t *testing.T) {
	c := newTestClient(t, func(*http.Request) (*http.Response, error) {
		return nil, errors.New("synthetic-session-token private payload")
	})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Go(func() {
			_, err := c.Day(context.Background(), "2026-01-02")
			if err == nil || strings.Contains(err.Error(), "synthetic") {
				t.Error("unsafe transport error")
			}
			_ = c.Status()
		})
	}
	wg.Wait()
	if _, err := c.Day(context.Background(), "2026-02-31"); err == nil {
		t.Fatal("accepted invalid date")
	}
}

func TestConfigAndRedirectSafety(t *testing.T) {
	for _, url := range []string{"http://diary.example", "https://token@diary.example", "https://diary.example?token=secret", "https://diary.example/other"} {
		if _, err := ParseBase(url); err == nil {
			t.Fatal("accepted unsafe origin")
		}
	}
	c := newTestClient(t, func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"https://other.example/"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	_, err := c.Day(context.Background(), "2026-01-02")
	var api *Error
	if !errors.As(err, &api) || api.Kind != "redirect_refused" {
		t.Fatalf("redirect was not refused: %v", err)
	}
	if _, err := New(Config{BaseURL: "https://diary.example", Token: session.Static("x"), TimeZone: "invalid"}); err == nil {
		t.Fatal("accepted invalid zone")
	}
}
