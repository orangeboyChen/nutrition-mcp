package diary

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

const loginPath = "/app-interface/v1/account/password_login"

type loginState struct {
	username, password string
	mu                 sync.Mutex
	token              string
	lastFailure        error
	retryAfter         time.Time
}

func (c *Client) accessToken(ctx context.Context, rejected string) (string, error) {
	s := &c.login
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token != "" && s.token != rejected {
		return s.token, nil
	}
	if time.Now().Before(s.retryAfter) {
		return "", s.lastFailure
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	start := time.Now()
	slog.Info("starting password login", "refresh", rejected != "")
	token, err := c.passwordLogin(ctx)
	if err != nil {
		slog.Error("password login failed", "error", err, "duration", time.Since(start))
		s.token = ""
		if ctx.Err() == nil {
			s.lastFailure = err
			s.retryAfter = time.Now().Add(30 * time.Second)
		}
		return "", err
	}
	slog.Info("password login succeeded", "duration", time.Since(start))
	s.token = token
	return token, nil
}

func (c *Client) passwordLogin(ctx context.Context) (string, error) {
	params := struct {
		Password    string `json:"password"`
		UserKey     string `json:"user_key"`
		Login       string `json:"login"`
		Token       string `json:"token"`
		DeviceToken string `json:"device_token"`
	}{c.login.password, "", c.login.username, "", ""}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(params); err != nil {
		return "", errors.New("cannot encode login context")
	}
	encoded := base64.StdEncoding.EncodeToString(bytes.TrimSuffix(buf.Bytes(), []byte("\n")))
	key := c.headers.Get("App-Key")
	mac := hmac.New(sha1.New, []byte("230e683fa6981e01804d2f92bc564e50e9ffaa89"))
	mac.Write([]byte(key + encoded))
	body, err := json.Marshal(map[string]string{"app_key": key, "context_params": encoded, "sign": base64.StdEncoding.EncodeToString(mac.Sum(nil))})
	if err != nil {
		return "", errors.New("cannot encode login request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+loginPath, bytes.NewReader(body))
	if err != nil {
		return "", errors.New("invalid login request")
	}
	req.Header = c.headers.Clone()
	data, err := c.request(req)
	if err != nil {
		return "", err
	}
	var result struct {
		Token string `json:"token"`
	}
	if json.Unmarshal(data, &result) != nil || !validToken(result.Token) {
		return "", &Error{Kind: "invalid_login_token", HTTPStatus: 200}
	}
	return result.Token, nil
}
func validToken(token string) bool {
	if token == "" || len(token) > 16384 {
		return false
	}
	for _, c := range token {
		if c <= 32 || c >= 127 {
			return false
		}
	}
	return true
}
