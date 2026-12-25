package diary

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

func configureHeaders(h http.Header, cfg Config) error {
	if cfg.HeadersJSON != "" {
		invalid := errors.New("UPSTREAM_HEADERS_JSON requires unique supported header names and nonempty string values")
		dec := json.NewDecoder(strings.NewReader(cfg.HeadersJSON))
		start, err := dec.Token()
		if err != nil || start != json.Delim('{') || !json.Valid([]byte(cfg.HeadersJSON)) {
			return invalid
		}
		seen := make(map[string]bool)
		for dec.More() {
			field, err := dec.Token()
			if err != nil {
				return invalid
			}
			name := http.CanonicalHeaderKey(field.(string))
			var value string
			if seen[name] || dec.Decode(&value) != nil || !validValue(value) {
				return invalid
			}
			switch name {
			case "Anonymous-Token", "Device-Token":
			default:
				if h.Get(name) == "" {
					return invalid
				}
			}
			seen[name] = true
			h.Set(name, value)
		}
	}
	if cfg.DeviceToken != "" {
		if !validValue(cfg.DeviceToken) {
			return errors.New("invalid UPSTREAM_DEVICE_TOKEN")
		}
		h.Set("Device-Token", cfg.DeviceToken)
	}
	return nil
}

func validValue(value string) bool {
	return value != "" && strings.TrimSpace(value) == value && !strings.ContainsFunc(value, func(r rune) bool { return r < 32 || r == 127 })
}
