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

	bolt "go.etcd.io/bbolt"
)

const loginPath = "/app-interface/v1/account/password_login"

type loginState struct {
	username, password string
	mu                 sync.Mutex
	account            [32]byte
	current            *session
	db                 *bolt.DB
	lastFailure        error
	retryAfter         time.Time
}

func (c *Client) accessSession(ctx context.Context, rejected *session) (*session, error) {
	s := &c.login
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current != nil && s.current != rejected {
		return s.current, nil
	}
	if time.Now().Before(s.retryAfter) {
		return nil, s.lastFailure
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	start := time.Now()
	slog.Info("starting password login", "refresh", rejected != nil)
	var key string
	if rejected != nil {
		key = rejected.UserKey
		if err := s.replace(nil); err != nil {
			return nil, err
		}
	}
	next, err := c.passwordLogin(ctx, key)
	if err != nil {
		slog.Error("password login failed", "error", err, "duration", time.Since(start))

		if ctx.Err() == nil {
			s.lastFailure = err
			s.retryAfter = time.Now().Add(30 * time.Second)
		}
		return nil, err
	}
	if err := s.replace(next); err != nil {
		return nil, err
	}
	slog.Info("password login succeeded", "duration", time.Since(start))
	return next, nil
}

func (c *Client) passwordLogin(ctx context.Context, userKey string) (*session, error) {
	params := struct {
		Password    string `json:"password"`
		UserKey     string `json:"user_key"`
		Login       string `json:"login"`
		Token       string `json:"token"`
		DeviceToken string `json:"device_token"`
	}{c.login.password, userKey, c.login.username, "", c.headers.Get("Device-Token")}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(params); err != nil {
		return nil, errors.New("cannot encode login context")
	}
	encoded := base64.StdEncoding.EncodeToString(bytes.TrimSuffix(buf.Bytes(), []byte("\n")))
	key := c.headers.Get("App-Key")
	mac := hmac.New(sha1.New, []byte(appSecret))
	mac.Write([]byte(key + encoded))
	body, err := json.Marshal(map[string]string{"app_key": key, "context_params": encoded, "sign": base64.StdEncoding.EncodeToString(mac.Sum(nil))})
	if err != nil {
		return nil, errors.New("cannot encode login request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+loginPath, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("invalid login request")
	}
	req.Header = c.headers.Clone()
	data, err := c.request(req)
	if err != nil {
		return nil, err
	}
	var result struct {
		Token string `json:"token"`
		User  struct {
			Key string `json:"user_key"`
		} `json:"user"`
	}
	if json.Unmarshal(data, &result) != nil || !validToken(result.Token) {
		return nil, &Error{Kind: "invalid_login_token", HTTPStatus: 200}
	}
	if !validToken(result.User.Key) {
		return nil, &Error{Kind: "invalid_login_user_key", HTTPStatus: 200}
	}
	return &session{Token: result.Token, UserKey: result.User.Key}, nil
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
