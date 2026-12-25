package diary

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"
	"testing"
)

func TestServingIntent(t *testing.T) {
	old := strings.Replace(entry, `"amount":3`, `"amount":1.5`, 1)
	other := strings.ReplaceAll(entry, "555", "811")
	cup := strings.NewReplacer("bowl", "cup", `"food_unit_id":12`, `"food_unit_id":21`).Replace(other)
	unrelated := strings.ReplaceAll(other, "demo-oats", "demo-apple")
	newRow := strings.ReplaceAll(entry, "555", "901")
	const accepted = `{"eat":{"id":555,"time_type":2,"food_code":"demo-oats","record_on":"2026-01-02"}}`
	for _, tt := range []struct {
		name, target, before, after, action string
	}{
		{"additional is not replacement", "", old, "", ""},
		{"identical create blocked", "", entry, "", ""},
		{"wrong ID", "811", old, "", ""},
		{"missing target", "555", "", "", ""},
		{"target is another serving", "811", cup, "", ""},
		{"target is another food", "811", unrelated, "", ""},
		{"duplicate ID", "555", old + "," + old, "", ""},
		{"ambiguous same unit", "555", old + "," + other, "", ""},
		{"missing unit ID", "555", strings.Replace(old, `"food_unit_id":12,`, "", 1), "", ""},
		{"conflicting unit", "555", strings.Replace(old, "bowl", "cup", 1), "", ""},
		{"missing amount", "555", strings.Replace(old, "1.5", "null", 1), "", ""},
		{"custom food", "555", strings.Replace(old, `"food_type":1`, `"food_type":7`, 1), "", ""},
		{"wrong meal type", "555", typedEntry(1), "", ""},
		{"wrong day", "555", strings.Replace(old, "{", `{"record_on":"2026-01-01",`, 1), "", ""},
		{"already set", "555", entry, "", "unchanged"},
		{"same ID total", "555", old, entry, "updated"},
		{"other unit retained", "555", old + "," + cup, cup + "," + entry, "updated"},
		{"concurrent unrelated row", "555", old + "," + unrelated, entry, "updated"},
		{"new item with unrelated change", "", unrelated, entry + "," + strings.Replace(unrelated, "apple", "pear", 1), "created"},
		{"new serving in another unit", "", cup, cup + "," + entry, "created"},
		{"changed ID", "555", old, newRow, "uncertain"},
		{"conflicting receipt amount", "555", old, entry, "uncertain"},
		{"conflicting receipt unit", "555", old, entry, "uncertain"},
		{"different response ID", "555", old, entry, "uncertain"},
		{"modified other unit", "555", old + "," + cup, entry + "," + strings.Replace(cup, `"amount":3`, `"amount":4`, 1), "uncertain"},
		{"quantity mismatch", "555", old, old, "uncertain"},
		{"duplicate response ID", "555", old, entry + "," + entry, "uncertain"},
		{"racing matching row", "555", old, entry + "," + other, "uncertain"},
		{"unrelated ID reused", "", strings.ReplaceAll(entry, "demo-oats", "demo-apple"), entry, "uncertain"},
		{"unit converted", "", cup, entry, "uncertain"},
		{"wrong serving", "555", old, cup, "uncertain"},
		{"missing readback amount", "555", old, strings.Replace(entry, `"amount":3`, `"amount":null`, 1), "uncertain"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			posts, reads := 0, 0
			c := newTestClient(t, func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case infoPath:
					return reply(fixtureInfo)
				case detailPath:
					return reply(fixtureDetail)
				case Endpoint:
					reads++
					rows := tt.before
					if posts > 0 {
						rows = tt.after
					}
					return snapshot("lunch", rows)
				case createPath:
					posts++
					var payload map[string]any
					if json.NewDecoder(r.Body).Decode(&payload) != nil || payload["amount"] != float64(3) || payload["replace_record_id"] != nil || payload["id"] != nil {
						t.Fatal("wrong total or unsupported field")
					}
					switch tt.name {
					case "conflicting receipt amount":
						return reply(strings.Replace(accepted, `"id"`, `"amount":8,"id"`, 1))
					case "conflicting receipt unit":
						return reply(strings.Replace(accepted, `"id"`, `"unit_id":99,"id"`, 1))
					case "different response ID":
						return reply(strings.Replace(accepted, "555", "902", 1))
					}
					return reply(accepted)
				}
				t.Fatal("unexpected endpoint")
				return nil, nil
			})
			a := exampleCreate()
			if tt.target != "" {
				a.ReplaceRecordID = &tt.target
			}
			result, err := c.CreateDietRecord(context.Background(), a)
			switch tt.action {
			case "":
				if err == nil || posts != 0 || reads != 1 || result.Verified {
					t.Fatal("invalid precondition reached a write")
				}
			case "uncertain":
				if !errors.Is(err, errWriteUncertain) || posts != 1 || reads != 2 || result.Verified {
					t.Fatal("ambiguous response replayed or accepted")
				}
			default:
				wantPosts := 1
				if tt.action == "unchanged" {
					wantPosts = 0
				}
				if err != nil || result.Action != tt.action || result.ID != "555" || !result.Verified || reads != posts+1 || posts != wantPosts {
					t.Fatalf("unexpected outcome: %+v %v", result, err)
				}
			}
		})
	}
}

func TestReplaceValidationBeforeAccess(t *testing.T) {
	c := newTestClient(t, func(*http.Request) (*http.Response, error) {
		t.Fatal("invalid replacement reached upstream")
		return nil, nil
	})
	for _, id := range []string{"", " 1", "-1", "0", "01", "1,2", "demo", "9223372036854775808", "555"} {
		a := exampleCreate()
		a.ReplaceRecordID = &id
		a.Confirmed = id != "555"
		if _, err := c.CreateDietRecord(context.Background(), a); err == nil {
			t.Fatal("invalid replacement")
		}
	}
	var info FoodInfo
	if err := json.Unmarshal([]byte(fixtureInfo), &info); err != nil {
		t.Fatal(err)
	}
	a := exampleCreate()
	a.Amount = math.MaxFloat64
	if _, err := servingCalories(info, a); err == nil {
		t.Fatal("overflow")
	}
	info.Units = append(info.Units, info.Units[0])
	if _, err := servingCalories(info, exampleCreate()); err == nil {
		t.Fatal("duplicate unit")
	}
}

func TestReplaceRequiresCompleteInputs(t *testing.T) {
	for _, missing := range []string{"info", "detail", "catalog ID", "day", "meal", "items"} {
		t.Run(missing, func(t *testing.T) {
			c := newTestClient(t, func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case loginPath:
					return reply(`{"token":"fixture","user":{"user_key":"fixture-key"}}`)
				case infoPath:
					if missing != "info" {
						return reply(fixtureInfo)
					}
				case detailPath:
					if missing == "catalog ID" {
						return reply(`{"food":{"code":"demo-oats","name":"Example"}}`)
					}
					if missing != "detail" {
						return reply(fixtureDetail)
					}
				case Endpoint:
					if missing == "meal" {
						return snapshot("dinner", entry)
					}
					if missing == "items" {
						return reply(`{"record_on":"2026-01-02","eating_list":{"lunch":{"eating_items":null}}}`)
					}
				default:
					t.Fatal("unverified replacement attempted")
				}
				return nil, context.DeadlineExceeded
			})
			a := exampleCreate()
			id := "555"
			a.ReplaceRecordID = &id
			if _, err := c.CreateDietRecord(t.Context(), a); err == nil {
				t.Fatal("incomplete snapshot accepted")
			}
		})
	}
}
