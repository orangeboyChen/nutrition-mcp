package diary

import (
	"encoding/json"
	"strings"
	"time"
)

type Food struct {
	TimeType         *int     `json:"time_type,omitempty"`
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Code             string   `json:"food_code,omitempty"`
	FoodType         *int     `json:"food_type,omitempty"`
	CustomID         *int64   `json:"custom_id,omitempty"`
	FoodUnitID       *int64   `json:"food_unit_id,omitempty"`
	Date             string   `json:"date"`
	Amount           *float64 `json:"amount"`
	Unit             string   `json:"unit"`
	WeightGrams      *float64 `json:"weight_g,omitempty"`
	ReportedCalories *float64 `json:"reported_calories"`
}

type Meal struct {
	itemsPresent     bool
	Type             string   `json:"type"`
	ReportedCalories *float64 `json:"reported_calories"`
	Foods            []Food   `json:"foods"`
}

type Nutrient struct {
	Intake           *float64 `json:"intake"`
	ReportedMax      *float64 `json:"reported_max"`
	ReportedFraction *float64 `json:"reported_fraction"`
	Unit             *string  `json:"unit"`
}

type Day struct {
	Date             string              `json:"date"`
	TimeZone         string              `json:"time_zone"`
	FetchedAt        time.Time           `json:"fetched_at"`
	Meals            []Meal              `json:"meals"`
	ReportedCalories *float64            `json:"reported_calories"`
	Nutrients        map[string]Nutrient `json:"nutrients"`
	Completeness     string              `json:"completeness"`
}

type rawDay struct {
	Date     string   `json:"record_on"`
	Calories *float64 `json:"eating_calories"`
	Meals    map[string]struct {
		Calories *float64 `json:"total_calories"`
		Foods    []struct {
			TimeType   *int            `json:"time_type"`
			ID         json.RawMessage `json:"id"`
			Name       string          `json:"food_name"`
			Code       string          `json:"code"`
			FoodType   *int            `json:"food_type"`
			CustomID   *int64          `json:"custom_id"`
			FoodUnitID *int64          `json:"food_unit_id"`
			Date       string          `json:"record_on"`
			Amount     *float64        `json:"amount"`
			Unit       string          `json:"unit_name"`
			Calories   *float64        `json:"calory"`
		} `json:"eating_items"`
	} `json:"eating_list"`
	Nutrients map[string]struct {
		Intake   *float64 `json:"intake"`
		Max      *float64 `json:"max"`
		Fraction *float64 `json:"percent"`
	} `json:"nutrients"`
}

// The grouping identifies a meal even when its item list is empty. Preserve
// each row's original time_type separately, including unrecognized numbers.
// Dinner has no verified numeric mapping. Zero disables writes.
var mealKeys = []struct {
	raw, name string
	timeType  int
}{
	{"breakfast", "breakfast", 1}, {"snack_breakfast", "morning_snack", 6},
	{"lunch", "lunch", 2}, {"snack_lunch", "afternoon_snack", 7},
	{"dinner", "dinner", 0}, {"snack_supper", "evening_snack", 8}, {"snack", "snack", 0},
}

func MealValid(name string) bool {
	if name == "" {
		return true
	}
	for _, m := range mealKeys {
		if m.name == name {
			return true
		}
	}
	return false
}

func normalize(raw rawDay, zone string, now time.Time) Day {
	out := Day{Date: raw.Date, TimeZone: zone, FetchedAt: now.UTC(), Meals: []Meal{},
		ReportedCalories: raw.Calories, Nutrients: map[string]Nutrient{}, Completeness: "recorded_items_only"}
	for _, key := range mealKeys {
		m, exists := raw.Meals[key.raw]
		if !exists {
			continue
		}
		meal := Meal{itemsPresent: m.Foods != nil, Type: key.name, ReportedCalories: m.Calories, Foods: []Food{}}
		for _, f := range m.Foods {
			id := string(f.ID)
			if strings.HasPrefix(id, `"`) {
				_ = json.Unmarshal(f.ID, &id)
			}
			date := f.Date
			if date == "" {
				date = raw.Date
			}
			food := Food{TimeType: f.TimeType, ID: id, Name: f.Name, Code: f.Code, FoodType: f.FoodType, CustomID: f.CustomID, FoodUnitID: f.FoodUnitID, Date: date, Amount: f.Amount, Unit: f.Unit, ReportedCalories: f.Calories}
			if f.Unit == "克" || f.Unit == "g" {
				food.WeightGrams = f.Amount
			}
			meal.Foods = append(meal.Foods, food)
		}
		out.Meals = append(out.Meals, meal)
	}
	for _, name := range []string{"protein", "fat", "carbohydrate"} {
		if n, ok := raw.Nutrients[name]; ok {
			out.Nutrients[name] = Nutrient{Intake: n.Intake, ReportedMax: n.Max, ReportedFraction: n.Fraction}
		}
	}
	return out
}
