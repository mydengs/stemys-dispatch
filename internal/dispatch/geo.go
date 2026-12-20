package dispatch

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"stemys/dispatch/internal/geoip"
)

var (
	geoMu       sync.RWMutex
	geoResolver *geoip.Resolver
)

// ConfigureGeoIP 设置/替换 ip138 归属地查询器；token 为空则关闭（回落 default_country / ZZ）。
func ConfigureGeoIP(token, endpoint string, ttl, timeout time.Duration) {
	token = strings.TrimSpace(token)
	geoMu.Lock()
	defer geoMu.Unlock()
	if token == "" {
		geoResolver = nil
		return
	}
	geoResolver = geoip.New(token, endpoint, ttl, timeout)
}

// geoCountry 用访客 IP 查 ip138 归属地并返回 ISO 国家码；未启用/查询失败/无法识别返回空。
func geoCountry(r *http.Request) string {
	geoMu.RLock()
	res := geoResolver
	geoMu.RUnlock()
	if res == nil {
		return ""
	}
	out, ok := res.Lookup(clientIP(r))
	if !ok {
		return ""
	}
	return out.CountryCode
}
