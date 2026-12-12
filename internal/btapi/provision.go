package btapi

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"stemys/dispatch/internal/store"
)

// 绑定状态机：pending → dns → site → cert → proxy → ok；异常态 failed / lost。
const (
	StPending = "pending"
	StDNS     = "dns"
	StSite    = "site"
	StCert    = "cert"
	StProxy   = "proxy"
	StOK      = "ok"
	StFailed  = "failed"
	StLost    = "lost"
)

var statusZH = map[string]string{
	StPending: "待部署", StDNS: "等DNS解析", StSite: "站点已建", StCert: "证书完成",
	StProxy: "反代完成", StOK: "已上线", StFailed: "失败", StLost: "绑定丢失",
}

// StatusZH 状态码 → 中文标签（后台展示用）。
func StatusZH(s string) string {
	if v, ok := statusZH[s]; ok {
		return v
	}
	return s
}

// Provisioner 域名 → 宝塔一键部署编排器。
//
// 部署链（全部幂等，可反复触发）：
//  1. DNS 解析检查（未解析 → dns 状态，后台定时器自动重试）
//  2. 宝塔建站点（已存在则复用；站点库直读 site.db 定位 id/path）
//  3. 签 LE 证书（http 文件验证；证书落盘 /www/server/panel/vhost/cert/<站点>/）
//  4. 建反代到 dispatch（CreateProxy，todomain=$http_host 保留原始 Host 供分发引擎按域匹配）
type Provisioner struct {
	DB *store.DB
	// ProxyURL 反代目标（dispatch 监听地址），如 http://127.0.0.1:8801。由 main 按 listen 配置注入。
	ProxyURL string

	mu    sync.Mutex // 串行化部署链：避免并发签证书/写 sqlite 相撞
	once  sync.Once
	queue chan string
}

func NewProvisioner(db *store.DB) *Provisioner {
	return &Provisioner{DB: db, ProxyURL: "http://127.0.0.1:8801", queue: make(chan string, 256)}
}

// ---- 运行配置（全部存 site_config，后台可视化修改） ----

func (p *Provisioner) cfg(key, def string) string { return p.DB.GetConfig(key, def) }
func (p *Provisioner) APIURL() string             { return p.cfg("bt_api_url", "http://127.0.0.1:36536") }
func (p *Provisioner) APIToken() string           { return p.cfg("bt_api_token", "") }
func (p *Provisioner) SiteDBPath() string {
	return p.cfg("bt_site_db", "/www/server/panel/data/db/site.db")
}
func (p *Provisioner) CertDir() string { return p.cfg("bt_cert_dir", "/www/server/panel/vhost/cert") }
func (p *Provisioner) VhostDir() string {
	return p.cfg("bt_vhost_dir", "/www/server/panel/vhost/nginx")
}
func (p *Provisioner) AutoEnabled() bool { return p.cfg("bt_auto_provision", "0") == "1" }

func (p *Provisioner) newClient() (*Client, error) {
	if p.APIToken() == "" {
		return nil, &APIError{Msg: "未配置宝塔 API token（后台「宝塔同步」页填写，宝塔面板设置→API→开启）"}
	}
	return NewClient(p.APIURL(), p.APIToken()), nil
}

// Test 连通性自检（后台「测试连接」按钮）。
func (p *Provisioner) Test() error {
	c, err := p.newClient()
	if err != nil {
		return err
	}
	return c.Ping()
}

// ---- 异步队列 ----

// Trigger 把域名加入部署队列（异步执行；队列满时丢弃并告警，可手动再触发）。
func (p *Provisioner) Trigger(host string) {
	host = normalizeHost(host)
	if host == "" {
		return
	}
	if strings.HasPrefix(host, "*.") {
		log.Printf("[bt] 泛域名 %s 暂不支持自动部署（宝塔建站点不接受 *，泛证书需 DNS 验证），请在宝塔手动处理", host)
		return
	}
	p.once.Do(p.startWorker)
	select {
	case p.queue <- host:
	default:
		log.Printf("[bt] 部署队列已满，%s 本次丢弃（可稍后手动重试）", host)
	}
}

