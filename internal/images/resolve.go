package images

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// manifestTypes are accepted when resolving a tag; an index (multi-arch)
// digest is preferred so every node architecture keeps working.
var manifestTypes = strings.Join([]string{
	"application/vnd.oci.image.index.v1+json",
	"application/vnd.docker.distribution.manifest.list.v2+json",
	"application/vnd.oci.image.manifest.v1+json",
	"application/vnd.docker.distribution.manifest.v2+json",
}, ", ")

var digestRE = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Resolve returns the digest a registry serves for the tag of ref, using
// anonymous bearer tokens where the registry asks for them. It is used by
// maintainer tooling (hack/pin-images, verify-matrix), never by apply.
func Resolve(ctx context.Context, c *http.Client, ref string) (string, error) {
	host, path, tag := Split(ref)
	if tag == "" {
		return "", fmt.Errorf("%s: no tag to resolve", ref)
	}
	if host == "docker.io" {
		host = "registry-1.docker.io"
	}
	u := "https://" + host + "/v2/" + path + "/manifests/" + tag
	status, hdr, err := head(ctx, c, u, "")
	if err != nil {
		return "", fmt.Errorf("%s: %w", ref, err)
	}
	if status == http.StatusUnauthorized {
		tok, err := token(ctx, c, hdr.Get("WWW-Authenticate"))
		if err != nil {
			return "", fmt.Errorf("%s: %w", ref, err)
		}
		if status, hdr, err = head(ctx, c, u, tok); err != nil {
			return "", fmt.Errorf("%s: %w", ref, err)
		}
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("%s: registry answered %d %s", ref, status, http.StatusText(status))
	}
	d := hdr.Get("Docker-Content-Digest")
	if !digestRE.MatchString(d) {
		return "", fmt.Errorf("%s: registry returned no sha256 digest", ref)
	}
	return d, nil
}

// head sends a HEAD request for a manifest and returns its status and
// headers; the body is always closed.
func head(ctx context.Context, c *http.Client, u, tok string) (int, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u, http.NoBody)
	if err != nil {
		return 0, nil, fmt.Errorf("request: %w", err)
	}
	req.Header.Set("Accept", manifestTypes)
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := c.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("head manifest: %w", err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode, resp.Header, nil
}

var challengeParam = regexp.MustCompile(`(\w+)="([^"]*)"`)

// token fetches an anonymous pull token from a Bearer challenge.
func token(ctx context.Context, c *http.Client, challenge string) (string, error) {
	if !strings.HasPrefix(challenge, "Bearer ") {
		return "", fmt.Errorf("unsupported auth challenge %q", challenge)
	}
	p := map[string]string{}
	for _, m := range challengeParam.FindAllStringSubmatch(challenge, -1) {
		p[m[1]] = m[2]
	}
	realm, err := url.Parse(p["realm"])
	if err != nil || realm.Scheme != "https" {
		return "", fmt.Errorf("token realm must be https")
	}
	q := realm.Query()
	for _, k := range []string{"service", "scope"} {
		if p[k] != "" {
			q.Set(k, p[k])
		}
	}
	realm.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, realm.String(), nil)
	if err != nil {
		return "", fmt.Errorf("token request: %w", err)
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", fmt.Errorf("token: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token: %s", resp.Status)
	}
	var t struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&t); err != nil {
		return "", fmt.Errorf("token: %w", err)
	}
	if t.Token != "" {
		return t.Token, nil
	}
	return t.AccessToken, nil
}

// ResolveRetry is Resolve with backoff while the registry answers 429 Too
// Many Requests (public registries rate-limit anonymous pulls).
func ResolveRetry(ctx context.Context, c *http.Client, ref string) (string, error) {
	for attempt := 1; ; attempt++ {
		dg, err := Resolve(ctx, c, ref)
		if err == nil || attempt == 6 || !strings.Contains(err.Error(), "429") {
			return dg, err
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("resolve %s: %w", ref, ctx.Err())
		case <-time.After(time.Duration(attempt*attempt) * 5 * time.Second):
		}
	}
}
