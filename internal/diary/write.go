package diary

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
)

const (
	createPath = "/meta-interface/v1/eating/eating"
	deletePath = "/meta-interface/v1/eating/delEating"
)

var errWriteUncertain = errors.New("write outcome uncertain; check get_diet_records before any further write")

type CreateArgs struct {
	Date      string  `json:"date" jsonschema:"YYYY-MM-DD"`
	Meal      string  `json:"meal" jsonschema:"breakfast, lunch, morning_snack, afternoon_snack or evening_snack"`
	Code      string  `json:"food_code"`
	Name      string  `json:"food_name" jsonschema:"Exact name confirmed from get_food_info"`
	UnitID    int64   `json:"food_unit_id" jsonschema:"Exact serving ID from get_food_info, including zero when listed"`
	UnitName  string  `json:"unit_name" jsonschema:"Exact confirmed unit name"`
	Amount    float64 `json:"amount" jsonschema:"Positive quantity in the selected unit"`
	Confirmed bool    `json:"confirmed" jsonschema:"Only true after explicit user confirmation of the date, meal, food and quantity with unit"`
}

type DeleteArgs struct {
	Date      string `json:"date" jsonschema:"YYYY-MM-DD"`
	Meal      string `json:"meal" jsonschema:"Verified meal from get_diet_records; dinner and generic snack are read-only"`
	ID        string `json:"record_id" jsonschema:"One diary item id from get_diet_records, never a food code"`
	Confirmed bool   `json:"confirmed" jsonschema:"Only true after explicit user confirmation of date, meal, food and record ID"`
}

type Change struct {
	Date     string `json:"date"`
	Meal     string `json:"meal"`
	ID       string `json:"record_id"`
	Verified bool   `json:"verified"`
}

func mealType(name string) int {
	// Zero denotes an unverified mapping. Never send it to the upstream.
	for _, m := range mealKeys {
		if m.name == name {
			return m.timeType
		}
	}
	return 0
}

func (c *Client) readMeal(ctx context.Context, date, meal string) ([]Food, error) {
	day, err := c.Day(ctx, date)
	if err != nil {
		return nil, err
	}
	for _, m := range day.Meals {
		if m.Type == meal {
			if !m.itemsPresent {
				return nil, schemaError
			}
			for _, f := range m.Foods {
				if f.Date != date || f.ID == "" || (f.TimeType != nil && mealType(meal) != 0 && *f.TimeType != mealType(meal)) {
					return nil, schemaError
				}
			}
			return m.Foods, nil
		}
	}
	return nil, schemaError
}

func sameServing(f Food, a CreateArgs) bool {
	return f.Code == a.Code && f.Amount != nil && *f.Amount == a.Amount && f.Unit == a.UnitName && (f.FoodUnitID == nil || *f.FoodUnitID == a.UnitID)
}

func servingCalories(info FoodInfo, a CreateArgs) (float64, error) {
	var selected *Unit
	for i := range info.Units {
		u := &info.Units[i]
		if u.ID != nil && *u.ID == a.UnitID && u.Name == a.UnitName {
			if selected != nil {
				return 0, errors.New("ambiguous serving")
			}
			selected = u
		}
	}
	if selected == nil || selected.Amount == nil || *selected.Amount <= 0 || selected.Calories == nil || *selected.Calories < 0 {
		return 0, errors.New("missing serving quantity or calories")
	}
	calories := *selected.Calories * a.Amount / *selected.Amount
	if math.IsNaN(calories) || math.IsInf(calories, 0) {
		return 0, errors.New("invalid calculated calories")
	}
	return calories, nil
}