func (p *Provisioner) startWorker() {
	go func() {
		for host := range p.queue {
			p.mu.Lock()
			err := p.Provision(host)
			p.mu.Unlock()
			if err != nil {
				log.Printf("[bt] 部署 %s 未完成: %v", host, err)
			} else {
				log.Printf("[bt] 部署 %s 完成", host)
			}
		}
	}()
}

// Loop 后台定时器：定期重试未完成绑定 + 检查已上线绑定的漂移（宝塔侧被删则标记丢失）。
func (p *Provisioner) Loop(interval time.Duration) {
	p.once.Do(p.startWorker)
	t := time.NewTicker(interval)
	defer t.Stop()
	for range t.C {
		p.safe(func() { p.RetryPending() })
		p.safe(func() { p.CheckDrift() })
	}
}

func (p *Provisioner) safe(fn func()) {
	defer func() {
		if e := recover(); e != nil {
			log.Printf("[bt] 定时器异常: %v", e)
		}
	}()
	fn()
}

func normalizeHost(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	h = strings.TrimPrefix(h, "https://")
	h = strings.TrimPrefix(h, "http://")
	return strings.Trim(h, "/")
}

// ---- 站点库（宝塔 v13 分库：sites/domain 在 data/db/site.db） ----

func openSiteDB(path string) (*sql.DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("找不到宝塔站点库 %s（可在后台「宝塔同步」修改路径）", path)
	}
	dsn := path + "?_pragma=busy_timeout(8000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// findSite 按任一绑定域名反查宝塔站点（domain.pid → sites.id）。
func findSite(sdb *sql.DB, hosts []string) (id int64, name, path string, err error) {
	if len(hosts) == 0 {
		return 0, "", "", sql.ErrNoRows
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(hosts)), ",")
	q := fmt.Sprintf(`SELECT s.id, s.name, s.path FROM sites s JOIN domain d ON d.pid = s.id WHERE d.name IN (%s) ORDER BY s.id LIMIT 1`, ph)
	args := make([]any, len(hosts))
	for i, h := range hosts {
		args[i] = h
	}
	err = sdb.QueryRow(q, args...).Scan(&id, &name, &path)
	return
}

// boundDomains 该站点在宝塔 domain 表里绑定的全部域名。
func boundDomains(sdb *sql.DB, siteID int64) []string {
	rows, err := sdb.Query(`SELECT name FROM domain WHERE pid = ?`, siteID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if rows.Scan(&s) == nil {
			out = append(out, s)
		}
	}
	return out
}

// ---- DNS ----

func resolves(host string) bool {
	r := &net.Resolver{PreferGo: true}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	_, err := r.LookupHost(ctx, host)
	return err == nil
}

// ---- 证书 / 反代落盘检查 ----

func certExists(siteName string, certDir string) bool {
	dir := filepath.Join(certDir, siteName)
	_, e1 := os.Stat(filepath.Join(dir, "fullchain.pem"))
	_, e2 := os.Stat(filepath.Join(dir, "privkey.pem"))
	return e1 == nil && e2 == nil
}

// vhostHasProxy 检查站点 vhost 主文件里是否已有指向 ProxyURL 的 proxy_pass。
func vhostHasProxy(vhostDir, siteName, proxyURL string) bool {
	b, err := os.ReadFile(filepath.Join(vhostDir, siteName+".conf"))
	if err != nil {
		return false
	}
	s := string(b)
	if !strings.Contains(s, "proxy_pass") {
		return false
	}
	// proxy_pass 目标可能是 http://127.0.0.1:8801 或带斜杠变体——比对 host:port 即可
	target := strings.TrimPrefix(strings.TrimPrefix(proxyURL, "https://"), "http://")
	target = strings.TrimSuffix(target, "/")
	return strings.Contains(s, target)
}

