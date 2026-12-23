// Package coremanager manages official proxy core releases independently of Node.
package coremanager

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

var tagPattern = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(?:[-+][A-Za-z0-9.-]+)?$`)

type Asset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
}

type Release struct {
	Tag         string    `json:"tag_name"`
	Prerelease  bool      `json:"prerelease"`
	Draft       bool      `json:"draft"`
	PublishedAt time.Time `json:"published_at"`
	Assets      []Asset   `json:"assets"`
}

func Repository(core string) (string, error) {
	switch core {
	case "xray":
		return "XTLS/Xray-core", nil
	case "sing-box":
		return "SagerNet/sing-box", nil
	default:
		return "", fmt.Errorf("unknown core")
	}
}

func ValidVersion(tag string) bool { return len(tag) < 80 && tagPattern.MatchString(tag) }

func Client() *http.Client {
	return &http.Client{Transport: http.DefaultTransport.(*http.Transport).Clone(), Timeout: 90 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || req.URL.Scheme != "https" || req.URL.User != nil || req.URL.Port() != "" {
			return fmt.Errorf("unsafe release redirect")
		}
		h := req.URL.Hostname()
		if h != "github.com" && h != "api.github.com" && h != "release-assets.githubusercontent.com" && h != "objects.githubusercontent.com" {
			return fmt.Errorf("untrusted release host")
		}
		return nil
	}}
}

func request(ctx context.Context, client *http.Client, address string, limit int64) ([]byte, error) {
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "ENB-core-manager")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("official release request: HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("release response too large")
	}
	return raw, err
}

// Releases pages through official stable and pre-release entries; callers choose
// a page explicitly so historical downgrade targets are not limited to latest.
func Releases(ctx context.Context, core string, page int) ([]Release, error) {
	repo, err := Repository(core)
	if err != nil {
		return nil, err
	}
	if page < 1 || page > 100 {
		return nil, fmt.Errorf("invalid release page")
	}
	raw, err := request(ctx, Client(), fmt.Sprintf("https://api.github.com/repos/%s/releases?per_page=30&page=%d", repo, page), 8<<20)
	if err != nil {
		return nil, err
	}
	var rows []Release
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}
	out := make([]Release, 0, len(rows))
	for _, row := range rows {
		if !row.Draft && ValidVersion(row.Tag) {
			out = append(out, row)
		}
	}
	return out, nil
}

func Resolve(ctx context.Context, core, tag string) (Release, error) {
	var row Release
	repo, err := Repository(core)
	if err != nil {
		return row, err
	}
	if !ValidVersion(tag) {
		return row, fmt.Errorf("invalid official version")
	}
	raw, err := request(ctx, Client(), "https://api.github.com/repos/"+repo+"/releases/tags/"+url.PathEscape(tag), 4<<20)
	if err != nil {
		return row, err
	}
	err = json.Unmarshal(raw, &row)
	if err == nil && (row.Draft || row.Tag != tag) {
		err = fmt.Errorf("release identity mismatch")
	}
	return row, err
}

func Latest(ctx context.Context, core string) (Release, error) {
	var row Release
	repo, err := Repository(core)
	if err != nil {
		return row, err
	}
	raw, err := request(ctx, Client(), "https://api.github.com/repos/"+repo+"/releases/latest", 4<<20)
	if err != nil {
		return row, err
	}
	err = json.Unmarshal(raw, &row)
	if err == nil && (row.Draft || row.Prerelease || !ValidVersion(row.Tag)) {
		err = fmt.Errorf("invalid latest stable release")
	}
	return row, err
}

func officialAsset(core, tag string, a Asset) bool {
	repo, err := Repository(core)
	if err != nil {
		return false
	}
	u, err := url.Parse(a.URL)
	return err == nil && ValidVersion(tag) && a.Name != "" && a.Name != "." && a.Name != ".." && u.Scheme == "https" && u.Host == "github.com" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && u.Path == "/"+repo+"/releases/download/"+tag+"/"+a.Name && !strings.ContainsAny(a.Name, "/\\")
}
