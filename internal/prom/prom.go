// Package prom is a minimal, read-only Prometheus HTTP API client for
// doctor's fixed query templates (spec 200 §4.9). It runs instant
// queries only; range data comes from PromQL subqueries.
package prom

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Limits of one query.
const (
	// QueryTimeout bounds one query, sent to Prometheus as its timeout too.
	QueryTimeout = 15 * time.Second
	// MaxResponse bounds a response body.
	MaxResponse = 8 << 20
	// MaxSamples bounds the samples of one result.
	MaxSamples = 5000
)

// Sample is one element of an instant vector (or a scalar, without labels).
type Sample struct {
	Labels map[string]string
	Value  float64
}

// Getter performs a GET of a Prometheus API path (e.g. "api/v1/query")
// with query parameters and returns the body.
type Getter func(ctx context.Context, path string, params url.Values) ([]byte, error)

// Client runs queries through a Getter.
type Client struct {
	Get Getter
}

// ErrUnavailable wraps every failure to reach Prometheus or to get a
// usable answer from it.
var ErrUnavailable = errors.New("metrics unavailable")

type response struct {
	Status    string `json:"status"`
	ErrorType string `json:"errorType"`
	Error     string `json:"error"`
	Data      struct {
		ResultType string          `json:"resultType"`
		Result     json.RawMessage `json:"result"`
	} `json:"data"`
}

// Query runs an instant query at time at.
func (c *Client) Query(ctx context.Context, query string, at time.Time) ([]Sample, error) {
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	params := url.Values{"query": {query}, "time": {strconv.FormatInt(at.Unix(), 10)}, "timeout": {QueryTimeout.String()}}
	body, err := c.Get(ctx, "api/v1/query", params)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return parse(body)
}

func parse(body []byte) ([]Sample, error) {
	var r response
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("%w: decode response: %w", ErrUnavailable, err)
	}
	if r.Status != "success" {
		return nil, fmt.Errorf("%w: %s: %s", ErrUnavailable, r.ErrorType, r.Error)
	}
	switch r.Data.ResultType {
	case "vector":
		var vs []struct {
			Metric map[string]string `json:"metric"`
			Value  [2]any            `json:"value"`
		}
		if err := json.Unmarshal(r.Data.Result, &vs); err != nil {
			return nil, fmt.Errorf("%w: decode vector: %w", ErrUnavailable, err)
		}
		if len(vs) > MaxSamples {
			return nil, fmt.Errorf("%w: %d samples exceed the limit of %d", ErrUnavailable, len(vs), MaxSamples)
		}
		out := make([]Sample, 0, len(vs))
		for _, v := range vs {
			f, err := value(v.Value)
			if err != nil {
				return nil, err
			}
			out = append(out, Sample{Labels: v.Metric, Value: f})
		}
		return out, nil
	case "scalar":
		var v [2]any
		if err := json.Unmarshal(r.Data.Result, &v); err != nil {
			return nil, fmt.Errorf("%w: decode scalar: %w", ErrUnavailable, err)
		}
		f, err := value(v)
		if err != nil {
			return nil, err
		}
		return []Sample{{Value: f}}, nil
	}
	return nil, fmt.Errorf("%w: unsupported result type %q", ErrUnavailable, r.Data.ResultType)
}

func value(v [2]any) (float64, error) {
	s, ok := v[1].(string)
	if !ok {
		return 0, fmt.Errorf("%w: sample value is not a string", ErrUnavailable)
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: sample value %q: %w", ErrUnavailable, s, err)
	}
	return f, nil
}

// HTTPGetter queries a Prometheus base URL over HTTP(S), without
// credentials (KAIO's CLI never reads the bearer-token Secret).
func HTTPGetter(base string, hc *http.Client) (Getter, error) {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("invalid metrics URL %q", base)
	}
	if hc == nil {
		hc = &http.Client{Timeout: QueryTimeout}
	}
	return func(ctx context.Context, path string, params url.Values) ([]byte, error) {
		ref := *u
		ref.Path = strings.TrimSuffix(ref.Path, "/") + "/" + path
		ref.RawQuery = params.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ref.String(), nil)
		if err != nil {
			return nil, fmt.Errorf("request: %w", err)
		}
		resp, err := hc.Do(req)
		if err != nil {
			return nil, fmt.Errorf("query %s: %w", u.Host, err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponse+1))
		if err != nil {
			return nil, fmt.Errorf("read response: %w", err)
		}
		if len(body) > MaxResponse {
			return nil, errors.New("response too large")
		}
		// Prometheus answers query errors with 400/422 and a JSON body.
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusUnprocessableEntity {
			return nil, fmt.Errorf("query %s: HTTP %d", u.Host, resp.StatusCode)
		}
		return body, nil
	}, nil
}
