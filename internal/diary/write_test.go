package diary

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func exampleCreate() CreateArgs {
	return CreateArgs{Date: "2026-01-02", Meal: "lunch", Code: "demo-oats", Name: "Example", Amount: 3, UnitID: 12, UnitName: "bowl", Confirmed: true}
}

const entry = `{"id":555,"code":"demo-oats","food_name":"Example","amount":3,"food_unit_id":12,"unit_name":"bowl","food_type":1,"custom_id":0}`

func snapshot(group, rows string) (*http.Response, error) {
	return reply(fmt.Sprintf(`{"record_on":"2026-01-02","eating_list":{"%s":{"eating_items":[%s]}}}`, group, rows))
}

func typedEntry(kind int) string {
	return fmt.Sprintf(`{"time_type":%d,%s`, kind, entry[1:])
}

func TestCreateMeals(t *testing.T) {
	for _, test := range []struct {
		name, raw string
		kind      int
	}{
		{"breakfast", "breakfast", 1}, {"lunch", "lunch", 2}, {"dinner", "dinner", 3},
		{"morning_snack", "snack_breakfast", 6}, {"afternoon_snack", "snack_lunch", 7}, {"evening_snack", "snack_supper", 8},
	} {
		t.Run(test.name, func(t *testing.T) {
			writes, reads := 0, 0
			c := newTestClient(t, func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case infoPath:
					return reply(fixtureInfo)
				case detailPath:
					return reply(fixtureDetail)
				case Endpoint:
					reads++
					if writes == 0 {
						return snapshot(test.raw, "")
					}
					return snapshot(test.raw, typedEntry(test.kind))
				case createPath:
					writes++
					var payload map[string]any
					if r.Method != "POST" || r.URL.RawQuery != "" || r.Header.Get("Token") == "" || json.NewDecoder(r.Body).Decode(&payload) != nil || payload["token"] != r.Header.Get("Token") || payload["time_type"] != float64(test.kind) || payload["unit_id"] != float64(12) || payload["calory"] != 128.25 || payload["amount"] != float64(3) || payload["custom_id"] != float64(77) || payload["record_on"] != "2026-01-02" || len(payload) != 12 {
						t.Fatal("incorrect write")
					}
					return reply(fmt.Sprintf(`{"eat":{"id":555,"time_type":%d,"food_code":"demo-oats","record_on":"2026-01-02"}}`, test.kind))
				}
				t.Fatal("unexpected endpoint")
				return nil, nil
			})
			a := exampleCreate()
			a.Meal = test.name
			change, err := c.CreateDietRecord(context.Background(), a)
			if err != nil || !change.Verified || change.ID != "555" || reads != 2 || writes != 1 {
				t.Fatal("unverified create")
			}
			if _, err = c.CreateDietRecord(context.Background(), a); err == nil || writes != 1 {
				t.Fatal("replayed duplicate")
			}
		})
	}
}

func TestGenericSnackIsReadOnly(t *testing.T) {
	ctx := context.Background()
	c := newTestClient(t, func(r *http.Request) (*http.Response, error) {
		t.Fatal("unverified meal must fail before network access")
		return nil, nil
	})
	a := exampleCreate()
	a.Meal = "snack"
	if _, err := c.CreateDietRecord(ctx, a); err == nil {
		t.Fatal("generic snack creation")
	}
	if _, err := c.DeleteDietRecord(ctx, DeleteArgs{Date: a.Date, Meal: a.Meal, ID: "555", Confirmed: true}); err == nil {
		t.Fatal("generic snack deletion")
	}
}

func TestWriteChecks(t *testing.T) {
	ctx := context.Background()
	c := newTestClient(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == infoPath {
			return reply(fixtureInfo)
		}
		t.Fatal("unexpected request")
		return nil, nil
	})
	for _, edit := range []func(*CreateArgs){
		func(a *CreateArgs) { a.Confirmed = false }, func(a *CreateArgs) { a.Date = "2026-02-31" }, func(a *CreateArgs) { a.Meal = "snack" }, func(a *CreateArgs) { a.Meal = "6" }, func(a *CreateArgs) { a.Amount = 0 }, func(a *CreateArgs) { a.Amount = -1 }, func(a *CreateArgs) { a.UnitID = -1 }, func(a *CreateArgs) { a.UnitID = 88 }, func(a *CreateArgs) { a.UnitName = "bag" }, func(a *CreateArgs) { a.Name = "other" },
	} {
		a := exampleCreate()
		edit(&a)
		if _, err := c.CreateDietRecord(ctx, a); err == nil {
			t.Fatal("invalid creation accepted")
		}
	}
	for _, id := range []string{"", "0001", "1,2", "demo-oats", "-2", "0", "1.1", "9999999999999999999999"} {
		if _, err := c.DeleteDietRecord(ctx, DeleteArgs{Date: "2026-01-02", Meal: "lunch", ID: id, Confirmed: true}); err == nil {
			t.Fatal("invalid delete")
		}
	}
	if _, err := c.DeleteDietRecord(ctx, DeleteArgs{Date: "2026-01-02", Meal: "lunch", ID: "555"}); err == nil {
		t.Fatal("missing confirmation")
	}
	var info FoodInfo
	if json.Unmarshal([]byte(fixtureInfo), &info) != nil {
		t.Fatal("fixture")
	}
	info.Units[0].Calories = nil
	if _, err := servingCalories(info, exampleCreate()); err == nil {
		t.Fatal("invented calories")
	}
}

