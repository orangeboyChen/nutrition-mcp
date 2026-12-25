package diary

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
)

type DetailArgs struct {
	Code string `json:"food_code" jsonschema:"Catalog food code from search or diary, not a record ID"`
}

type NutrientEntry struct {
	Key      string   `json:"name_en,omitempty"`
	Name     string   `json:"name,omitempty"`
	Value    *string  `json:"value"`
	Unit     *string  `json:"unit"`
	UnitName *string  `json:"unit_name"`
	NRV      *float64 `json:"nrv"`
	Visible  *bool    `json:"is_showing"`
}

type CatalogFood struct {
	Code      string `json:"food_code"`
	Name      string `json:"name"`
	CatalogID *int64 `json:"catalog_id"`
	Brand     string `json:"certified_brand_name,omitempty"`
	Liquid    *bool  `json:"is_liquid"`
}

type FoodDetail struct {
	Reference       *Unit                      `json:"reference_unit,omitempty"`
	Food            CatalogFood                `json:"food"`
	Units           []Unit                     `json:"units,omitempty"`
	Nutrients       map[string][]NutrientEntry `json:"nutrients"`
	EnergyFractions map[string]*float64        `json:"energy_fractions,omitempty"`
}

func (c *Client) FoodDetail(ctx context.Context, a DetailArgs) (FoodDetail, error) {
	if !foodCode.MatchString(a.Code) {
		return FoodDetail{}, errors.New("invalid food code")
	}
	return readSession(ctx, c, func(active *session) (FoodDetail, error) {
		data, err := c.get(ctx, active, detailPath, url.Values{"food_code": {a.Code}})
		if err != nil {
			return FoodDetail{}, err
		}
		return parseDetail(data, a.Code)
	})
}

func parseDetail(data []byte, code string) (FoodDetail, error) {
	var raw struct {
		Food struct {
			Code   string `json:"code"`
			Name   string `json:"name"`
			ID     *int64 `json:"id"`
			Brand  string `json:"certified_brand_name"`
			Liquid *bool  `json:"is_liquid"`
		} `json:"food"`
		Profile struct {
			Nutrition struct {
				Section struct {
					Values    map[string][]NutrientEntry `json:"values"`
					Units     []Unit                     `json:"units"`
					Fractions map[string]*float64        `json:"energy_fractions"`
				} `json:"nutrients_section"`
			} `json:"nutritional_profile"`
		} `json:"Profile"`
	}
	if json.Unmarshal(data, &raw) != nil || raw.Food.Code != code || raw.Food.Name == "" {
		return FoodDetail{}, schemaError
	}
	f := raw.Food
	section := raw.Profile.Nutrition.Section
	out := FoodDetail{Food: CatalogFood{Code: f.Code, Name: f.Name, CatalogID: f.ID, Brand: f.Brand, Liquid: f.Liquid}, Units: section.Units, Nutrients: map[string][]NutrientEntry{}, EnergyFractions: map[string]*float64{}}
	// Keep the explicit standard weight option distinct from alternate servings.
	for _, u := range section.Units {
		if u.ID != nil && *u.ID == 0 && u.Weight != nil && *u.Weight > 0 && (u.Name == "克" || u.Name == "g") {
			out.Reference = &u
			break
		}
	}
	for _, group := range []string{"main", "vitamin", "minerals", "other"} {
		entries := section.Values[group]
		if entries == nil {
			continue
		}
		for i := range entries {
			n := &entries[i]
			n.Value = measurement(n.Value)
			n.Unit = nonempty(n.Unit)
			n.UnitName = nonempty(n.UnitName)
		}
		out.Nutrients[group] = entries
	}
	for _, k := range []string{"protein", "fat", "carbohydrate"} {
		if v := section.Fractions[k]; v != nil {
			out.EnergyFractions[k] = v
		}
	}
	return out, nil
}
