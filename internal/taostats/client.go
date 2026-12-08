// Package taostats is a small client for the Taostats tax API
// (GET /v1/tax/report). Auth is "Authorization: <key>" with no Bearer prefix.
//
// Coldkeys are passed in but never appear in returned errors.
package taostats

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/adamdecaf/bittensor-taxes/internal/wallets"
)

const DefaultBaseURL = "https://api.taostats.io"

// ErrUnauthorized is returned for HTTP 401/403.
var ErrUnauthorized = errors.New("taostats: unauthorized (check TAOSTATS_API_KEY)")

type Client struct {
	BaseURL  string
	APIKey   string
	HTTP     *http.Client
	CacheDir string // optional; raw responses (contain addresses; gitignored)
	Now      func() time.Time
	// MaxRetries for 429/5xx.
	MaxRetries int
	// Sleep is used between retries (overridable in tests).
	Sleep func(time.Duration)
}

func New(apiKey string) *Client {
	return &Client{
		BaseURL:    DefaultBaseURL,
		APIKey:     apiKey,
		HTTP:       &http.Client{Timeout: 60 * time.Second},
		Now:        time.Now,
		MaxRetries: 5,
		Sleep:      time.Sleep,
	}
}

// DateRange is an inclusive range of UTC days.
type DateRange struct{ Start, End time.Time }

// Chunks splits [start,end] into calendar-year pieces, each within the API's
// 12-calendar-month limit.
func Chunks(start, end time.Time) []DateRange {
	start = day(start)
	end = day(end)
	var out []DateRange
	for s := start; !s.After(end); {
		e := time.Date(s.Year(), 12, 31, 0, 0, 0, 0, time.UTC)
		if e.After(end) {
			e = end
		}
		out = append(out, DateRange{s, e})
		s = e.AddDate(0, 0, 1)
	}
	return out
}

func day(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// Report fetches every row for coldkey/token in [start,end], chunked by
// calendar year. A 404 for a chunk means "no rows". label is attached to rows.
func (c *Client) Report(ctx context.Context, label, coldkey, token string, start, end time.Time) ([]Row, error) {
	var all []Row
	for _, ch := range Chunks(start, end) {
		q := url.Values{}
		q.Set("coldkey", coldkey)
		q.Set("token", token)
		q.Set("date_start", ch.Start.Format("2006-01-02"))
		q.Set("date_end", ch.End.Format("2006-01-02"))
		q.Set("format", "json")
		cacheable := ch.End.Before(day(c.now()))
		body, status, err := c.get(ctx, "/v1/tax/report", q, cacheable)
		if err != nil {
			return nil, fmt.Errorf("%s %s %s..%s: %w", label, token, q.Get("date_start"), q.Get("date_end"), err)
		}
		if status == http.StatusNotFound {
			continue
		}
		rows, err := ParseJSON(body, label)
		if err != nil {
			return nil, wallets.RedactErr(fmt.Errorf("%s %s: parse: %w", label, token, err))
		}
		all = append(all, rows...)
	}
	sortRows(all)
	return all, nil
}

// ActiveTokens calls GET /v1/tax/active-tokens?coldkey=. The response shape is
// parsed leniently: data may be a list of strings or of objects with a
// "token" (or "symbol"/"netuid") field. Callers must fall back to other
// discovery if this returns an error.
func (c *Client) ActiveTokens(ctx context.Context, coldkey string) ([]string, error) {
	q := url.Values{}
	q.Set("coldkey", coldkey)
	body, status, err := c.get(ctx, "/v1/tax/active-tokens", q, false)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, errors.New("active-tokens: 404")
	}
	return parseActiveTokens(body)
}

