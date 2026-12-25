package diary

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
)

func reply(data string) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":0,"data":` + data + `}`))}, nil
}

const fixtureInfo = `{"food_code":"demo-oats","name":"Example","food_type":1,"custom_id":0,"weight":100,"eat_weight":100,"units":[{"food_unit_id":12,"unit_name":"bowl","amount":"2","calory":"85.5","weight":50},{"food_unit_id":0,"unit_name":"g","weight":1,"amount":"1","calory":"0.85"}],"nutrition":[{"prop":"protein","value":"0","unit":"g"},{"prop":"gi","value":"--","unit":""}]}`
const fixtureDetail = `{"food":{"id":77,"code":"demo-oats","name":"Example"},"Profile":{"nutritional_profile":{"nutrients_section":{"values":{"main":[{"name_en":"protein","value":"0","unit":"g","is_showing":true}],"vitamin":[{"name_en":"example","value":"--"}],"minerals":[{"name_en":"iron","unit_name":"milligrams","value":"2.3","unit":"mg","nrv":12}]},"energy_fractions":{"fat":0.25},"units":[{"unit_name":"g","weight":100,"eat_weight":100,"food_unit_id":0}]}}},"tips":"private-payload"}`

func TestCatalog(t *testing.T) {
	ctx := context.Background()
	calls := 0
	c := newTestClient(t, func(r *http.Request) (*http.Response, error) {
		calls++
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Scheme+"://"+r.URL.Host != origin || q.Has("token") || r.Header.Get("Token") == "" || r.Header.Get("User-Key") == "" {
			t.Fatal("unsafe request")
		}
		switch r.URL.Path {
		case searchPath:
			if q.Get("q") != "测试 &+#" || q.Get("page_from") != "record_diet" || len(q) != 2 {
				t.Fatal("search encoding")
			}
			return reply(`{"list":[{"code":"demo-oats","name":"Example","is_favorite":true,"token":"private-payload"}]}`)
		case infoPath:
			if q.Get("food_code") != "demo-oats" || q.Get("food_type") != "1" || q.Get("custom_id") != "0" {
				t.Fatal("wrong selector")
			}
			return reply(fixtureInfo)
		case detailPath:
			if q.Get("food_code") != "demo-oats" || len(q) != 1 {
				t.Fatal("wrong detail code")
			}
			return reply(fixtureDetail)
		}
		t.Fatal("wrong endpoint")
		return nil, nil
	})
	found, err := c.SearchFoods(ctx, SearchArgs{Query: "  测试 &+#  "})
	if err != nil || len(found.Foods) != 1 || found.Foods[0].Code != "demo-oats" {
		t.Fatal("search")
	}
	code := found.Foods[0].Code
	info, err := c.FoodInfo(ctx, InfoArgs{Code: code})
	if err != nil || info.Reference == nil || *info.Reference.Weight != 100 || len(info.Units) != 2 || *info.Units[0].Calories != 85.5 || *info.Units[1].ID != 0 || *info.Nutrition[0].Value != "0" || info.Nutrition[1].Value != nil || info.Nutrition[1].Unit != nil {
		t.Fatal("serving or unknown")
	}
	detail, err := c.FoodDetail(ctx, DetailArgs{Code: code})
	if err != nil || detail.Reference == nil || len(detail.Nutrients["minerals"]) != 1 || *detail.Nutrients["minerals"][0].Unit != "mg" || detail.Nutrients["vitamin"][0].Value != nil || *detail.Units[0].Weight != 100 || *detail.EnergyFractions["fat"] != 0.25 {
		t.Fatal("nutrients")
	}
	for _, out := range []any{found, info, detail} {
		raw, err := json.Marshal(out)
		if err != nil || strings.Contains(string(raw), "private-payload") || strings.Contains(string(raw), "is_favorite") {
			t.Fatal("private fields escaped")
		}
	}
	for _, q := range []string{"  ", strings.Repeat("长", 81), "x\ny"} {
		if _, err := c.SearchFoods(ctx, SearchArgs{Query: q}); err == nil {
			t.Fatal("bad query")
		}
	}
	for _, code := range []string{"", "../", "?token=bad", strings.Repeat("x", 161)} {
		if _, err := c.FoodDetail(ctx, DetailArgs{Code: code}); err == nil {
			t.Fatal("bad code")
		}
	}
	custom := int64(7)
	if _, err := c.FoodInfo(ctx, InfoArgs{Code: code, CustomID: &custom}); err == nil || calls != 3 {
		t.Fatal("unexpected lookup")
	}
}

