package dispatch

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// ip138 查询：无国家注头时按访客 IP 查归属地；有注头时头优先、不查 API。
func TestDetectCountryViaGeoIP(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ret": "ok", "ip": "58.16.180.3",
			"data": []string{"中国", "贵州", "安顺", "西秀", "联通", "561000", "0851", "城域网"},
		})
	}))
	defer srv.Close()
	ConfigureGeoIP("test-token", srv.URL, time.Hour, time.Second)
	defer ConfigureGeoIP("", "", 0, 0)
	defer SetDefaultCountry("")

	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "58.16.180.3:12345"
	if got := detectCountry(r); got != "CN" {
		t.Fatalf("geo lookup: want CN got %s", got)
	}
	if hits != 1 {
		t.Fatalf("want 1 upstream hit got %d", hits)
	}
	// 头优先：有 CF-IPCountry 时不再查 API
	r2 := httptest.NewRequest("GET", "/", nil)
	r2.RemoteAddr = "58.16.180.3:12345"
	r2.Header.Set("CF-IPCountry", "us")
	if got := detectCountry(r2); got != "US" {
		t.Fatalf("header priority: want US got %s", got)
	}
	if hits != 1 {
		t.Fatalf("header present should not call API, hits=%d", hits)
	}
}