// findOrderIndex 在 get_orders 返回的任意 JSON 结构里递归找含目标域名的订单 index/id。
func findOrderIndex(v any, host string) (string, bool) {
	switch t := v.(type) {
	case map[string]any:
		hit := false
		if arr, ok := t["domains"].([]any); ok {
			for _, d := range arr {
				if s, ok := d.(string); ok && strings.Contains(s, host) {
					hit = true
					break
				}
			}
		}
		if hit {
			for _, k := range []string{"index", "id", "order_id"} {
				if x, ok := t[k]; ok {
					switch n := x.(type) {
					case float64:
						return fmt.Sprintf("%d", int64(n)), true
					case string:
						return n, true
					}
				}
			}
		}
		for _, x := range t {
			if s, ok := findOrderIndex(x, host); ok {
				return s, true
			}
		}
	case []any:
		for _, x := range t {
			if s, ok := findOrderIndex(x, host); ok {
				return s, true
			}
		}
	}
	return "", false
}

// trySetCertToSite 尽力把签发的证书挂到站点（面板 UI 记账用；证书文件已落盘即算成功，此处失败不阻塞）。
func (p *Provisioner) trySetCertToSite(c *Client, siteName, host string) {
	v, err := c.AcmeRaw("get_orders", map[string]string{}, 30*time.Second)
	if err != nil {
		return
	}
	idx, ok := findOrderIndex(v, host)
	if !ok {
		return // 无待安装订单：apply_cert_api 已同步装好，正常
	}
	if _, err := c.Acme("SetCertToSite", map[string]string{"index": idx, "siteName": siteName}, 30*time.Second); err != nil {
		log.Printf("[bt] SetCertToSite(%s) 失败（不阻塞）: %v", siteName, err)
	}
}

// ---- 主流程 ----

// Provision 对单个域名执行完整部署链（幂等）。错误即失败原因，绑定表记录状态。
func (p *Provisioner) Provision(host string) error {
	host = normalizeHost(host)
	b, err := p.DB.GetBTBinding(host)
	if err != nil {
		return err
	}
	if b == nil {
		b = &store.BTBinding{Host: host, Status: StPending}
		if err := p.DB.SaveBTBinding(b); err != nil {
			return err
		}
	}
	// www 变体：解析得到就一并建进同站点同证书
	domains := []string{host}
	if www := "www." + host; resolves(www) {
		domains = append(domains, www)
	}

	fail := func(status, msg string) error {
		b.Status, b.LastError = status, msg
		b.Retries++
		_ = p.DB.SaveBTBinding(b)
		return fmt.Errorf("%s", msg)
	}

	// 1. DNS
	if !resolves(host) {
		return fail(StDNS, "域名尚未解析到本机（A 记录生效后定时器会自动继续）: "+host)
	}

	// 2. 站点：先查宝塔站点库，没有就通过 API 创建
	sdb, err := openSiteDB(p.SiteDBPath())
	if err != nil {
		return fail(StFailed, err.Error())
	}
	defer sdb.Close()

	siteID, siteName, sitePath, err := findSite(sdb, domains)
	if err != nil {
		c, cerr := p.newClient()
		if cerr != nil {
			return fail(StFailed, cerr.Error())
		}
		content := strings.Join(domains, ",") + "|0|0|0|00" // 域名|路径(自动)|ftp|sql|PHP版本(纯静态)
		if _, cerr = c.Site("create_website_multiple", map[string]string{
			"create_type":      "txt",
			"websites_content": MustJSON([]string{content}),
		}); cerr != nil {
			// 「域名已存在」类报错也继续反查：站点可能已在（历史或手工建过）
			siteID, siteName, sitePath, err = findSite(sdb, domains)
			if err != nil {
				return fail(StSite, "建站失败: "+cerr.Error())
			}
		} else {
			siteID, siteName, sitePath, err = findSite(sdb, domains)
			if err != nil {
				return fail(StSite, "建站接口返回成功，但站点库中找不到该站点（id/name 未落库？）")
			}
		}
	}
	b.SiteID, b.SitePath = siteID, sitePath
	b.Status, b.LastError = StSite, ""
	_ = p.DB.SaveBTBinding(b)
	if siteName == "" {
		siteName = host
	}

	// 3. 证书：磁盘已有 fullchain+privkey 即跳过；否则走 apply_cert_api（http 文件验证，同步签发）
	if !certExists(siteName, p.CertDir()) {
		c, cerr := p.newClient()
		if cerr != nil {
			return fail(StCert, cerr.Error())
		}
		// 证书记录该站点绑定的全部域名（过滤掉解析不了的，LE http-01 要求全部可达）
		certDomains := boundDomains(sdb, siteID)
		if len(certDomains) == 0 {
			certDomains = domains
		}
		var ok []string
		for _, d := range certDomains {
			if resolves(d) {
				ok = append(ok, d)
			}
		}
		if len(ok) == 0 {
			ok = domains
		}
		if _, cerr = c.Acme("apply_cert_api", map[string]string{
			"id":        fmt.Sprintf("%d", siteID),
			"domains":   MustJSON(ok),
			"auth_type": "http",
			"auth_to":   sitePath,
		}, 320*time.Second); cerr != nil && !certExists(siteName, p.CertDir()) {
			return fail(StCert, "签发证书失败: "+cerr.Error())
		}
		if !certExists(siteName, p.CertDir()) {
			return fail(StCert, "签发证书失败：接口未报错但证书未落盘 "+filepath.Join(p.CertDir(), siteName))
		}
		p.trySetCertToSite(c, siteName, host)
	}
	b.CertOK = true
	b.Status = StCert
	_ = p.DB.SaveBTBinding(b)

	// 4. 反代到 dispatch（todomain=$http_host：保留访客原始 Host，分发引擎按 Host 匹配域名池）
	if !vhostHasProxy(p.VhostDir(), siteName, p.ProxyURL) {
		c, cerr := p.newClient()
		if cerr != nil {
			return fail(StProxy, cerr.Error())
		}
		if _, cerr = c.Site("CreateProxy", map[string]string{
			"sitename":  siteName,
			"proxyname": "dispatch",
			"proxydir":  "/",
			"proxysite": p.ProxyURL,
			"todomain":  "$http_host",
			"type":      "1",
			"cache":     "0",
			"subfilter": "[]",
			"advanced":  "0",
			"cachetime": "0",
		}); cerr != nil && !vhostHasProxy(p.VhostDir(), siteName, p.ProxyURL) {
			return fail(StProxy, "创建反代失败: "+cerr.Error())
		}
	}
	b.ProxyOK = true
	b.Status, b.LastError, b.Retries = StOK, "", 0
	_ = p.DB.SaveBTBinding(b)
	return nil
}