func TestSearchRefreshAndRedaction(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	defer slog.SetDefault(old)
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	calls := 0
	c := newTestClient(t, func(r *http.Request) (*http.Response, error) {
		calls++
		switch calls {
		case 1:
			return &http.Response{StatusCode: 401, Body: http.NoBody}, nil
		case 2:
			if r.URL.Path != loginPath {
				t.Fatal("expected refresh")
			}
			return reply(`{"token":"fresh-secret","user":{"user_key":"fresh-key"}}`)
		case 3:
			if r.Header.Get("Token") != "fresh-secret" || r.Header.Get("User-Key") != "fresh-key" {
				t.Fatal("stale session")
			}
			return nil, errors.New("private-query fresh-secret fresh-key")
		}
		t.Fatal("excess requests")
		return nil, nil
	})
	_, err := c.SearchFoods(context.Background(), SearchArgs{Query: "private-query"})
	if err == nil || calls != 3 || c.login.current != nil {
		t.Fatal("retry limit")
	}
	for _, secret := range []string{"private-query", "fresh-secret", "fresh-key", "?q="} {
		if strings.Contains(logs.String()+err.Error(), secret) {
			t.Fatal("leaked request")
		}
	}
}

func TestCatalogMissingAndInvalid(t *testing.T) {
	var u Unit
	if json.Unmarshal([]byte(`{"amount":"--","calory":null}`), &u) != nil || u.Amount != nil || u.Calories != nil {
		t.Fatal("placeholder treated as a price")
	}
	if json.Unmarshal([]byte(`{"amount":1,"calory":"0"}`), &u) != nil || u.Amount == nil || u.Calories == nil || *u.Calories != 0 {
		t.Fatal("zero lost")
	}
	ctx := context.Background()
	calls := 0
	c := newTestClient(t, func(r *http.Request) (*http.Response, error) {
		calls++
		switch r.URL.Path {
		case searchPath:
			return reply(`{"list":[]}`)
		case infoPath:
			if r.URL.Query().Get("food_type") != "42" || r.URL.Query().Get("custom_id") != "55" {
				t.Fatal("lost selector")
			}
			return reply(`{"food_type":42,"custom_id":55,"food_code":"test","name":"Optional"}`)
		case detailPath:
			return reply(`{"food":{"name":"Optional","code":"test"}}`)
		}
		t.Fatal("unexpected endpoint")
		return nil, nil
	})
	if result, err := c.SearchFoods(ctx, SearchArgs{Query: "miss"}); err != nil || result.Foods == nil || len(result.Foods) > 0 {
		t.Fatal("empty search")
	}
	kind, custom := 42, int64(55)
	info, err := c.FoodInfo(ctx, InfoArgs{Code: "test", FoodType: &kind, CustomID: &custom})
	if err != nil || info.Reference != nil || info.Calories != nil || info.Units != nil || info.Nutrition != nil {
		t.Fatal("absent fields filled")
	}
	detail, err := c.FoodDetail(ctx, DetailArgs{Code: "test"})
	if err != nil || len(detail.Nutrients) != 0 || detail.Reference != nil || calls != 3 {
		t.Fatal("unexpected nutrient data")
	}
	if _, err := parseDetail([]byte(fixtureDetail), "different"); err == nil {
		t.Fatal("wrong catalog item")
	}
}
