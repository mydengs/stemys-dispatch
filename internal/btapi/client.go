// Package btapi 对接宝塔面板（BT Panel）开放 API：
// 域名登记后自动完成「建站点 → 签 LE 证书 → 反代到 dispatch」，并跟踪绑定状态与漂移。
//
// 鉴权（宝塔 13.x 实测）：POST 表单参数 action + request_time + request_token=md5(request_time+token)。
// 路由形态（实测）：站点类动作走 POST /site/list（action 作为表单参数，任意 site 动作均可）；
// 证书类动作走 POST /acme（裸路径，action 作为表单参数）。
// 面板内部异常时会渲染 nginx 风格 404 页——本包将其识别为错误并带上说明。
package btapi

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// APIError 面板调用错误（携带面板消息或 HTTP 层说明）。
type APIError struct{ Msg string }

func (e *APIError) Error() string { return e.Msg }

// Client 宝塔开放 API 客户端。
type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

func NewClient(baseURL, token string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		Token:   strings.TrimSpace(token),
		HTTP:    &http.Client{}, // 单次调用超时由 context 控制
	}
}

func snippet(b []byte, n int) string {
	s := strings.TrimSpace(string(b))
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// callAny 发起一次 API 调用，返回解析后的 JSON（对象或数组均可）。
func (c *Client) callAny(route, action string, params map[string]string, timeout time.Duration) (any, error) {
	if c.BaseURL == "" || c.Token == "" {
		return nil, &APIError{Msg: "宝塔 API 地址或 token 未配置"}
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	sum := md5.Sum([]byte(ts + c.Token))
	form := url.Values{}
	form.Set("action", action)
	form.Set("request_time", ts)
	form.Set("request_token", hex.EncodeToString(sum[:]))
	for k, v := range params {
		form.Set(k, v)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+route, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, &APIError{Msg: "构造请求失败: " + err.Error()}
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, &APIError{Msg: "请求面板失败: " + err.Error()}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))

	if resp.StatusCode == 404 {
		if bytes.Contains(body, []byte("404 Not Found")) {
			return nil, &APIError{Msg: "面板返回 404 页（通常为动作内部异常，如参数缺失/方法报错）: " + snippet(body, 120)}
		}
		return nil, &APIError{Msg: "HTTP 404 on " + route + "（路由不存在？）"}
	}
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return nil, &APIError{Msg: fmt.Sprintf("HTTP %d：token 无效或 IP 不在面板 API 白名单", resp.StatusCode)}
	}
	if resp.StatusCode >= 400 {
		return nil, &APIError{Msg: fmt.Sprintf("HTTP %d: %s", resp.StatusCode, snippet(body, 160))}
	}

	var obj any
	if err := json.Unmarshal(body, &obj); err != nil {
		return nil, &APIError{Msg: "面板返回非 JSON: " + snippet(body, 160)}
	}
	// {"status": false, "msg": ...} → 业务错误
	if m, ok := obj.(map[string]any); ok {
		if st, has := m["status"]; has {
			if b, _ := st.(bool); !b {
				msg, _ := m["msg"].(string)
				if msg == "" {
					msg = "面板返回 status=false"
				}
				return obj, &APIError{Msg: "面板: " + msg}
			}
		}
	}
	return obj, nil
}

// call 调用并断言返回为 JSON 对象。
func (c *Client) call(route, action string, params map[string]string, timeout time.Duration) (map[string]any, error) {
	v, err := c.callAny(route, action, params, timeout)
	if err != nil {
		if v != nil {
			if m, ok := v.(map[string]any); ok {
				return m, err
			}
		}
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, &APIError{Msg: "面板返回不是 JSON 对象"}
	}
	return m, nil
}

// Site 调用站点模块动作（create_website_multiple / CreateProxy / AddDomain 等）。
func (c *Client) Site(action string, params map[string]string) (map[string]any, error) {
	return c.call("/site/list", action, params, 90*time.Second)
}

// Acme 调用证书模块动作（apply_cert_api / get_orders / SetCertToSite 等）。
func (c *Client) Acme(action string, params map[string]string, timeout time.Duration) (map[string]any, error) {
	return c.call("/acme", action, params, timeout)
}

// AcmeRaw 调用证书模块动作，返回原始 JSON（对象或数组）。
func (c *Client) AcmeRaw(action string, params map[string]string, timeout time.Duration) (any, error) {
	return c.callAny("/acme", action, params, timeout)
}

// Ping 连通性 + 鉴权自检：调用一个轻量站点动作，能返回 JSON 即视为通过。
func (c *Client) Ping() error {
	_, err := c.Site("list", map[string]string{"p": "1", "limit": "1"})
	return err
}

// MustJSON 序列化辅助（失败时退化为空数组 JSON）。
func MustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "[]"
	}
	return string(b)
}
