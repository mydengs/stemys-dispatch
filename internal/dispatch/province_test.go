package dispatch

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"stemys/dispatch/internal/store"
)

func TestMatchProvince(t *testing.T) {
	cases := []struct {
		list, value string
		want        bool
	}{
		{"*", "", true},
		{"", "贵州", true},
		{"贵州", "贵州", true},
		{"贵州,四川", "四川省", true},
		{"贵州", "", false},
		{"贵州", "云南", false},
		{"贵州省", "贵州", true},
		{"广西壮族自治区", "广西", true},
	}
	for _, c := range cases {
		if got := matchProvince(c.list, c.value); got != c.want {
			t.Errorf("matchProvince(%q,%q)=%v want %v", c.list, c.value, got, c.want)
		}
	}
}

func TestSelectProvince(t *testing.T) {
	offers := []store.Offer{
		{ID: 1, Enabled: true, Device: "any", Country: "CN", Province: "贵州", Channel: "*", Weight: 1, Priority: 10},
		{ID: 2, Enabled: true, Device: "any", Country: "CN", Province: "四川,云南", Channel: "*", Weight: 1, Priority: 5},
		{ID: 3, Enabled: true, Device: "any", Country: "CN", Province: "*", Channel: "*", Weight: 1, Priority: 1},
	}
	if o := Select(offers, Visitor{Device: "mobile", Country: "CN", Province: "贵州", Channel: "direct"}, ""); o == nil || o.ID != 1 {
		t.Fatalf("贵州 visitor: want offer 1 got %+v", o)
	}
	if o := Select(offers, Visitor{Device: "mobile", Country: "CN", Province: "四川", Channel: "direct"}, ""); o == nil || o.ID != 2 {
		t.Fatalf("四川 visitor: want offer 2 got %+v", o)
	}
	if o := Select(offers, Visitor{Device: "mobile", Country: "CN", Province: "广东", Channel: "direct"}, ""); o == nil || o.ID != 3 {
		t.Fatalf("广东 visitor: want offer 3 (全部地区) got %+v", o)
	}
	// 省份未知：不能命中具体省份规则，只能命中「全部地区」
	if o := Select(offers, Visitor{Device: "mobile", Country: "CN", Province: "", Channel: "direct"}, ""); o == nil || o.ID != 3 {
		t.Fatalf("unknown province: want offer 3 got %+v", o)
	}
}

// 设备选「不限设备」(any) 时应匹配任意设备类型（历史数据里 any 存的是字面量 any）。
func TestSelectDeviceAnyWildcard(t *testing.T) {
	offers := []store.Offer{{ID: 9, Enabled: true, Device: "any", Country: "*", Province: "*", Channel: "*", Weight: 1}}
	if o := Select(offers, Visitor{Device: "mobile", Country: "US", Channel: "direct"}, ""); o == nil || o.ID != 9 {
		t.Fatalf("device=any should match mobile, got %+v", o)
	}
}

// 国家头为 CN 时也会调 ip138 补全省份；非 CN 头不调 API。
func TestDetectGeoProvinceWithCNHeader(t *testing.T) {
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
	r.Header.Set("CF-IPCountry", "CN")
	cc, prov := detectGeo(r)
	if cc != "CN" || prov != "贵州" {
		t.Fatalf("CN header: want CN/贵州 got %s/%s", cc, prov)
	}
	if hits != 1 {
		t.Fatalf("want 1 API hit got %d", hits)
	}
	// 非 CN 头：不调 API
	r2 := httptest.NewRequest("GET", "/", nil)
	r2.RemoteAddr = "58.16.180.3:12345"
	r2.Header.Set("CF-IPCountry", "US")
	cc2, prov2 := detectGeo(r2)
	if cc2 != "US" || prov2 != "" {
		t.Fatalf("US header: want US/'' got %s/%q", cc2, prov2)
	}
	if hits != 1 {
		t.Fatalf("US header should not call API, hits=%d", hits)
	}
}
