package geoip

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLookupParsesAndCaches(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		if got := r.Header.Get("token"); got != "test-token" {
			t.Errorf("token header = %q", got)
		}
		if got := r.URL.Query().Get("ip"); got != "58.16.180.3" {
			t.Errorf("ip param = %q", got)
		}
		if got := r.URL.Query().Get("datatype"); got != "json" {
			t.Errorf("datatype param = %q", got)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ret":  "ok",
			"ip":   "58.16.180.3",
			"data": []string{"中国", "贵州", "安顺", "西秀", "联通", "561000", "0851", "城域网"},
		})
	}))
	defer srv.Close()

	r := New("test-token", srv.URL, time.Hour, time.Second)
	res, ok := r.Lookup("58.16.180.3")
	if !ok {
		t.Fatal("Lookup not ok")
	}
	if res.CountryCode != "CN" || res.Country != "中国" || res.Region != "贵州" || res.City != "安顺" || res.ISP != "联通" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if _, ok := r.Lookup("58.16.180.3"); !ok {
		t.Fatal("second Lookup not ok")
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("want 1 upstream call (cached), got %d", got)
	}
}

func TestLookupConcurrentSingleflight(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		time.Sleep(50 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ret": "ok", "ip": "8.8.4.4",
			"data": []string{"美国", "", "", "", "谷歌云", "", "", ""},
		})
	}))
	defer srv.Close()

	r := New("t", srv.URL, time.Hour, time.Second)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, ok := r.Lookup("8.8.4.4")
			if !ok || res.CountryCode != "US" {
				t.Errorf("concurrent lookup: ok=%v res=%+v", ok, res)
			}
		}()
	}
	wg.Wait()
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("want 1 upstream call for concurrent lookups, got %d", got)
	}
}

func TestLookupSkipsPrivateIPs(t *testing.T) {
	r := New("t", "http://127.0.0.1:1", time.Hour, 100*time.Millisecond)
	for _, ip := range []string{"127.0.0.1", "10.0.0.1", "192.168.1.10", "::1", "not-an-ip", ""} {
		if _, ok := r.Lookup(ip); ok {
			t.Fatalf("Lookup(%q) should miss", ip)
		}
	}
}

func TestFetchOneErrorResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ret": "err", "msg": "token error"})
	}))
	defer srv.Close()
	r := New("bad", srv.URL, time.Hour, time.Second)
	if _, ok := r.fetchOne(srv.URL, "1.2.3.4"); ok {
		t.Fatal("ret=err should not be ok")
	}
}

func TestFetchFallbackEndpoint(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer bad.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ret": "ok", "ip": "1.2.3.4",
			"data": []string{"美国", "", "", "", "", "", "", ""},
		})
	}))
	defer good.Close()

	r := New("t", bad.URL, time.Hour, time.Second)
	r.endpoints = []string{bad.URL, good.URL}
	res, ok := r.Lookup("1.2.3.4")
	if !ok || res.CountryCode != "US" {
		t.Fatalf("fallback lookup failed: ok=%v res=%+v", ok, res)
	}
}

func TestCountryCode(t *testing.T) {
	cases := map[string]string{
		"中国":   "CN",
		"中国香港": "HK",
		"香港":   "HK",
		"中国澳门": "MO",
		"台湾":   "TW",
		"美国":   "US",
		"日本":   "JP",
		"泛播":   "",
		"":     "",
	}
	for in, want := range cases {
		if got := CountryCode(in); got != want {
			t.Errorf("CountryCode(%q) = %q, want %q", in, got, want)
		}
	}
}

// 真实 ip138 接口冒烟测试（需要 IP138_TOKEN 环境变量，平时自动跳过）。
func TestRealIP138(t *testing.T) {
	token := os.Getenv("IP138_TOKEN")
	if token == "" {
		t.Skip("IP138_TOKEN not set")
	}
	r := New(token, "", time.Hour, 5*time.Second)
	res, ok := r.Lookup("58.16.180.3")
	if !ok || res.CountryCode != "CN" {
		t.Fatalf("real lookup failed: ok=%v res=%+v", ok, res)
	}
	t.Logf("real lookup: %+v", res)
}
