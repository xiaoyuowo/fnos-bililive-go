package main

// 版本检查代理：给容器里的 bililive-go 提供 /api/versions。
//
// 背景：bililive-go 自带更新功能会先请求 bililive-go.com 的版本 API，
// 该接口目前只更新到 v0.7.39（0.8.x 都没收录），于是 bgo 永远认为「已是最新」，
// 内置更新形同虚设。这里用 GitHub Releases 生成同样格式的响应，
// 通过 bgo 支持的 VERSION_API_URL 环境变量接进来（见 docker-compose.yaml）。
//
// GitHub 拿不到时回退到上游官方 API（即使数据旧，也是原来的行为），
// 结果缓存 10 分钟，避免界面反复刷新把 GitHub 的匿名额度用光。

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	ghReleasesURL       = "https://api.github.com/repos/bililive-go/bililive-go/releases?per_page=20"
	upstreamVersionsAPI = "https://bililive-go.com/api/versions"
	versionsCacheTTL    = 10 * time.Minute
	versionsHTTPTimeout = 20 * time.Second
)

type ghAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
	Digest             string `json:"digest"`
}

type ghRelease struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Body        string    `json:"body"`
	Prerelease  bool      `json:"prerelease"`
	Draft       bool      `json:"draft"`
	PublishedAt time.Time `json:"published_at"`
	HTMLURL     string    `json:"html_url"`
	Assets      []ghAsset `json:"assets"`
}

type versionDownload struct {
	URLs     []string `json:"urls"`
	Filename string   `json:"filename"`
	SHA256   string   `json:"sha256,omitempty"`
}

type versionEntry struct {
	Version    string `json:"version"`
	Prerelease bool   `json:"prerelease"`
	Date       string `json:"release_date"`
}

type versionPayload struct {
	LatestVersion     string           `json:"latest_version"`
	ReleaseDate       string           `json:"release_date"`
	Changelog         string           `json:"changelog"`
	Prerelease        bool             `json:"prerelease"`
	CurrentVersion    string           `json:"current_version,omitempty"`
	UpdateAvailable   bool             `json:"update_available"`
	UpdateRequired    bool             `json:"update_required"`
	Download          *versionDownload `json:"download,omitempty"`
	ReleasePage       string           `json:"release_page"`
	AvailableVersions []versionEntry   `json:"available_versions,omitempty"`
}

type versionFeed struct {
	mu        sync.Mutex
	fetchedAt time.Time
	releases  []ghRelease
}

var bgoVersions = &versionFeed{}

func (f *versionFeed) get(force bool) ([]ghRelease, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !force && len(f.releases) > 0 && time.Since(f.fetchedAt) < versionsCacheTTL {
		return f.releases, nil
	}

	client := &http.Client{Timeout: versionsHTTPTimeout}
	req, err := http.NewRequest(http.MethodGet, ghReleasesURL, nil)
	if err != nil {
		return f.releases, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "bililivegofnos-panel")
	resp, err := client.Do(req)
	if err != nil {
		return f.releases, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return f.releases, fmt.Errorf("GitHub releases 返回 %d", resp.StatusCode)
	}

	var releases []ghRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&releases); err != nil {
		return f.releases, err
	}
	releases = append([]ghRelease(nil), releases...)
	sort.SliceStable(releases, func(i, j int) bool {
		return releases[i].PublishedAt.After(releases[j].PublishedAt)
	})
	f.releases = releases
	f.fetchedAt = time.Now()
	return releases, nil
}

// splitVersion 解析 semver（忽略 build metadata），返回数字段与预发布标签
func splitVersion(v string) ([]int, string, bool) {
	s := strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	pre := ""
	if i := strings.IndexByte(s, '-'); i >= 0 {
		pre = s[i+1:]
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	nums := make([]int, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, "", false
		}
		nums = append(nums, n)
	}
	return nums, pre, true
}

func comparePrerelease(a, b string) int {
	as := strings.Split(a, ".")
	bs := strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		if as[i] == bs[i] {
			continue
		}
		an, aerr := strconv.Atoi(as[i])
		bn, berr := strconv.Atoi(bs[i])
		switch {
		case aerr == nil && berr == nil:
			if an < bn {
				return -1
			}
			return 1
		case aerr == nil:
			return -1 // 数字标识符优先级低于字母
		case berr == nil:
			return 1
		default:
			if as[i] < bs[i] {
				return -1
			}
			return 1
		}
	}
	if len(as) == len(bs) {
		return 0
	}
	if len(as) < len(bs) {
		return -1
	}
	return 1
}

// compareVersion 按 semver 比较：a<b 返回 -1，相等 0，a>b 返回 1
func compareVersion(a, b string) int {
	an, ap, aok := splitVersion(a)
	bn, bp, bok := splitVersion(b)
	if !aok || !bok {
		return strings.Compare(a, b)
	}
	n := len(an)
	if len(bn) > n {
		n = len(bn)
	}
	for i := 0; i < n; i++ {
		av, bv := 0, 0
		if i < len(an) {
			av = an[i]
		}
		if i < len(bn) {
			bv = bn[i]
		}
		if av != bv {
			if av > bv {
				return 1
			}
			return -1
		}
	}
	if ap == bp {
		return 0
	}
	if ap == "" {
		return 1 // 正式版高于预发布
	}
	if bp == "" {
		return -1
	}
	return comparePrerelease(ap, bp)
}

func pickRelease(releases []ghRelease, includePrerelease bool) *ghRelease {
	var best *ghRelease
	for i := range releases {
		r := &releases[i]
		if r.Draft || r.TagName == "" {
			continue
		}
		if r.Prerelease && !includePrerelease {
			continue
		}
		if best == nil || compareVersion(r.TagName, best.TagName) > 0 {
			best = r
		}
	}
	return best
}

