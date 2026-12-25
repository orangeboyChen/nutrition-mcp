package diary

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const Endpoint = "/app-interface/v1/record/eating_and_sport_detail"
const maxResponse = 2 << 20

type Error struct {
	Kind       string
	HTTPStatus int
	Code       int
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s (HTTP %d, code %d)", e.Kind, e.HTTPStatus, e.Code)
}

type Status struct {
	State            string     `json:"state"`
	LastSuccess      *time.Time `json:"last_success,omitempty"`
	LastError        string     `json:"last_error,omitempty"`
	TokenExpiryKnown bool       `json:"token_expiry_known"`
}

type Config struct {
	Username, Password       string
	DeviceToken, HeadersJSON string
	SessionDB                string
	HTTPClient               *http.Client
}

type Client struct {
	writes     sync.Mutex
	login      loginState
	zone       string
	headers    http.Header
	http       *http.Client
	mu         sync.Mutex
	status     Status
	concurrent chan struct{}
}

func New(cfg Config) (*Client, error) {
	if strings.TrimSpace(cfg.Username) == "" || cfg.Password == "" {
		return nil, errors.New("UPSTREAM_USERNAME and UPSTREAM_PASSWORD are required")
	}
	h := http.Header{}
	h.Set("User-Agent", userAgent)
	h.Set("Os-Version", "27.3")
	h.Set("UserAgent", "Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148")
	h.Set("channel", "AppStore")
	h.Set("App-Device", "ios")
	h.Set("Phone-Model", "iPhone")
	h.Set("Utc-Offset", "28800")
	h.Set("Accept-Language", "zh-Hans-CN")
	h.Set("Phone-Platform", "iPhone 15 Pro")
	h.Set("Accept", "application/json")
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("App-Version", "15.12.1")
	h.Set("Phone-Device", "iPhone16,1")
	h.Set("App-Key", "one")
	if err := configureHeaders(h, cfg); err != nil {
		return nil, err
	}
	hc := &http.Client{Timeout: 15 * time.Second}
	if cfg.HTTPClient != nil {
		*hc = *cfg.HTTPClient
	}
	if hc.Timeout == 0 {
		hc.Timeout = 15 * time.Second
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client := &Client{login: loginState{username: cfg.Username, password: cfg.Password}, zone: "Asia/Shanghai", headers: h, http: hc, status: Status{State: "unchecked"}, concurrent: make(chan struct{}, 2)}
	if err := client.openStore(cfg.SessionDB); err != nil {
		return nil, err
	}
	return client, nil
}

func ParseDate(date string) (time.Time, error) {
	t, err := time.Parse("2006-01-02", date)
	if err != nil || t.Format("2006-01-02") != date {
		return time.Time{}, errors.New("invalid date; use YYYY-MM-DD")
	}
	return t, nil
}

func (c *Client) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.status
	if s.LastSuccess != nil {
		t := *s.LastSuccess
		s.LastSuccess = &t
	}
	return s
}

func (c *Client) setStatus(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil {
		now := time.Now().UTC()
		c.status.State = "connected"
		c.status.LastSuccess = &now
		c.status.LastError = ""
		return
	}
	c.status.State = "upstream_unavailable"
	c.status.LastError = "upstream_error"
	var api *Error
	if errors.As(err, &api) {
		c.status.LastError = api.Kind
		if api.Kind == "reauthorization_required" {
			c.status.State = api.Kind
		}
	}
}

func (c *Client) Day(ctx context.Context, date string) (day Day, err error) {
	if _, err = ParseDate(date); err != nil {
		slog.Warn("invalid diary date", "error", err)
		return day, err
	}
	return readSession(ctx, c, func(active *session) (Day, error) {
		data, err := c.get(ctx, active, Endpoint, url.Values{"record_on": {date}})
		if err != nil {
			return Day{}, err
		}
		var day Day
		var raw rawDay
		if json.Unmarshal(data, &raw) != nil || raw.Date != date || raw.Meals == nil {
			return day, &Error{Kind: "unexpected_response_schema", HTTPStatus: 200}
		}
		return normalize(raw, c.zone, time.Now()), nil
	})
}

