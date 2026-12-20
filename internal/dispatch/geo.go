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

// geoLookup 用访客 IP 查 ip138 归属地；未启用/查询失败返回 false。
func geoLookup(r *http.Request) (geoip.Result, bool) {
	geoMu.RLock()
	res := geoResolver
	geoMu.RUnlock()
	if res == nil {
		return geoip.Result{}, false
	}
	return res.Lookup(clientIP(r))
}
