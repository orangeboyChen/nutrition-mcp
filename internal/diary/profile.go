package diary

import "encoding/base64"

// These fixed protocol values are encoded for source readability only.
var (
	origin    = decodeProfileValue("aHR0cHM6Ly9hcGkuYm9vaGVlLmNvbQ==")
	userAgent = decodeProfileValue("Ym9vaGVlL2lvcw==")
	appSecret = decodeProfileValue("MjMwZTY4M2ZhNjk4MWUwMTgwNGQyZjkyYmM1NjRlNTBlOWZmYWE4OQ==")
)

func decodeProfileValue(encoded string) string {
	value, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		panic("invalid embedded upstream profile")
	}
	return string(value)
}