// ---- 定时任务 ----

// RetryPending 重试所有未上线绑定（dns 等待放宽到 50 次；其它 10 次封顶，失败态也重试——宝塔侧可能已修好）。
func (p *Provisioner) RetryPending() {
	list, err := p.DB.ListBTBindings()
	if err != nil {
		return
	}
	maxRetry := 10
	for _, b := range list {
		if b.Status == StOK {
			continue
		}
		limit := maxRetry
		if b.Status == StDNS {
			limit = 50
		}
		if b.Retries >= limit {
			continue
		}
		p.Trigger(b.Host)
	}
}

// CheckDrift 已上线绑定漂移检查：宝塔侧站点行或 vhost 文件被删 → 标记「绑定丢失」，等人工/定时器重建。
func (p *Provisioner) CheckDrift() {
	list, err := p.DB.ListBTBindings()
	if err != nil {
		return
	}
	sdb, err := openSiteDB(p.SiteDBPath())
	if err != nil {
		return
	}
	defer sdb.Close()
	for i := range list {
		b := &list[i]
		if b.Status != StOK {
			continue
		}
		_, name, _, err := findSite(sdb, []string{b.Host})
		gone := err != nil
		if !gone {
			if _, e := os.Stat(filepath.Join(p.VhostDir(), name+".conf")); e != nil {
				gone = true
			}
		}
		if gone {
			b.Status, b.LastError = StLost, "宝塔侧站点或 vhost 配置丢失（被删除/改动），点「部署」可重建"
			_ = p.DB.SaveBTBinding(b)
			log.Printf("[bt] 漂移: %s 绑定丢失", b.Host)
		}
	}
}
