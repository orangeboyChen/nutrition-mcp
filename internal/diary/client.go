package diary

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/orangeboyChen/nutrition-mcp/internal/session"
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
	BaseURL    string
	Token      session.Source
	TimeZone   string
	AppVersion string
	AppDevice  string
	UserAgent  string
	HTTPClient *http.Client
}

type Client struct {
	base       *url.URL
	token      session.Source
	zone       string
	headers    http.Header
	http       *http.Client
	mu         sync.Mutex
	status     Status
	concurrent chan struct{}
}

func ParseBase(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("UPSTREAM_BASE_URL must be an HTTPS origin without credentials, path, query, or fragment")
	}
	return u, nil
}

func New(cfg Config) (*Client, error) {
	base, err := ParseBase(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	if cfg.Token == nil {
		return nil, errors.New("a session token source is required")
	}
	if cfg.TimeZone == "" {
		cfg.TimeZone = "Asia/Shanghai"
	}
	if _, err := time.LoadLocation(cfg.TimeZone); err != nil {
		return nil, errors.New("invalid TIME_ZONE")
	}
	if cfg.AppVersion == "" {
		cfg.AppVersion = "15.12.1"
	}
	if cfg.AppDevice == "" {
		cfg.AppDevice = "ios"
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = "nutrition-mcp/0.1.0"
	}
	h := http.Header{"Accept": {"application/json"}, "App-Key": {"one"}, "App-Version": {cfg.AppVersion}, "App-Device": {cfg.AppDevice}, "User-Agent": {cfg.UserAgent}}
	for _, vs := range h {
		for _, v := range vs {
			if strings.ContainsAny(v, "\r\n") {
				return nil, errors.New("invalid upstream header configuration")
			}
		}
	}
	hc := &http.Client{Timeout: 15 * time.Second}
	if cfg.HTTPClient != nil {
		*hc = *cfg.HTTPClient
	}
	if hc.Timeout == 0 {
		hc.Timeout = 15 * time.Second
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{base: base, token: cfg.Token, zone: cfg.TimeZone, headers: h, http: hc, status: Status{State: "unchecked"}, concurrent: make(chan struct{}, 2)}, nil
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
	if errors.Is(err, session.ErrUnavailable) {
		c.status.State = "reauthorization_required"
		c.status.LastError = "session_unavailable"
		return
	}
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
		return day, err
	}
	select {
	case c.concurrent <- struct{}{}:
		defer func() { <-c.concurrent }()
	case <-ctx.Done():
		return day, &Error{Kind: "request_cancelled"}
	}
	defer func() { c.setStatus(err) }()
	token, err := c.token()
	if err != nil {
		return day, session.ErrUnavailable
	}
	u := *c.base
	u.Path = Endpoint
	u.RawQuery = url.Values{"record_on": {date}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return day, &Error{Kind: "invalid_request"}
	}
	req.Header = c.headers.Clone()
	req.Header.Set("Token", token)
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return day, &Error{Kind: "request_cancelled"}
		}
		return day, &Error{Kind: "transport_error"}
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
		return day, &Error{Kind: kind, HTTPStatus: resp.StatusCode}
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return day, &Error{Kind: "response_read_error", HTTPStatus: 200}
	}
	if len(b) > maxResponse {
		return day, &Error{Kind: "response_too_large", HTTPStatus: 200}
	}
	var envelope struct {
		Code   *int            `json:"code"`
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Code int `json:"code"`
		} `json:"errors"`
	}
	if json.Unmarshal(b, &envelope) != nil {
		return day, &Error{Kind: "invalid_response", HTTPStatus: 200}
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
		return day, &Error{Kind: kind, HTTPStatus: 200, Code: code}
	}
	if envelope.Code == nil {
		return day, &Error{Kind: "invalid_response", HTTPStatus: 200}
	}
	var raw rawDay
	if json.Unmarshal(envelope.Data, &raw) != nil || raw.Date != date || raw.Meals == nil {
		return day, &Error{Kind: "unexpected_response_schema", HTTPStatus: 200}
	}
	return normalize(raw, c.zone, time.Now()), nil
}
