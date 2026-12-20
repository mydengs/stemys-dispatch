// Package geoip 通过 ip138/ipshudi 的 IP 归属地 API 查询访客国家（带内存缓存与并发去重）。
package geoip

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultEndpoint 国内大陆优化线路（支持 IPv6）。
	DefaultEndpoint = "https://api.ipshudi.com/ipdata/"
	// FallbackEndpoint 国际各洲覆盖线路（部分 IPv6）。
	FallbackEndpoint = "https://api.ip138.com/ipdata/"

	maxCacheEntries = 50000
)

// Result 是一次 IP 归属地查询的结果。
type Result struct {
	IP          string
	Country     string // 中文国家名（如 中国）
	CountryCode string // ISO 3166-1 alpha-2（如 CN），无法识别时为空
	Region      string // 省份
	City        string // 城市
	District    string // 区县
	ISP         string // 运营商
	Zip         string // 邮编
	Zone        string // 区号
	Tag         string // 网络类型
}

type cacheEntry struct {
	res Result
	exp time.Time
}

type inflight struct {
	done chan struct{}
	res  Result
	ok   bool
}

// Resolver 带 TTL 内存缓存与并发去重（同一 IP 并发请求只打一次上游）。
type Resolver struct {
	token     string
	endpoints []string
	ttl       time.Duration
	client    *http.Client

	mu    sync.Mutex
	cache map[string]cacheEntry
	calls map[string]*inflight
}

// New 创建查询器。endpoint 为空时默认先用国内优化线路，失败再回落国际线路。
func New(token, endpoint string, ttl, timeout time.Duration) *Resolver {
	eps := make([]string, 0, 3)
	add := func(e string) {
		e = strings.TrimSpace(e)
		if e == "" {
			return
		}
		for _, x := range eps {
			if x == e {
				return
			}
		}
		eps = append(eps, e)
	}
	add(endpoint)
	add(DefaultEndpoint)
	add(FallbackEndpoint)
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	if timeout <= 0 {
		timeout = 1500 * time.Millisecond
	}
	return &Resolver{
		token:     strings.TrimSpace(token),
		endpoints: eps,
		ttl:       ttl,
		client:    &http.Client{Timeout: timeout},
		cache:     make(map[string]cacheEntry),
		calls:     make(map[string]*inflight),
	}
}

// Lookup 返回 IP 的归属地；私有/回环 IP 不查询，直接未命中。
func (r *Resolver) Lookup(ip string) (Result, bool) {
	ip = strings.TrimSpace(ip)
	parsed := net.ParseIP(ip)
	if parsed == nil || parsed.IsPrivate() || parsed.IsLoopback() || parsed.IsLinkLocalUnicast() || parsed.IsUnspecified() {
		return Result{}, false
	}
	now := time.Now()
	r.mu.Lock()
	if e, ok := r.cache[ip]; ok {
		if now.Before(e.exp) {
			r.mu.Unlock()
			return e.res, true
		}
		delete(r.cache, ip)
	}
	if c, ok := r.calls[ip]; ok {
		r.mu.Unlock()
		<-c.done
		return c.res, c.ok
	}
	c := &inflight{done: make(chan struct{})}
	r.calls[ip] = c
	r.mu.Unlock()

	res, ok := r.fetch(ip)
	c.res, c.ok = res, ok
	close(c.done)

	r.mu.Lock()
	delete(r.calls, ip)
	if ok {
		if len(r.cache) >= maxCacheEntries {
			r.gcLocked(now)
		}
		r.cache[ip] = cacheEntry{res: res, exp: time.Now().Add(r.ttl)}
	}
	r.mu.Unlock()
	return res, ok
}

func (r *Resolver) gcLocked(now time.Time) {
	for k, e := range r.cache {
		if now.After(e.exp) {
			delete(r.cache, k)
		}
	}
	if len(r.cache) >= maxCacheEntries {
		r.cache = make(map[string]cacheEntry)
	}
}

func (r *Resolver) fetch(ip string) (Result, bool) {
	for _, ep := range r.endpoints {
		if res, ok := r.fetchOne(ep, ip); ok {
			return res, true
		}
	}
	return Result{}, false
}