func TestDeleteAndUnknownOutcome(t *testing.T) {
	for _, scenario := range []string{"ok", "missing", "timeout", "redirect", "unchanged", "wrong meal", "refresh", "rejected", "server error"} {
		t.Run(scenario, func(t *testing.T) {
			posts, reads, logins := 0, 0, 0
			c := newTestClient(t, func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case Endpoint:
					reads++
					if scenario == "wrong meal" {
						return snapshot("breakfast", entry)
					}
					if scenario == "missing" || (posts > 0 && scenario != "unchanged") {
						return snapshot("dinner", `{"id":888}`)
					}
					return snapshot("dinner", typedEntry(3)+`,{"id":888}`)
				case loginPath:
					logins++
					return reply(`{"token":"fresh","user":{"user_key":"next"}}`)
				case deletePath:
					posts++
					var payload struct {
						IDs   []int64 `json:"ids"`
						Token string  `json:"token"`
						Date  string  `json:"record_on"`
					}
					if r.Method != "POST" || r.URL.RawQuery != "" || json.NewDecoder(r.Body).Decode(&payload) != nil || len(payload.IDs) != 1 || payload.IDs[0] != 555 || payload.Date != "2026-01-02" || payload.Token != r.Header.Get("Token") || payload.Token == "" {
						t.Fatal("unsafe deletion")
					}
					switch scenario {
					case "timeout":
						return nil, errors.New("sensitive-network-failure")
					case "server error":
						return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
					case "redirect":
						return &http.Response{StatusCode: 307, Body: http.NoBody, Header: http.Header{"Location": {"https://other.example"}}}, nil
					case "refresh", "rejected":
						if posts == 1 || scenario == "rejected" {
							return &http.Response{StatusCode: 401, Body: http.NoBody}, nil
						}
						if payload.Token != "fresh" {
							t.Fatal("stale session")
						}
					}
					return reply("{}")
				}
				t.Fatal("unexpected request")
				return nil, nil
			})
			result, err := c.DeleteDietRecord(context.Background(), DeleteArgs{Date: "2026-01-02", Meal: "dinner", ID: "555", Confirmed: true})
			switch scenario {
			case "ok", "refresh":
				if err != nil || result.ID != "555" || !result.Verified || reads != 2 || posts != 1+logins || logins > 1 {
					t.Fatal("delete verification")
				}
			case "missing", "wrong meal":
				if err == nil || posts != 0 {
					t.Fatal("wrong target")
				}
			case "rejected":
				if err == nil || posts != 2 || logins != 1 || c.login.current != nil {
					t.Fatal("auth limit")
				}
			default:
				if !errors.Is(err, errWriteUncertain) || strings.Contains(err.Error(), "sensitive") || posts != 1 || reads != 2 || logins != 0 {
					t.Fatal("unsafe replay or failed reconciliation")
				}
			}
		})
	}
}

func TestUnknownMealTypePreserved(t *testing.T) {
	c := newTestClient(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != Endpoint {
			t.Fatal("unexpected write")
		}
		return snapshot("lunch", `{"id":91,"time_type":93,"code":"demo","food_type":9,"custom_id":44,"food_unit_id":32}`)
	})
	day, err := c.Day(context.Background(), "2026-01-02")
	if err != nil || len(day.Meals) != 1 || day.Meals[0].Type != "lunch" || len(day.Meals[0].Foods) != 1 {
		t.Fatal("unrecognized type hid record")
	}
	f := day.Meals[0].Foods[0]
	if f.TimeType == nil || *f.TimeType != 93 || f.ID != "91" || f.Code != "demo" || *f.FoodType != 9 || *f.CustomID != 44 || *f.FoodUnitID != 32 {
		t.Fatal("lost identifiers")
	}
	if _, err := c.DeleteDietRecord(context.Background(), DeleteArgs{Date: day.Date, Meal: "lunch", ID: f.ID, Confirmed: true}); err == nil {
		t.Fatal("unknown time type accepted")
	}
}

func TestCreateAmbiguousNeverReplays(t *testing.T) {
	for _, scenario := range []string{"timeout", "mismatch", "missing response", "no readback"} {
		t.Run(scenario, func(t *testing.T) {
			posts, reads := 0, 0
			c := newTestClient(t, func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case infoPath:
					return reply(fixtureInfo)
				case detailPath:
					return reply(fixtureDetail)
				case Endpoint:
					reads++
					if posts == 0 || scenario == "no readback" {
						return snapshot("lunch", "")
					}
					return snapshot("lunch", entry)
				case createPath:
					posts++
					switch scenario {
					case "timeout":
						return nil, context.DeadlineExceeded
					case "mismatch":
						return reply(`{"eat":{"id":555,"record_on":"2026-01-02","time_type":1,"food_code":"demo-oats"}}`)
					case "missing response":
						return reply("{}")
					}
					return reply(`{"eat":{"id":555,"record_on":"2026-01-02","time_type":2,"food_code":"demo-oats"}}`)
				}
				t.Fatal("unexpected refresh or endpoint")
				return nil, nil
			})
			_, err := c.CreateDietRecord(context.Background(), exampleCreate())
			if !errors.Is(err, errWriteUncertain) || posts != 1 || reads != 2 {
				t.Fatal("ambiguous creation repeated or reported as verified")
			}
		})
	}
}