func parseActiveTokens(b []byte) ([]string, error) {
	var w struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(b, &w); err != nil || w.Data == nil {
		var arr []json.RawMessage
		if err2 := json.Unmarshal(b, &arr); err2 != nil {
			return nil, errors.New("active-tokens: unrecognized response")
		}
		w.Data = arr
	}
	set := map[string]bool{}
	for _, raw := range w.Data {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			if t := NormalizeToken(s); t != "" {
				set[t] = true
			}
			continue
		}
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		for _, k := range []string{"token", "symbol", "netuid"} {
			if v, ok := m[k]; ok {
				if t := NormalizeToken(rawString(v)); t != "" {
					set[t] = true
				}
				break
			}
		}
	}
	out := make([]string, 0, len(set))
	for t := range set {
		out = append(out, t)
	}
	sort.Strings(out)
	return out, nil
}

// NormalizeToken maps "tao", "SN8", "sn8", "8" to "TAO"/"SN8". Returns "" if
// unrecognized.
func NormalizeToken(s string) string {
	s = strings.TrimSpace(s)
	if strings.EqualFold(s, "TAO") {
		return "TAO"
	}
	u := strings.ToUpper(s)
	u = strings.TrimPrefix(u, "SN")
	if n, err := strconv.Atoi(u); err == nil && n >= 0 {
		return "SN" + strconv.Itoa(n)
	}
	return ""
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Client) cachePath(path string, q url.Values) string {
	h := sha256.Sum256([]byte(path + "?" + q.Encode()))
	return filepath.Join(c.CacheDir, hex.EncodeToString(h[:12])+".json")
}

type cached struct {
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body"`
}

// get returns body and status for 200 or 404. Other statuses are errors.
func (c *Client) get(ctx context.Context, path string, q url.Values, cacheable bool) ([]byte, int, error) {
	if c.CacheDir != "" && cacheable {
		if b, err := os.ReadFile(c.cachePath(path, q)); err == nil {
			var cv cached
			if json.Unmarshal(b, &cv) == nil && (cv.Status == 200 || cv.Status == 404) {
				return cv.Body, cv.Status, nil
			}
		}
	}
	u := strings.TrimRight(c.BaseURL, "/") + path + "?" + q.Encode()
	var lastErr error
	for attempt := 0; attempt <= c.MaxRetries; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, 0, wallets.RedactErr(err)
		}
		req.Header.Set("Authorization", c.APIKey)
		req.Header.Set("Accept", "application/json")
		resp, err := c.HTTP.Do(req)
		if err != nil {
			lastErr = wallets.RedactErr(err)
			c.backoff(attempt, "")
			continue
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
		resp.Body.Close()
		if err != nil {
			lastErr = wallets.RedactErr(err)
			c.backoff(attempt, "")
			continue
		}
		switch {
		case resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNotFound:
			if c.CacheDir != "" {
				c.writeCache(path, q, resp.StatusCode, body)
			}
			if resp.StatusCode == http.StatusNotFound {
				return nil, http.StatusNotFound, nil
			}
			return body, resp.StatusCode, nil
		case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
			return nil, resp.StatusCode, ErrUnauthorized
		case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			c.backoff(attempt, resp.Header.Get("Retry-After"))
			continue
		default:
			msg := strings.TrimSpace(string(body))
			if len(msg) > 200 {
				msg = msg[:200]
			}
			return nil, resp.StatusCode, wallets.RedactErr(fmt.Errorf("HTTP %d: %s", resp.StatusCode, msg))
		}
	}
	return nil, 0, fmt.Errorf("giving up: %w", lastErr)
}

func (c *Client) backoff(attempt int, retryAfter string) {
	d := time.Duration(1<<attempt) * time.Second
	if s, err := strconv.Atoi(strings.TrimSpace(retryAfter)); err == nil && s > 0 {
		d = time.Duration(s) * time.Second
	}
	if c.Sleep != nil {
		c.Sleep(d)
	}
}

func (c *Client) writeCache(path string, q url.Values, status int, body []byte) {
	if err := os.MkdirAll(c.CacheDir, 0o700); err != nil {
		return
	}
	if status == http.StatusNotFound || !json.Valid(body) {
		body = []byte("null")
	}
	b, err := json.Marshal(cached{Status: status, Body: body})
	if err != nil {
		return
	}
	_ = os.WriteFile(c.cachePath(path, q), b, 0o600)
}
