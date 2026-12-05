package prom

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestQuery(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		body    string
		want    []Sample
		wantErr string
	}{
		"vector": {
			body: `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"job":"node"},"value":[1,"0"]},{"metric":{"job":"api"},"value":[1,"0.5"]}]}}`,
			want: []Sample{{Labels: map[string]string{"job": "node"}, Value: 0}, {Labels: map[string]string{"job": "api"}, Value: 0.5}},
		},
		"scalar": {body: `{"status":"success","data":{"resultType":"scalar","result":[1,"42"]}}`, want: []Sample{{Value: 42}}},
		"error":  {body: `{"status":"error","errorType":"bad_data","error":"parse error"}`, wantErr: "bad_data: parse error"},
		"matrix": {body: `{"status":"success","data":{"resultType":"matrix","result":[]}}`, wantErr: "unsupported result type"},
		"junk":   {body: `<html>`, wantErr: "decode response"},
	} {
		var gotPath string
		var gotParams url.Values
		cl := &Client{Get: func(_ context.Context, path string, params url.Values) ([]byte, error) {
			gotPath, gotParams = path, params
			return []byte(c.body), nil
		}}
		got, err := cl.Query(context.Background(), "up == 0", at)
		if c.wantErr != "" {
			if !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("%s: err %v", name, err)
			}
			continue
		}
		if err != nil || len(got) != len(c.want) {
			t.Fatalf("%s: %v %v", name, got, err)
		}
		for i := range got {
			if got[i].Value != c.want[i].Value || got[i].Labels["job"] != c.want[i].Labels["job"] {
				t.Errorf("%s: %v", name, got)
			}
		}
		if gotPath != "api/v1/query" || gotParams.Get("query") != "up == 0" || gotParams.Get("time") != "1796472000" {
			t.Errorf("%s: request %s %v", name, gotPath, gotParams)
		}
	}
}

func TestHTTPGetter(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("Authorization") != "":
			http.Error(w, "credentials sent", http.StatusTeapot)
		case r.URL.Path == "/prom/api/v1/query":
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"scalar","result":[1,"1"]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	get, err := HTTPGetter(srv.URL+"/prom/", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	got, err := (&Client{Get: get}).Query(context.Background(), "1", time.Now())
	if err != nil || len(got) != 1 || got[0].Value != 1 {
		t.Fatalf("%v %v", got, err)
	}
	bad, _ := HTTPGetter(srv.URL+"/missing", srv.Client())
	if _, err := (&Client{Get: bad}).Query(context.Background(), "1", time.Now()); !errors.Is(err, ErrUnavailable) {
		t.Errorf("404: %v", err)
	}
	for _, u := range []string{"ftp://example.com", "example.com", "://"} {
		if _, err := HTTPGetter(u, nil); err == nil {
			t.Errorf("%s accepted", u)
		}
	}
}
