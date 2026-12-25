package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/orangeboyChen/nutrition-mcp/internal/diary"
)

type fakeReader struct {
	mu    sync.Mutex
	dates []string
	fail  string
}

func (f *fakeReader) SearchFoods(_ context.Context, a diary.SearchArgs) (diary.SearchResult, error) {
	return diary.SearchResult{Foods: []diary.Match{{Code: "demo", Name: "Example"}}}, nil
}
func (f *fakeReader) FoodInfo(_ context.Context, a diary.InfoArgs) (diary.FoodInfo, error) {
	return diary.FoodInfo{Code: a.Code, Name: "Example"}, nil
}
func (f *fakeReader) FoodDetail(_ context.Context, a diary.DetailArgs) (diary.FoodDetail, error) {
	return diary.FoodDetail{Food: diary.CatalogFood{Code: a.Code, Name: "Example"}, Nutrients: map[string][]diary.NutrientEntry{}}, nil
}
func (f *fakeReader) CreateDietRecord(_ context.Context, a diary.CreateArgs) (diary.Change, error) {
	if !a.Confirmed {
		return diary.Change{}, errors.New("confirmation required")
	}
	return diary.Change{ID: "99", Verified: true}, nil
}
func (f *fakeReader) DeleteDietRecord(_ context.Context, a diary.DeleteArgs) (diary.Change, error) {
	if !a.Confirmed {
		return diary.Change{}, errors.New("confirmation required")
	}
	return diary.Change{ID: a.ID, Verified: true}, nil
}
func (f *fakeReader) Status() diary.Status { return diary.Status{State: "unchecked"} }
func (f *fakeReader) Day(_ context.Context, date string) (diary.Day, error) {
	if _, err := diary.ParseDate(date); err != nil {
		return diary.Day{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dates = append(f.dates, date)
	if date == f.fail {
		return diary.Day{}, errors.New("upstream_error")
	}
	return diary.Day{Date: date, Meals: []diary.Meal{{Type: "breakfast", Foods: []diary.Food{{Name: "Sample food"}}}, {Type: "lunch", Foods: []diary.Food{}}}, Nutrients: map[string]diary.Nutrient{}, Completeness: "recorded_items_only"}, nil
}

func connect(t *testing.T, reader Reader) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	a, b := mcp.NewInMemoryTransports()
	s, err := New(reader, "Asia/Shanghai").Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	c, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func call(t *testing.T, s *mcp.ClientSession, name string, args any) *mcp.CallToolResult {
	t.Helper()
	result, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestMCPToolContract(t *testing.T) {
	f := &fakeReader{}
	s := connect(t, f)
	list, err := s.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"create_diet_record": true, "delete_diet_record": true, "get_food_info": true, "get_food_detail": true, "search_foods": true, "get_diet_records": true, "get_daily_nutrition": true, "get_nutrition_history": true, "get_connection_status": true}
	if len(list.Tools) != len(want) {
		t.Fatal("unexpected tool count")
	}
	for _, tool := range list.Tools {
		if strings.HasSuffix(tool.Name, "_diet_record") && (tool.Annotations.DestructiveHint == nil || !*tool.Annotations.DestructiveHint || tool.Annotations.IdempotentHint) {
			t.Fatal("wrong write annotations")
		}
		write := tool.Name == "create_diet_record" || tool.Name == "delete_diet_record"
		if !want[tool.Name] || tool.Annotations == nil || tool.Annotations.ReadOnlyHint == write || tool.InputSchema == nil || tool.OutputSchema == nil {
			t.Fatal("unexpected tool schema or permission")
		}
	}
	r := call(t, s, "get_diet_records", map[string]any{"date": "2026-01-02", "meal": "breakfast"})
	if r.IsError {
		t.Fatal("diary call failed")
	}
	b, _ := json.Marshal(r.StructuredContent)
	var day diary.Day
	if json.Unmarshal(b, &day) != nil || len(day.Meals) != 1 || day.Meals[0].Type != "breakfast" {
		t.Fatal("meal filter failed")
	}
	if !call(t, s, "get_diet_records", map[string]any{"date": "2026-02-31"}).IsError {
		t.Fatal("invalid calendar date accepted")
	}
	if !call(t, s, "get_diet_records", map[string]any{"date": "2026-01-02", "meal": "unknown"}).IsError {
		t.Fatal("unknown meal accepted")
	}
	if call(t, s, "get_daily_nutrition", map[string]any{"date": "2026-01-02"}).IsError {
		t.Fatal("nutrition call failed")
	}
	before := len(f.dates)
	if call(t, s, "get_connection_status", map[string]any{}).IsError || len(f.dates) != before {
		t.Fatal("local status queried upstream")
	}
	if call(t, s, "get_connection_status", map[string]any{"check_upstream": true}).IsError {
		t.Fatal("status verification failed")
	}
}

func TestHistoryBoundsAndFailure(t *testing.T) {
	f := &fakeReader{fail: "2026-01-02"}
	s := connect(t, f)
	for _, args := range []map[string]any{
		{"start_date": "2026-01-03", "end_date": "2026-01-01"},
		{"start_date": "2026-01-01", "end_date": "2026-02-01"},
		{"start_date": "2026-01-01", "end_date": "2026-01-03"},
	} {
		if !call(t, s, "get_nutrition_history", args).IsError {
			t.Fatal("accepted invalid or incomplete history")
		}
	}
	r := call(t, s, "get_nutrition_history", map[string]any{"start_date": "2026-01-03", "end_date": "2026-01-04"})
	if r.IsError {
		t.Fatal("valid history failed")
	}
	b, _ := json.Marshal(r.StructuredContent)
	var out History
	if json.Unmarshal(b, &out) != nil || !out.Complete || len(out.Days) != 2 {
		t.Fatal("history result is wrong")
	}
}

func TestHTTPAuthenticationAndHealth(t *testing.T) {
	s := New(&fakeReader{}, "Asia/Shanghai")
	if _, err := HTTP(s, ""); err == nil {
		t.Fatal("HTTP accepted missing bearer")
	}
	h, err := HTTP(s, "synthetic-mcp-key")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		path, key, origin string
		want              int
	}{
		{"/healthz", "", "", 204}, {"/mcp", "", "", 401}, {"/mcp", "Bearer wrong", "", 401},
		{"/mcp", "Bearer synthetic-mcp-key", "https://untrusted.example", 403},
	} {
		r := httptest.NewRequest(http.MethodGet, test.path, nil)
		r.Header.Set("Authorization", test.key)
		r.Header.Set("Origin", test.origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != test.want {
			t.Fatalf("%s returned %d", test.path, w.Code)
		}
	}
	// Test a full Streamable HTTP initialize/list/call exchange through bearer middleware.
	cs := connectHTTP(t, h)
	if _, err := cs.ListTools(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string]any{"search_foods": map[string]any{"query": "example"}, "get_food_info": map[string]any{"food_code": "demo", "food_type": 1, "custom_id": 0}, "get_food_detail": map[string]any{"food_code": "demo"}} {
		res := call(t, cs, name, args)
		buf, _ := json.Marshal(res.StructuredContent)
		if res.IsError || !strings.Contains(string(buf), `"food_code":"demo"`) {
			t.Fatalf("HTTP %s failed: %s", name, res.Content)
		}
	}
	for name, args := range map[string]map[string]any{
		"create_diet_record": {"date": "2026-01-02", "meal": "lunch", "food_code": "demo", "food_name": "Example", "food_unit_id": 0, "unit_name": "g", "amount": 2},
		"delete_diet_record": {"date": "2026-01-02", "meal": "lunch", "record_id": "99"},
	} {
		args["confirmed"] = false
		if !call(t, cs, name, args).IsError {
			t.Fatal("unconfirmed write")
		}
		args["confirmed"] = true
		result := call(t, cs, name, args)
		encoded, _ := json.Marshal(result.StructuredContent)
		if result.IsError || !strings.Contains(string(encoded), `"verified":true`) {
			t.Fatal("HTTP write contract failed")
		}
	}
	result := call(t, cs, "get_diet_records", map[string]any{"date": "2026-01-02"})
	if result.IsError {
		t.Fatal("authenticated MCP call failed")
	}
	encoded, _ := json.Marshal(result)
	if strings.Contains(string(encoded), "synthetic-mcp-key") {
		t.Fatal("bearer leaked")
	}
}

func connectHTTP(t *testing.T, h http.Handler) *mcp.ClientSession {
	t.Helper()
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	hc := ts.Client()
	hc.Transport = authTransport{base: hc.Transport}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "http-test", Version: "1"}, nil).Connect(ctx, &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", HTTPClient: hc}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

type authTransport struct{ base http.RoundTripper }

func (a authTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header = r.Header.Clone()
	r.Header.Set("Authorization", "Bearer synthetic-mcp-key")
	return a.base.RoundTrip(r)
}