func (c *Client) CreateDietRecord(ctx context.Context, a CreateArgs) (Change, error) {
	if !a.Confirmed {
		return Change{}, errors.New("explicit confirmation required")
	}
	if _, err := ParseDate(a.Date); err != nil {
		return Change{}, err
	}
	if mealType(a.Meal) == 0 {
		return Change{}, errors.New("meal has no verified write time_type")
	}
	if !foodCode.MatchString(a.Code) || strings.TrimSpace(a.Name) == "" || strings.TrimSpace(a.UnitName) == "" || a.UnitID < 0 || a.Amount <= 0 || math.IsNaN(a.Amount) || math.IsInf(a.Amount, 0) {
		return Change{}, errors.New("invalid meal, food, serving or quantity")
	}
	c.writes.Lock()
	defer c.writes.Unlock()
	info, err := c.FoodInfo(ctx, InfoArgs{Code: a.Code})
	if err != nil {
		return Change{}, err
	}
	if info.Name != a.Name || info.FoodType == nil || *info.FoodType != 1 || info.CustomID == nil || *info.CustomID != 0 {
		return Change{}, errors.New("confirm the current catalog food before adding")
	}
	calories, err := servingCalories(info, a)
	if err != nil {
		return Change{}, err
	}
	detail, err := c.FoodDetail(ctx, DetailArgs{Code: a.Code})
	if err != nil {
		return Change{}, err
	}
	id := detail.Food.CatalogID
	if id == nil || *id <= 0 {
		return Change{}, errors.New("missing catalog identifier")
	}
	before, err := c.readMeal(ctx, a.Date, a.Meal)
	if err != nil {
		return Change{}, err
	}
	for _, f := range before {
		if sameServing(f, a) {
			return Change{}, errors.New("matching serving already recorded; check the diary")
		}
	}
	payload := map[string]any{
		"record_on":   a.Date,
		"time_type":   mealType(a.Meal),
		"amount":      a.Amount,
		"food_name":   info.Name,
		"food_code":   a.Code,
		"record_from": "MCP",
		"food_type":   *info.FoodType,
		"custom_id":   *id,
		"unit_id":     a.UnitID,
		"unit_name":   a.UnitName,
		"calory":      calories,
	}
	data, err := c.postOnce(ctx, createPath, payload)
	if err != nil && !errors.Is(err, errWriteUncertain) {
		return Change{}, err
	}
	var response struct {
		Eat struct {
			ID   int64  `json:"id"`
			Date string `json:"record_on"`
			Type int    `json:"time_type"`
			Code string `json:"food_code"`
		} `json:"eat"`
	}
	after, readErr := c.readMeal(ctx, a.Date, a.Meal)
	if readErr != nil || json.Unmarshal(data, &response) != nil || response.Eat.ID <= 0 || response.Eat.Date != a.Date || response.Eat.Type != mealType(a.Meal) || response.Eat.Code != a.Code {
		return Change{}, errWriteUncertain
	}
	recordID := strconv.FormatInt(response.Eat.ID, 10)
	for _, f := range before {
		if f.ID == recordID {
			return Change{}, errWriteUncertain
		}
	}
	for _, f := range after {
		if f.ID == recordID && f.FoodUnitID != nil && sameServing(f, a) {
			return Change{Date: a.Date, Meal: a.Meal, ID: recordID, Verified: true}, nil
		}
	}
	return Change{}, errWriteUncertain
}

func (c *Client) DeleteDietRecord(ctx context.Context, a DeleteArgs) (Change, error) {
	if !a.Confirmed {
		return Change{}, errors.New("explicit confirmation required")
	}
	if _, err := ParseDate(a.Date); err != nil {
		return Change{}, err
	}
	id, err := strconv.ParseInt(a.ID, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != a.ID || mealType(a.Meal) == 0 {
		return Change{}, errors.New("invalid meal or record ID")
	}
	c.writes.Lock()
	defer c.writes.Unlock()
	before, err := c.readMeal(ctx, a.Date, a.Meal)
	if err != nil {
		return Change{}, err
	}
	found := 0
	for _, f := range before {
		if f.ID == a.ID {
			found++
		}
	}
	if found != 1 {
		return Change{}, errors.New("record ID not uniquely present in the requested meal")
	}
	_, err = c.postOnce(ctx, deletePath, map[string]any{"record_on": a.Date, "ids": []int64{id}})
	if err != nil && !errors.Is(err, errWriteUncertain) {
		return Change{}, err
	}
	after, readErr := c.readMeal(ctx, a.Date, a.Meal)
	if readErr != nil || err != nil {
		return Change{}, errWriteUncertain
	}
	for _, f := range after {
		if f.ID == a.ID {
			return Change{}, errWriteUncertain
		}
	}
	return Change{Date: a.Date, Meal: a.Meal, ID: a.ID, Verified: true}, nil
}

// Only an explicit authentication rejection permits replay. Never pass a
// mutation through the general read retry loop.
func (c *Client) postOnce(ctx context.Context, path string, payload map[string]any) (json.RawMessage, error) {
	active, err := c.accessSession(ctx, nil)
	if err != nil {
		return nil, err
	}
	for attempt := 0; attempt < 2; attempt++ {
		payload["token"] = active.Token
		body, err := json.Marshal(payload)
		if err != nil {
			return nil, errors.New("invalid write payload")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+path, bytes.NewReader(body))
		if err != nil {
			return nil, errors.New("invalid write request")
		}
		// A write body must never be replayed by a redirect or a transport retry.
		req.GetBody = nil
		req.Header = c.headers.Clone()
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Token", active.Token)
		req.Header.Set("User-Key", active.UserKey)
		data, err := c.request(req)
		if err == nil {
			return data, nil
		}
		var api *Error
		if !errors.As(err, &api) || api.Kind != "reauthorization_required" {
			return nil, errWriteUncertain
		}
		if attempt == 1 {
			if clearErr := c.discard(active); clearErr != nil {
				return nil, clearErr
			}
			return nil, err
		}
		active, err = c.accessSession(ctx, active)
		if err != nil {
			return nil, err
		}
	}
	return nil, errWriteUncertain
}
