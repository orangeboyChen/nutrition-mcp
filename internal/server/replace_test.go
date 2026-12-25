package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/orangeboyChen/nutrition-mcp/internal/diary"
)

type mockUpstream func(*http.Request) (*http.Response, error)

func (f mockUpstream) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestReplaceServingOverHTTP(t *testing.T) {
	var posts atomic.Int32
	upstream := mockUpstream(func(r *http.Request) (*http.Response, error) {
		var data string
		switch r.URL.Path {
		case "/app-interface/v1/account/password_login":
			data = `{"token":"example-token","user":{"user_key":"example-key"}}`
		case "/meta-interface/v1/food/foodInfo":
			data = `{"food_code":"test-fruit","name":"Fruit","food_type":1,"custom_id":0,"units":[{"food_unit_id":9,"unit_name":"slice","amount":"1","calory":"25"}]}`
		case "/meta-interface/v1/food/detail":
			data = `{"food":{"id":80,"code":"test-fruit","name":"Fruit"}}`
		case diary.Endpoint:
			amount := "1.5"
			if posts.Load() > 0 {
				amount = "1"
			}
			data = fmt.Sprintf(`{"record_on":"2026-01-02","eating_list":{"lunch":{"eating_items":[{"id":912,"code":"test-fruit","unit_name":"slice","food_unit_id":9,"amount":%s,"time_type":2}]},"dinner":{"eating_items":[{"id":913,"code":"test-fruit","unit_name":"slice","food_unit_id":9,"amount":1,"time_type":3}]}}}`, amount)
		case "/meta-interface/v1/eating/eating":
			var body map[string]any
			if posts.Add(1) != 1 || r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil || body["amount"] != float64(1) || body["calory"] != float64(25) || body["time_type"] != float64(2) {
				return nil, fmt.Errorf("unexpected write")
			}
			data = `{"eat":{"id":912,"record_on":"2026-01-02","time_type":2,"food_code":"test-fruit","amount":1,"unit_id":9,"unit_name":"slice"}}`
		default:
			return nil, fmt.Errorf("unexpected endpoint")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":0,"data":` + data + `}`))}, nil
	})
	c, err := diary.New(diary.Config{Username: "test", Password: "fixture", HTTPClient: &http.Client{Transport: upstream}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	handler, err := HTTP(New(c, "Asia/Shanghai"), "synthetic-mcp-key")
	if err != nil {
		t.Fatal(err)
	}
	cs := connectHTTP(t, handler)
	args := map[string]any{"date": "2026-01-02", "meal": "lunch", "food_code": "test-fruit", "food_name": "Fruit", "food_unit_id": 9, "unit_name": "slice", "amount": 1, "confirmed": true}
	const tool = "create_diet_record"
	if !call(t, cs, tool, args).IsError {
		t.Fatal("addition replaced a serving")
	}
	args["replace_record_id"] = "913"
	if !call(t, cs, tool, args).IsError {
		t.Fatal("wrong meal accepted")
	}
	args["replace_record_id"] = "912"
	args["confirmed"] = false
	if !call(t, cs, tool, args).IsError || posts.Load() != 0 {
		t.Fatal("unsafe write")
	}
	args["confirmed"] = true
	for _, action := range []string{"updated", "unchanged"} {
		result := call(t, cs, tool, args)
		b, err := json.Marshal(result.StructuredContent)
		var change diary.Change
		if result.IsError || err != nil || json.Unmarshal(b, &change) != nil || !change.Verified || change.Action != action || change.ID != "912" || posts.Load() != 1 {
			t.Fatalf("failed %s contract: %v", action, result.Content)
		}
	}
}
