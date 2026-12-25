package diary

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	searchPath = "/meta-interface/v1/search/fastSearch"
	infoPath   = "/meta-interface/v1/food/foodInfo"
	detailPath = "/meta-interface/v1/food/detail"
)

var foodCode = regexp.MustCompile("^[A-Za-z0-9_-]{1,160}$")

var schemaError = &Error{Kind: "unexpected_response_schema", HTTPStatus: 200}

type SearchArgs struct {
	Query string `json:"query" jsonschema:"Single food keyword, up to 80 characters"`
}

type Match struct {
	Code   string `json:"food_code"`
	Name   string `json:"name"`
	Brand  string `json:"certified_brand_name,omitempty"`
	Liquid *bool  `json:"is_liquid"`
}

type SearchResult struct {
	Foods []Match `json:"foods"`
}

func (c *Client) SearchFoods(ctx context.Context, a SearchArgs) (SearchResult, error) {
	keyword := strings.TrimSpace(a.Query)
	if !utf8.ValidString(keyword) || keyword == "" || utf8.RuneCountInString(keyword) > 80 || strings.IndexFunc(keyword, unicode.IsControl) >= 0 {
		return SearchResult{}, errors.New("invalid food keyword")
	}
	// The upstream uses a source label and returns no paging cursor.
	params := url.Values{"q": {keyword}, "page_from": {"record_diet"}}
	return readSession(ctx, c, func(active *session) (SearchResult, error) {
		data, err := c.get(ctx, active, searchPath, params)
		if err != nil {
			return SearchResult{}, err
		}
		var raw struct {
			List []struct {
				Code   string `json:"code"`
				Name   string `json:"name"`
				Brand  string `json:"certified_brand_name"`
				Liquid *bool  `json:"is_liquid"`
			} `json:"list"`
		}
		if json.Unmarshal(data, &raw) != nil || raw.List == nil {
			return SearchResult{}, schemaError
		}
		out := SearchResult{Foods: []Match{}}
		for _, item := range raw.List {
			if !foodCode.MatchString(item.Code) || item.Name == "" {
				return SearchResult{}, schemaError
			}
			out.Foods = append(out.Foods, Match{Code: item.Code, Name: item.Name, Brand: item.Brand, Liquid: item.Liquid})
		}
		return out, nil
	})
}

type InfoArgs struct {
	Code     string `json:"food_code" jsonschema:"Food code from search or diary, never the diary record ID"`
	FoodType *int   `json:"food_type,omitempty" jsonschema:"Numeric diary food type, defaults to 1 for catalog foods"`
	CustomID *int64 `json:"custom_id,omitempty" jsonschema:"Use with the corresponding diary food type and code"`
}

type Unit struct {
	ID        *int64   `json:"food_unit_id"`
	Name      string   `json:"unit_name,omitempty"`
	Weight    *float64 `json:"weight"`
	EatWeight *float64 `json:"eat_weight"`
	Default   *bool    `json:"is_default,omitempty"`
	Amount    *float64 `json:"amount,omitempty"`
	Calories  *float64 `json:"calory,omitempty"`
}

// Unit prices and quantities may arrive as quoted numbers or placeholders.
func (u *Unit) UnmarshalJSON(data []byte) error {
	type fields Unit
	var wire struct {
		fields
		Amount   json.RawMessage `json:"amount"`
		Calories json.RawMessage `json:"calory"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*u = Unit(wire.fields)
	u.Amount = optionalNumber(wire.Amount)
	u.Calories = optionalNumber(wire.Calories)
	return nil
}

func optionalNumber(raw []byte) *float64 {
	var n json.Number
	if json.Unmarshal(raw, &n) != nil || n == "" {
		return nil
	}
	v, err := n.Float64()
	if err != nil {
		return nil
	}
	return &v
}

type NutrientValue struct {
	Key   string  `json:"prop,omitempty"`
	Name  string  `json:"name,omitempty"`
	Value *string `json:"value"`
	Unit  *string `json:"unit"`
}

type FoodInfo struct {
	Calories       *float64        `json:"calory"`
	CaloriesKJ     *float64        `json:"calory_kj"`
	Protein        *float64        `json:"protein"`
	Fat            *float64        `json:"fat"`
	Carbohydrate   *float64        `json:"carbohydrate"`
	Reference      *Unit           `json:"reference_unit,omitempty"`
	Code           string          `json:"food_code"`
	Name           string          `json:"name"`
	FoodType       *int            `json:"food_type"`
	CustomID       *int64          `json:"custom_id"`
	Brand          string          `json:"brand,omitempty"`
	CertifiedBrand string          `json:"certified_brand_name,omitempty"`
	Liquid         *bool           `json:"is_liquid"`
	Weight         *float64        `json:"weight"`
	EatWeight      *float64        `json:"eat_weight"`
	Units          []Unit          `json:"units,omitempty"`
	Nutrition      []NutrientValue `json:"nutrition,omitempty"`
}

func (c *Client) FoodInfo(ctx context.Context, a InfoArgs) (FoodInfo, error) {
	kind, custom := 1, int64(0)
	if a.FoodType != nil {
		kind = *a.FoodType
	}
	if a.CustomID != nil {
		custom = *a.CustomID
	}
	if !foodCode.MatchString(a.Code) || kind < 0 || custom < 0 || (custom > 0 && a.FoodType == nil) {
		return FoodInfo{}, errors.New("invalid food code, type or custom ID")
	}
	params := url.Values{"food_type": {strconv.Itoa(kind)}, "custom_id": {strconv.FormatInt(custom, 10)}, "food_code": {a.Code}}
	return readSession(ctx, c, func(active *session) (FoodInfo, error) {
		data, err := c.get(ctx, active, infoPath, params)
		if err != nil {
			return FoodInfo{}, err
		}
		var info FoodInfo
		if json.Unmarshal(data, &info) != nil || info.Code != a.Code || info.Name == "" || (info.CustomID != nil && *info.CustomID != custom) || (info.FoodType != nil && *info.FoodType != kind) {
			return FoodInfo{}, schemaError
		}
		// Derive a labeled reference only from an explicit single-gram option.
		if info.Weight != nil && *info.Weight > 0 && info.EatWeight != nil && *info.EatWeight > 0 {
			for _, u := range info.Units {
				if (u.Name == "克" || u.Name == "g") && u.Weight != nil && *u.Weight == 1 && u.Amount != nil && *u.Amount == 1 {
					info.Reference = &Unit{Name: u.Name, Weight: info.Weight, EatWeight: info.EatWeight}
					break
				}
			}
		}
		for i := range info.Nutrition {
			n := &info.Nutrition[i]
			n.Value = measurement(n.Value)
			n.Unit = nonempty(n.Unit)
		}
		return info, nil
	})
}

func nonempty(s *string) *string {
	if s == nil || strings.TrimSpace(*s) == "" {
		return nil
	}
	return s
}

func measurement(s *string) *string {
	if nonempty(s) == nil || !json.Valid([]byte(*s)) {
		return nil
	}
	var n json.Number
	if json.Unmarshal([]byte(*s), &n) != nil || n == "" {
		return nil
	}
	return s
}