func readSession[T any](ctx context.Context, c *Client, read func(*session) (T, error)) (result T, err error) {
	select {
	case c.concurrent <- struct{}{}:
		defer func() { <-c.concurrent }()
	case <-ctx.Done():
		slog.Warn("upstream query cancelled while waiting", "error", ctx.Err())
		return result, &Error{Kind: "request_cancelled"}
	}
	start := time.Now()
	defer func() {
		c.setStatus(err)
		if err != nil {
			slog.Error("upstream query failed", "error", err, "duration", time.Since(start))
		} else {
			slog.Info("upstream query succeeded", "duration", time.Since(start))
		}
	}()
	active, err := c.accessSession(ctx, nil)
	if err != nil {
		return result, err
	}
	result, err = read(active)
	if err == nil || ctx.Err() != nil {
		return result, err
	}
	active, err = c.accessSession(ctx, active)
	if err != nil {
		return result, err
	}
	result, err = read(active)
	if err != nil {
		if clearErr := c.discard(active); clearErr != nil {
			return result, clearErr
		}
	}
	return result, err
}

func (c *Client) get(ctx context.Context, active *session, path string, params url.Values) (json.RawMessage, error) {
	u := url.URL{Path: path, RawQuery: params.Encode()}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+u.String(), nil)
	if err != nil {
		return nil, &Error{Kind: "invalid_request"}
	}
	req.Header = c.headers.Clone()
	req.Header.Set("Token", active.Token)
	req.Header.Set("User-Key", active.UserKey)
	return c.request(req)
}

func (c *Client) request(req *http.Request) (data json.RawMessage, err error) {
	start := time.Now()
	defer func() {
		if err != nil {
			slog.Error("upstream request failed", "endpoint", req.URL.Path, "duration", time.Since(start), "error", err)
		}
	}()

	ctx := req.Context()
	resp, err := c.http.Do(req)
	if err != nil {
		var network *url.Error
		if errors.As(err, &network) {
			slog.Error("upstream transport failed", "endpoint", req.URL.Path, "cause", fmt.Sprintf("%T", network.Err), "timeout", network.Timeout())
		}
		if ctx.Err() != nil {
			return nil, &Error{Kind: "request_cancelled"}
		}
		return nil, &Error{Kind: "transport_error"}
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		kind := "upstream_error"
		switch resp.StatusCode {
		case 401:
			kind = "reauthorization_required"
		case 403:
			kind = "access_denied"
		case 429:
			kind = "rate_limited"
		case 301, 302, 303, 307, 308:
			kind = "redirect_refused"
		}
		return nil, &Error{Kind: kind, HTTPStatus: resp.StatusCode}
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return nil, &Error{Kind: "response_read_error", HTTPStatus: 200}
	}
	if len(b) > maxResponse {
		return nil, &Error{Kind: "response_too_large", HTTPStatus: 200}
	}
	var envelope struct {
		Code   *int            `json:"code"`
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Code int `json:"code"`
		} `json:"errors"`
	}
	if json.Unmarshal(b, &envelope) != nil {
		return nil, &Error{Kind: "invalid_response", HTTPStatus: 200}
	}
	code := 0
	if envelope.Code != nil {
		code = *envelope.Code
	}
	if len(envelope.Errors) > 0 {
		code = envelope.Errors[0].Code
	}
	if code != 0 {
		kind := "upstream_business_error"
		if code == 700 || code == 401 {
			kind = "reauthorization_required"
		}
		return nil, &Error{Kind: kind, HTTPStatus: 200, Code: code}
	}
	if envelope.Code == nil {
		return nil, &Error{Kind: "invalid_response", HTTPStatus: 200}
	}
	return envelope.Data, nil
}