func findAsset(release *ghRelease, platform string) *ghAsset {
	want := "bililive-" + platform
	for i := range release.Assets {
		if strings.Contains(release.Assets[i].Name, want) {
			return &release.Assets[i]
		}
	}
	return nil
}

func proxyUpstreamVersions(w http.ResponseWriter, r *http.Request) {
	u := upstreamVersionsAPI
	if r.URL.RawQuery != "" {
		u += "?" + r.URL.RawQuery
	}
	client := &http.Client{Timeout: versionsHTTPTimeout}
	resp, err := client.Get(u)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"latest_version":   "",
			"update_available": false,
			"error":            "获取版本信息失败：" + err.Error(),
		})
		return
	}
	defer resp.Body.Close()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 2<<20))
}

func handleVersions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	current := strings.TrimSpace(q.Get("current"))
	platform := strings.TrimSpace(q.Get("platform"))
	if platform == "" {
		platform = "linux-amd64"
	}
	includePre := strings.EqualFold(q.Get("prerelease"), "true")

	releases, err := bgoVersions.get(false)
	if err != nil || len(releases) == 0 {
		proxyUpstreamVersions(w, r)
		return
	}

	latest := pickRelease(releases, includePre)
	if latest == nil {
		proxyUpstreamVersions(w, r)
		return
	}

	payload := versionPayload{
		LatestVersion:  strings.TrimPrefix(latest.TagName, "v"),
		ReleaseDate:    latest.PublishedAt.Format("2006-01-02"),
		Changelog:      truncate(latest.Body, 4000),
		Prerelease:     latest.Prerelease,
		CurrentVersion: current,
		ReleasePage:    latest.HTMLURL,
	}
	if asset := findAsset(latest, platform); asset != nil {
		mirror := "https://bililive-go.com/remotetools/download?downloadurl=" + url.QueryEscape(asset.BrowserDownloadURL)
		// bgo 的下载器按顺序尝试且不会自动超时切换，卡在慢源上就一直是 0B/0B。
		// 所以先在本机把候选源各探测一次，把「可用且最快」的排到前面再返回。
		candidates := []string{
			mirror,
			"https://ghfast.top/" + asset.BrowserDownloadURL,
			"https://gh-proxy.com/" + asset.BrowserDownloadURL,
			asset.BrowserDownloadURL,
		}
		payload.Download = &versionDownload{
			URLs:     orderDownloadURLs(candidates),
			Filename: asset.Name,
			// 官方 sha256 一起下发：加速镜像理论上可以篡改内容，启动器会按这个值校验
			SHA256: strings.TrimPrefix(asset.Digest, "sha256:"),
		}
		if current != "" {
			payload.UpdateAvailable = compareVersion(payload.LatestVersion, current) > 0
		}
	}

	for i := 0; i < len(releases) && len(payload.AvailableVersions) < 8; i++ {
		rel := &releases[i]
		if rel.Draft || rel.TagName == "" {
			continue
		}
		if rel.Prerelease && !includePre {
			continue
		}
		payload.AvailableVersions = append(payload.AvailableVersions, versionEntry{
			Version:    rel.TagName,
			Prerelease: rel.Prerelease,
			Date:       rel.PublishedAt.Format("2006-01-02"),
		})
	}

	writeJSON(w, http.StatusOK, payload)
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

// ---------- 下载源探测 ----------

type urlOrderEntry struct {
	urls []string
	at   time.Time
}

var urlOrderCache = struct {
	sync.Mutex
	m map[string]urlOrderEntry
}{m: make(map[string]urlOrderEntry)}

const urlOrderTTL = 10 * time.Minute

// orderDownloadURLs 按「可用优先、延迟升序」给下载源排序，并缓存 10 分钟。
// bgo 的下载器按顺序尝试且不会自动超时切换，先在本机探测能避免卡在慢源上。
func orderDownloadURLs(urls []string) []string {
	key := strings.Join(urls, "|")
	urlOrderCache.Lock()
	if e, ok := urlOrderCache.m[key]; ok && time.Since(e.at) < urlOrderTTL {
		cached := e.urls
		urlOrderCache.Unlock()
		return cached
	}
	urlOrderCache.Unlock()

	type probe struct {
		idx  int
		ok   bool
		cost time.Duration
	}
	client := &http.Client{Timeout: 2 * time.Second}
	ch := make(chan probe, len(urls))
	for i, u := range urls {
		go func(i int, u string) {
			start := time.Now()
			req, err := http.NewRequest(http.MethodGet, u, nil)
			if err != nil {
				ch <- probe{idx: i}
				return
			}
			req.Header.Set("Range", "bytes=0-0")
			resp, err := client.Do(req)
			cost := time.Since(start)
			if err == nil && resp != nil {
				resp.Body.Close()
			}
			ch <- probe{idx: i, ok: err == nil && resp != nil && resp.StatusCode < 400, cost: cost}
		}(i, u)
	}
	res := make([]probe, 0, len(urls))
	for range urls {
		res = append(res, <-ch)
	}
	sort.SliceStable(res, func(a, b int) bool {
		if res[a].ok != res[b].ok {
			return res[a].ok
		}
		return res[a].cost < res[b].cost
	})
	out := make([]string, 0, len(urls))
	for _, p := range res {
		out = append(out, urls[p.idx])
	}
	urlOrderCache.Lock()
	urlOrderCache.m[key] = urlOrderEntry{urls: out, at: time.Now()}
	urlOrderCache.Unlock()
	return out
}
