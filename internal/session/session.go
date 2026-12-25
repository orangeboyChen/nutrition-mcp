// Package session loads an existing account session without performing login.
package session

import (
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"
)

type Source func() (string, error)

var ErrUnavailable = errors.New("session unavailable; import a current login token")

func Valid(token string) bool {
	if token == "" || len(token) > 16384 {
		return false
	}
	for _, c := range token {
		if c <= 32 || c == 127 {
			return false
		}
	}
	return true
}

func Static(token string) Source {
	return func() (string, error) {
		if !Valid(token) {
			return "", ErrUnavailable
		}
		return token, nil
	}
}

// File rereads the mounted secret on every request, allowing token rotation.
func File(path string) Source {
	return func() (string, error) {
		f, err := os.Open(path)
		if err != nil {
			return "", ErrUnavailable
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, 16386))
		if err != nil || len(b) > 16385 {
			return "", ErrUnavailable
		}
		token := strings.TrimSpace(string(b))
		if !Valid(token) {
			return "", ErrUnavailable
		}
		return token, nil
	}
}

var requestLine = regexp.MustCompile(`(?m)^(GET|POST)\s+(\S+)\s+HTTP/\S+\r?$`)

// FromStream reads an existing session from a local text capture. It never
// decodes login request bodies, submits credentials, or reproduces signatures.
func FromStream(data []byte, expectedHost string) (string, error) {
	s := string(data)
	parts := strings.SplitN(s, "2. 响应内容 Response:", 2)
	if len(parts) != 2 {
		return "", errors.New("unsupported Stream capture format")
	}
	m := requestLine.FindStringSubmatch(parts[0])
	if len(m) != 3 {
		return "", errors.New("captured request line missing")
	}
	u, err := url.Parse(m[2])
	if err != nil || u.IsAbs() || u.Host != "" {
		return "", errors.New("unexpected capture URL")
	}
	headers := map[string]string{}
	for _, line := range strings.Split(parts[0], "\n") {
		k, v, ok := strings.Cut(line, ":")
		if ok {
			headers[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
		}
	}
	if !strings.EqualFold(headers["host"], expectedHost) {
		return "", errors.New("capture host does not match upstream")
	}
	var token string
	switch {
	case m[1] == "GET" && u.Path == "/app-interface/v1/record/eating_and_sport_detail":
		token = headers["token"]
		if token == "" {
			token = u.Query().Get("token")
		}
	case m[1] == "POST" && u.Path == "/app-interface/v1/account/password_login":
		for _, line := range strings.Split(parts[1], "\n") {
			if !strings.HasPrefix(strings.TrimSpace(line), "{") {
				continue
			}
			var response struct {
				Code *int `json:"code"`
				Data struct {
					Token string `json:"token"`
				} `json:"data"`
			}
			if json.Unmarshal([]byte(line), &response) != nil || response.Code == nil || *response.Code != 0 {
				return "", errors.New("captured login response did not succeed")
			}
			token = response.Data.Token
			break
		}
	default:
		return "", errors.New("unsupported captured endpoint")
	}
	if !Valid(token) {
		return "", ErrUnavailable
	}
	return token, nil
}

func WriteNew(path, token string) error {
	if !Valid(token) {
		return ErrUnavailable
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errors.New("cannot create session file; choose a new private path")
	}
	defer f.Close()
	if _, err := f.WriteString(token + "\n"); err != nil {
		return errors.New("cannot write session file")
	}
	return f.Sync()
}