type apiResponse struct {
	Ret  string   `json:"ret"`
	IP   string   `json:"ip"`
	Msg  string   `json:"msg"`
	Data []string `json:"data"`
}

func (r *Resolver) fetchOne(endpoint, ip string) (Result, bool) {
	q := url.Values{}
	q.Set("ip", ip)
	q.Set("datatype", "json")
	sep := "?"
	if strings.Contains(endpoint, "?") {
		sep = "&"
	}
	req, err := http.NewRequest(http.MethodGet, endpoint+sep+q.Encode(), nil)
	if err != nil {
		return Result{}, false
	}
	req.Header.Set("token", r.token)
	resp, err := r.client.Do(req)
	if err != nil {
		return Result{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Result{}, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return Result{}, false
	}
	var ar apiResponse
	if err := json.Unmarshal(body, &ar); err != nil {
		return Result{}, false
	}
	if ar.Ret != "ok" || len(ar.Data) == 0 {
		return Result{}, false
	}
	return resultFromData(ar.IP, ar.Data), true
}

func resultFromData(ip string, d []string) Result {
	get := func(i int) string {
		if i < len(d) {
			return strings.TrimSpace(d[i])
		}
		return ""
	}
	res := Result{
		IP:       ip,
		Country:  get(0),
		Region:   get(1),
		City:     get(2),
		District: get(3),
		ISP:      get(4),
		Zip:      get(5),
		Zone:     get(6),
		Tag:      get(7),
	}
	res.CountryCode = CountryCode(res.Country)
	return res
}

// CountryCode 把 ip138 返回的中文国家/地区名映射成 ISO alpha-2 国家码。
// 港澳台先于「中国」匹配，避免 "中国香港" 被误判为 CN。
func CountryCode(name string) string {
	n := strings.TrimSpace(name)
	if n == "" {
		return ""
	}
	if cc, ok := countryISO[n]; ok {
		return cc
	}
	for _, kw := range []struct{ kw, cc string }{
		{"香港", "HK"}, {"澳门", "MO"}, {"台湾", "TW"},
	} {
		if strings.Contains(n, kw.kw) {
			return kw.cc
		}
	}
	for k, cc := range countryISO {
		if strings.Contains(n, k) {
			return cc
		}
	}
	return ""
}

var countryISO = map[string]string{
	"中国": "CN", "中华人民共和国": "CN",
	"香港": "HK", "中国香港": "HK",
	"澳门": "MO", "中国澳门": "MO",
	"台湾": "TW", "中国台湾": "TW",
	"美国": "US", "日本": "JP", "韩国": "KR", "朝鲜": "KP", "新加坡": "SG",
	"马来西亚": "MY", "泰国": "TH", "越南": "VN", "印度": "IN",
	"印度尼西亚": "ID", "菲律宾": "PH", "缅甸": "MM", "柬埔寨": "KH",
	"老挝": "LA", "蒙古": "MN", "巴基斯坦": "PK", "孟加拉国": "BD",
	"斯里兰卡": "LK", "尼泊尔": "NP", "哈萨克斯坦": "KZ", "乌兹别克斯坦": "UZ",
	"英国": "GB", "德国": "DE", "法国": "FR", "意大利": "IT", "西班牙": "ES",
	"葡萄牙": "PT", "荷兰": "NL", "比利时": "BE", "瑞士": "CH", "奥地利": "AT",
	"瑞典": "SE", "挪威": "NO", "丹麦": "DK", "芬兰": "FI", "爱尔兰": "IE",
	"波兰": "PL", "捷克": "CZ", "匈牙利": "HU", "罗马尼亚": "RO", "希腊": "GR",
	"俄罗斯": "RU", "乌克兰": "UA", "白俄罗斯": "BY", "土耳其": "TR",
	"以色列": "IL", "阿联酋": "AE", "沙特阿拉伯": "SA", "伊朗": "IR", "伊拉克": "IQ",
	"埃及": "EG", "南非": "ZA", "尼日利亚": "NG", "肯尼亚": "KE", "摩洛哥": "MA",
	"加拿大": "CA", "墨西哥": "MX", "巴西": "BR", "阿根廷": "AR", "智利": "CL",
	"哥伦比亚": "CO", "秘鲁": "PE", "委内瑞拉": "VE",
	"澳大利亚": "AU", "新西兰": "NZ",
}
