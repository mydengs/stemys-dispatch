# 入口域名分发系统 · Go

**用途**：防 GFW 及省级防火墙屏蔽入口域名、防各大厂商（腾讯/QQ浏览器、UC、手机厂商自带浏览器等）安全爬虫采集入口站点信息导致域名被打标屏蔽的「发射/分发」入口系统。

工作方式：多入口域名承接 → 按渠道(utm/微信/QQ/抖音)、地域、设备分流 → 302 到落地页（支持泛域名 + **每个访客随机前缀**）→ 滑块人机闸门 → 记录点击 → 后台看数据；并提供带 **HMAC 签名 + 有效期 + 次数上限** 的分享链接。

> 防封/防采集三层：
> 1. **域名池**：入口域名批量导入，被封就在后台「停用」换下一个（域名+campaign 绑定即时生效）；
> 2. **滑块验证闸门**：入口先出验证页，302 跳转只在真实浏览器（能执行 JS、通过滑块）后才发生——非 JS 爬虫跟不进跳转链，采不到落地域名池；
> 3. **爬虫伪装页（decoy）**：识别为爬虫/安全探测/浏览器 prefetch 的请求直接看到中性「维护公告」页，不出验证弹窗、不出 302、noindex，采集不到分发行为；厂商爬虫 UA 在后台可自定义补充。
>
> 原型参考目录 `../redirect-lab` 中未搬入的部分：按天换入口子域、按秒过期链接（需要 DNS/证书自动签发与监控配套，可作为后续扩展）。

---

## 功能

| 模块 | 说明 |
|------|------|
| 多域名承接 | 后台登记域名，每个域名绑定一个 `campaign`；访客经该域名进来只用对应 campaign 的落地页分流 |
| 渠道分流 | 优先读 `utm_source`；否则按 UA/Referer 识别 微信 / QQ / 抖音 / 直连 |
| 地域分流 | 优先级：`CF-IPCountry` / `X-Country-Code` 等 CDN/nginx 注入的国家码 → 启用了 ip138 API 时按访客 IP 查归属地（带缓存）→ 后台「设置→地域兜底」`default_country` → ZZ。头为空或为 `CN` 时调用 ip138 补全国家/省份；其他国家头存在时不查 API。支持中国大陆按省份细分落地（可多选），也支持「全部地区」 |
| 设备分流 | mobile / tablet / desktop |
| 规则匹配 | campaign + 设备 + 国家 + 省份（仅中国大陆，可多选）+ 渠道，`priority` 高者优先，同级 `weight` 权重随机（可做 A/B）；campaign 在落地页表单里是**下拉选择**（选项实时从域名池生成、标注代表域名，防手滑打错；旧值/池外值有「当前值」兜底选项不会被覆盖） |
| 泛域名落地 | 落地地址可直接填 URL，也可写泛域名根（`a.b.com` / `*.a.b.com`）+ 路径；前缀支持两种模式：**每次访问随机**（每个访客拿到不同的 `随机字母数字.a.b.com`）或固定前缀（🎲 一键生成） |
| 点击统计 | 每次访问落库（设备/国家/渠道/utm/来源/UA/IP哈希），后台概览 + 明细 |
| 反作弊 | 识别常见爬虫/无 UA 流量，标记为 bot，不计入有效率 |
| 人机验证 | 进入分发入口前先出「请慢速滑动完成验证再松手」滑块验证（暗色安全验证弹窗），通过后签发 2h 通行 cookie；可在配置里关闭 |
| 防采集伪装 | 爬虫/厂商安全探测/浏览器 prefetch 请求 → 直接返回中性「维护公告」页（无验证弹窗、无 302、noindex）；UA 关键字后台可自定义，命中落库可观察 |
| 分享链接 | `HMAC 签名（防篡改）+ 有效期 + 访问次数上限（防刷）`，适合私域/KOL 专属追踪 |
| 后台 | 登录鉴权、域名/落地页/分享链接 CRUD、数据看板、改密 |

## 目录

```
dispatch/
├── main.go                      # 启动、路由、分发/分享 处理器
├── expired.go                   # “链接失效/过期”提示页
├── internal/
│   ├── store/store.go           # SQLite 持久化 + 迁移 + 统计聚合
│   ├── dispatch/engine.go       # 设备/地域/渠道识别、规则匹配、点击组装
│   ├── sign/sign.go             # 分享链接 HMAC 签名/校验
│   └── admin/                   # 后台：登录、CRUD、统计、模板、静态资源
├── config.json                  # 运行配置（listen/dbpath/secret/fallback_url）
├── nginx.conf.example           # 多域名反代示例
├── Makefile
└── deploy/dispatch.service      # systemd 单元
```

## 快速开始

```bash
cd dispatch
make tidy      # 拉依赖
make build     # 生成 ./dispatch
mkdir -p devdata
./dispatch config.json
# 打开 http://127.0.0.1:8801/admin   默认 admin / admin123 （登录后立即改密）
```

首次运行会自动建库建表、创建默认管理员。

**上线前务必**：改 `config.json` 里的 `secret`（固定成一段长随机串，否则重启后旧分享链接全部失效）、改默认管理员密码。

## 后台使用流程

1. **域名**：添加承接域名（如 `shop.example.com`），填 campaign（如 `双11`）。
2. **落地页**：加若干落地页，填 URL、campaign（要和域名一致）、设备/国家/渠道、priority、weight。
3. 用 nginx 把域名反代到本服务（见 `nginx.conf.example`），访问 `https://shop.example.com/?utm_source=wechat` 即按规则 302 到对应落地页。
4. **分享链接**：为某落地页生成带有效期的分享链接，发给私域/KOL，后台能看到每个链接的访问量。

分流规则示例：

| 落地页 | campaign | 设备 | 国家 | 渠道 | priority | weight |
|--------|----------|------|------|------|---------:|-------:|
| 移动-微信版 | 双11 | mobile | * | wechat | 10 | 1 |
| 移动-抖音版 | 双11 | mobile | * | douyin | 10 | 1 |
| 移动-通用版A | 双11 | mobile | * | * | 5 | 1 |
| 移动-通用版B（A/B）| 双11 | mobile | * | * | 5 | 1 |
| 桌面兜底 | 双11 | desktop | * | * | 1 | 1 |

### 泛域名落地（`*.a.b.com`）

落地地址有两种填法：

- **直接 URL**：`https://shop.example.com/activity/a`
- **泛域名**：填「泛域名根」`a.b.com`（或 `*.a.b.com`，会自动去掉 `*.`）+「路径」`/baidu`，再选前缀模式：
  - **每次访问随机前缀**（默认推荐）：每个访客进来现场生成一个全新的 `字母+数字` 前缀（8~11 位），
    访客 A 可能拿到 `uybwwq0g.a.b.com/baidu`，访客 B 拿到 `kcfva6ln529.a.b.com/baidu`——**人人不同**；
    后台「点击明细」会记录每个访客实际跳转的落地地址，可核对。
    前缀匹配对**每个访客独立成立**：A、B 两个访客首次进入各拿各的全新前缀，互不相同、互不影响。
    另有「**落地地址有效时间**」开关（默认关）：关闭 = 任何人每次进来都重新随机；开启并选时长后，
    仅「该访客本人」在有效期内回访沿用**他自己的**前缀（每次回访自动续期，即「访问后 N 时间内有效」），超期再来才换全新的。
    访客身份凭入口域下发的签名 cookie（`lp`，HMAC 防篡改、HttpOnly）识别，不依赖 IP（换网络也延续）；开关关闭时残留 lp 会被顺手清除。
    直连非 80/443 端口调试时浏览器 Host 会带端口，引擎匹配登记域名前已自动剥除端口。
  - **固定前缀**：所有访客共用同一个前缀（点 🎲 可一键生成一个，如 `asfsdg112t`）。

前缀只是"名字随机"，落地内容完全相同（都落到 `a.b.com` 泛解析指向的那台落地站 + 指定路径）。

要让这套生效，你需要：

1. **DNS 泛解析**：`*.a.b.com` → 你的服务器 IP（随机模式下这是硬前提，因为前缀不可预知）；
2. **泛域名证书**（如 Let's Encrypt `*.a.b.com`）+ 落地服务器 vhost 通配承接所有子域（nginx `server_name *.a.b.com;`）；
3. 本系统只负责**把访客 302 到该地址**，落地内容由那台落地站提供。

**承接域名也支持泛域名**：域名表里可直接登记 `*.a.b.com`，之后任何 `xxx.a.b.com` 的访问都会归到它绑定的 campaign（深层 `q.q.a.b.com` 也匹配，取后缀最长的规则）。

## 分流判定顺序

`Host → 域名表取 campaign`（未登记则 campaign 为空）→ 过滤 enabled 且 campaign 匹配的 offer →
按 `设备`、`国家`、`渠道` 过滤 → 取最高 `priority` → 同级按 `weight` 加权随机 → 302 到 URL。

## 反作弊说明

- 常见爬虫 UA（bot/spider/curl/headless 等）标记 `bot=1`，看板“有效率”只算非 bot。
- IP 以 SHA-256 哈希存储，不落明文，兼顾统计与隐私。
- 需要更强风控（点击去重、IP 频率限制、设备指纹）可在此基础扩展。

## 人机验证（滑块）

进入分发入口与分享链接（`/` 等非 `/admin` 路径，含 `/s/`）时，若未持有通行 cookie，先返回暗色「安全验证」弹窗页：
标题 + SSL加密/安全防护/隐私保护三图标 + 黄色圆形滑块（提示「请慢速滑动完成验证再松手」，轨道文字"向右滑动验证"）。用户拖到最右后：

1. 前端采集拖动轨迹（pointer 采样，25ms 节流）连同 `challenge id` + 进度比例提交到 `/captcha/verify`；
2. 服务端四重校验：比例 ≥ 97%、距挑战创建 ≥ 400ms、**轨迹质量**（≥8 个采样点、跨 ≥450ms、逐段位移有变化——拦两点瞬移与匀速直线脚本）、未过期一次性；
3. 通过则签发 HMAC 签名通行 cookie `hum`（有效期 2 小时），随后 `location.reload()` 进入正常分流；此后 2 小时内同一浏览器不再验证。

- 关闭验证：`config.json` 设 `"disable_captcha": true` 并重启。
- 相关接口：`GET /captcha/challenge`（拿 id）、`POST /captcha/verify`（校验发 cookie）。
- 说明：这是「拖到底」式的轻量人机验证，能挡掉大部分无头脚本/爬虫；若对抗更强的自动化，可后续接入点选/拼图/极验等。

## 地域识别（ip138 API，可选）

访客国家判定顺序：

1. 请求头 `CF-IPCountry` / `X-Country-Code` / `X-Geo-Country` / `X-Country`（CDN 或 nginx geoip 注入）——有值即用；头为非 `CN` 时不再调用 API
2. 启用 ip138 时，用访客 IP 调 `https://api.ipshudi.com/ipdata/`（默认，国内优化；失败回落 `https://api.ip138.com/ipdata/`），请求头带 `token`。头为空或头为 `CN` 时都会查询（`CN` 头需要补全省份，供省份细分落地）
3. 后台「设置 → 地域识别」的默认国家码 `default_country`
4. 仍无 → `ZZ`

ip138 返回中文归属地（国家/省/市/区县/运营商），程序把中文国名映射为 ISO 国家码（如 中国→CN、美国→US、中国香港→HK）后再参与 `offer.Country` 匹配；省份去掉「省/市/自治区/特别行政区」后缀统一为短名（如 贵州省→贵州、广西壮族自治区→广西）。

### 中国大陆省份细分落地

- 落地页表单的「国家 / 地区」选择「中国大陆」后，会出现省份勾选（31 个省级行政区，可多选；港澳台请直接选对应的国家/地区选项）；不勾选或勾「全部地区」= `province=*`，即按国家整体落地（原有行为）。
- 匹配规则：`offer.Province` 为空/`*` 匹配任意省份（含省份未知）；设为具体省份列表时只匹配访客省份在列表内的访问。
- 优先级仍按 `priority`：例如「中国·贵州」priority 10、「中国·全部地区」priority 1 → 贵州访客命中前者，其他省份命中后者。
- 访客省份来自 ip138；若请求头只有国家（如 Cloudflare 注 `CF-IPCountry=CN`）且未启用 ip138，省份为空，只会命中「全部地区」规则。
- 后台「点击明细」的「国家/省份」列会显示访客省份。

- **配置方式**：后台「设置 → 地域识别」填 token 并勾选启用，保存立即生效、重启自动加载（存 `site_config`）；也可在 `config.json` 写 `ip138_token`（仅在 `site_config` 尚未保存过 token 时作为初始值播种）。`ip138_endpoint` 留空用默认线路，`ip138_ttl_hours`（默认 24）为单 IP 缓存时长，`ip138_timeout_ms`（默认 1500）为单次上游超时。
- **性能保护**：带 TTL 内存缓存（上限 5 万条）+ 同 IP 并发请求去重（singleflight）；私有/回环 IP 不查；API 失败/超时直接降级到 `default_country` / `ZZ`，不阻塞入口。
- **说明**：ip138 的 `oid`/`mid` 仅用于前端 JSONP 的 `sign` 方式；服务端用请求头 `token` 方式，不需要 `oid`/`mid`。token 属于密钥，不要提交到仓库。

## 防采集伪装（decoy）

针对厂商安全爬虫/探测（QQ/微信安全中心、微信分享链接卡片预览、UC、vivo/三星/苹果等自带浏览器的「秒开」预取与安全检测）与通用爬虫，四层判定：

- **IP/CIDR 黑名单（最硬）**：后台每行一个 CIDR（`blocker_cidrs`，已预置腾讯云等公告段）。厂商云侧检测来自机房 IP，真实用户来自家宽/4G——命中 IP 段**无条件伪装，UA 伪装失效**（按「点击明细」观察继续补充）；注意 `X-Forwarded-For`/`CF-Connecting-IP` 透传真实访客 IP，nginx 反代时必须正确设置。
- **UA 关键字（通用）**：内置 bot/spider/crawler/无头工具等规则 ＋ 后台每行一个补充关键字（包含匹配）。
- **厂商探针 UA（内置，专治不含 bot 字样的抓取器）**：`TencentSecurityTicker`（QQ浏览器安全检测）、`QQExternal`、`WeChatShareLinkNewSmartPreview`/`WeChatURLSecurityTicker`（微信分享卡片预览/链接安全）、`GoogleOther`、`WhatsApp/`、`ChatGPT-Agent`、`SkypeUriPreview`、`LinkPreview` 等，见 `internal/dispatch/engine.go` 的 `vendorProbeSubstrings`。
- **预取/探测请求头与方法**：`Purpose/Sec-Purpose/X-Purpose` 值为 `prefetch|unload|preview|instant|display|unsafe-url` 的浏览器预取（三星/vivo/Safari 链接预览等）算探测；**HEAD、OPTIONS 试探一律按探测处理**（链接检测器偏爱 HEAD 跟 302，真实浏览器导航只有 GET）。

命中后返回**中性页**（200、无验证弹窗、无 302、`X-Robots-Tag: noindex`），采集方看不到分发行为与落地域名；`/s/` 分享链接同样先过「伪装 → 滑块」双闸门才给 302，厂商爬虫探分享链接也吃不到落地跳转：

- 未自定义文案时，内置 **4 套不同风格模板随机轮换**（维护公告/系统升级通知/站点信息/资讯速览），页面指纹不固定；
- 后台「设置 → 防采集伪装」填了「伪装页标题」才固定使用自定义文案（正文可空）；清空标题即恢复模板轮换；
- 每次命中落库（`clicks.landing='decoy'`、`bot=1`），「点击明细」即「谁在采我」观测面板；
- 开关：`anti_crawl_enabled`（默认开），改动即时生效无需重启。
- 入口卫生：`GET /robots.txt` 恒返 `Disallow: /`、全站响应带 `X-Robots-Tag: noindex`（验证页/伪装页不会被搜索引擎收录）；`/favicon.ico` 直供透明小图标——两者都不进分发逻辑、不记点击（修掉「访客开页 + favicon 被计两次点击」的双计问题）。
- 渠道归因加固：微信/QQ/抖音 webview 的 `X-Requested-With` 包名头（`com.tencent.mm` 等）参与渠道判定，X5 内核改写 UA 时仍可正确归因。

**运维套路**：投放新入口域名 → 看点击明细里高频且从不完成验证的 UA/IP → IP 进 CIDR 列表、UA 特征进关键字列表 → 入口对厂商探测呈现轮换公告页，对真实访客照常验证+分发。某入口被防火墙封：后台「停用」该域名，启用池里下一个（域名池批量导入），投放链接换域名即可。

## 网络类型闸门（只放行运营商真实接入）

按出口 IP 判断访客是否「运营商接入」——≈真实家宽/4G/5G，与云机房/政企专线/教育网/VPN 出口区分。三层判定（优先级从高到低）：

1. 机房黑名单 `blocker_cidrs` → **deny**（爬虫伪装规则本来就先命中它）；
2. 运营商白名单 `carrier_cidrs` → **carrier**（已预置电信 AS4134、联通 AS4837/AS9929、移动 AS9808、鹏博士、长城宽带的 IRR 公告前缀聚合表约 1743 条，含 `240e::/20`、`2408:8000::/20`、`2409:8000::/21` 等 IPv6 大段；广电/教育网/企业专线不在默认表内，按需补充）；
3. 都不命中 → **other（白名单外）**。

模式（后台「设置 → 网络类型闸门」三选，`site_config.carrier_gate`）：

- `关闭`：不判定；`观察`（默认）：照常放行，只在「点击明细→网络类型」列记录分类；
- `严格`：白名单外访客**一律吃伪装页**，连验证弹窗都不给（deny 类本就走爬虫伪装）——新干净域名上线的标准姿势。

**新域名投放套路**：严格模式下 GFW/厂商机器人从机房 IP 来 → 永远只能看到轮换公告页；真人从运营商接入 → 验证+分发。先用「观察」跑几天，把明细里「白名单外」却像真人的网段（能过验证、有落地点击）补进白名单（如广电、教育网、公司专线用户群），再切「严格」。

**能力边界（诚实声明）**：同一运营商池内，4G/5G 基站出口与家宽**无法用 IP 精确区分**（两者共享公告前缀段）；挂在运营商线路上的 IDC 会被算进白名单（由机房黑名单兜底）。能可靠区分的是「运营商接入 vs 非运营商出口」。

## 宝塔同步（登记域名后自动建站 / 签证书 / 反代）

解决「第 1 层逻辑注册（domains 表）与第 2 层物理绑定（vhost/证书/反代）脱节」：在后台登记域名后，本服务通过**宝塔面板开放 API** 自动完成物理绑定，全程无需登录面板手工点。

**前提**：目标机装宝塔面板（11+，实测 13.0.0），面板设置 → API → 开启，拿到 token；域名 A 记录指向本机（DNS 这一步宝塔 API 管不到，需手动或自行接 DNS 服务商 API）。

**启用**：后台 →「宝塔同步」页 → 填面板 API 地址（默认 `http://127.0.0.1:36536`）与 token → 「测试连接」→ 勾选「新增/导入域名时自动部署」→ 保存。

**部署链（全部幂等，可反复触发）**：

1. **DNS 检查**：域名未解析 → 状态「等DNS解析」，后台定时器每 5 分钟自动重试（最多 50 次）；`www.` 变体解析得到则一并并入同站点同证书；
2. **建站点**：`create_website_multiple`（纯静态站点，路径/FTP/数据库全免）；宝塔侧已存在的站点/域名自动复用（直读宝塔站点库 `data/db/site.db` 反查站点 id/path）；
3. **签证书**：`apply_cert_api`（Let's Encrypt，HTTP 文件验证，无需面板里预配 DNS API）；证书落盘 `/www/server/panel/vhost/cert/<站点>/`，磁盘已有证书即跳过；
4. **建反代**：`CreateProxy` → `127.0.0.1:<listen端口>`，**`todomain=$http_host` 保留访客原始 Host**——分发引擎靠 Host 匹配域名池与 campaign，这是整条链最关键的一个参数。

**漂移检测**：定时器每 5 分钟核对已上线绑定的宝塔站点行与 vhost 文件；面板侧被删 → 标「绑定丢失」，点「部署」一键重建。

**运行配置**（全部存 `site_config`，后台可视化改，重启不丢）：

| 键 | 默认 | 说明 |
|---|---|---|
| `bt_api_url` | `http://127.0.0.1:36536` | 面板地址（跨机部署填面板实际可达地址） |
| `bt_api_token` | 空 | 面板 API token（md5(request_time+token) 签名） |
| `bt_auto_provision` | `0` | `1`=新增/批量导入域名时自动排队部署 |
| `bt_site_db` | `/www/server/panel/data/db/site.db` | 宝塔站点库（v13 分库；反查站点 id 用） |
| `bt_cert_dir` | `/www/server/panel/vhost/cert` | 证书目录（磁盘幂等判据） |
| `bt_vhost_dir` | `/www/server/panel/vhost/nginx` | vhost 目录（反代幂等判据） |

**注意**：泛域名（`*.xxx`）不支持自动部署——宝塔建站点不接受 `*`，泛证书需 DNS-01 验证；请在宝塔手动处理。LE 速率限制按根域计（每根域每周 50 张证书），散域名池各算各的，正常投放规模无压力。签证书为同步调用（约 10~120 秒），部署在后台队列串行执行，不阻塞 HTTP 服务。

**手工验证清单**（部署完一个域名后）：

```bash
# 1. 宝塔侧站点/证书/vhost 是否生成
sqlite3 /www/server/panel/data/db/site.db "SELECT id,name,path FROM sites;"
ls /www/server/panel/vhost/cert/<域名>/ /www/server/panel/vhost/nginx/<域名>.conf
# 2. vhost 是否反代到本服务且保留 Host
grep -n "proxy_pass\|proxy_set_header Host" /www/server/panel/vhost/nginx/<域名>.conf
# 3. 全链实测（外部 DNS 生效后）
curl -sI https://<域名>/ -H 'Host: <域名>' --resolve <域名>:443:127.0.0.1   # 应 302 到落地页
curl -sk https://<域名>/ --resolve <域名>:443:127.0.0.1 -o /dev/null -w '%{http_code}\n'
```

## 部署

见 `nginx.conf.example`（反代 + 传 Host/国家头）和 `deploy/dispatch.service`（systemd）。

### 最低 VPS 配置（基于实测，非估拍）

实测足迹：常驻内存 **~17 MB**（RSS）、空闲 CPU 0.0%、单请求处理 **1~5 ms**（含 1700+ 条白/黑名单 CIDR 逐条匹配）、静态二进制 19 MB、111 条点击的 SQLite 库仅 120 KB。入口只做「验证 + 302」，**不承载落地页内容带宽**——每次访客约 2~4 个请求（页面 + favicon + 滑块接口），合计 1~3 KB/次，1 个月 100 万点击的入口流量 <10 GB。

| 档位 | 配置 | 说明 |
|---|---|---|
| 最低可跑 | 1 vCPU / 512 MB / 10 GB 盘 | 单进程绑余量充足；月千万级点击也够 |
| 推荐 | 1 vCPU / 1 GB / 20 GB 盘 | 与 nginx/caddy + 证书 + 日志同机共存无压力 |

- **OS**：任意主流 Linux（x86_64；Debian/Ubuntu/CentOS/AlmaLinux/openEuler 均可）。arm64 机器需自行 `GOARCH=arm64 go build` 或换二进制。
- **免装 Go 的路线**：直接 scp 本机编好的 `dispatch` 二进制过去——`modernc.org/sqlite` 纯 Go 无 cgo，产物静态、linux/amd64 拷了就跑。
- **源码编译路线**：需 Go ≥ 1.26（`go.mod` 已声明，旧 Go 配 `GOTOOLCHAIN=auto` 会自动拉工具链）；`make build` 即可。
- **数据库**：SQLite（WAL）——`devdata/` 必须放**本地盘**，别放 NFS（WAL 锁不适用）；磁盘写入量很小，100 万点击约占几百 MB。备份用 `sqlite3 db ".backup file"` 或停服拷贝 `*.db`。
- **端口与 TLS**：服务默认监听 `:8801`；对外跑 80/443 建议前面放 nginx（多入口域证书集中管理，`nginx.conf.example` 必须透传 `Host` + 真实客户端 IP，**IP 闸门依赖这个**）；或 systemd 单元自带 `CAP_NET_BIND_SERVICE` 可让服务直接绑低端口。HTTPS 本身由前置层解决。
- **地域定向前置条件（重要，实测踩坑）**：程序判定访客国家按「HTTP 头 → ip138 API（若启用）→ 后台地域兜底 → ZZ」顺序，四选一即可，否则任何设了国家定向（如 CN）的落地页对所有人静默 404「暂无可用的落地页」：① 接 Cloudflare/CDN 注 `CF-IPCountry`；② nginx 装 geoip2 注 `X-Country-Code`（`nginx.conf.example` 有示例）；③ 后台「设置→地域识别」启用 ip138 API 并填 token（按访客 IP 查询，中文国名自动映射 ISO 国家码，带内存缓存/并发去重/超时降级，接口默认 `https://api.ipshudi.com/ipdata/` 失败回落 `https://api.ip138.com/ipdata/`）；④ 后台「设置→地域兜底」填 `default_country=CN`——裸 nginx / 宝塔直连场景最省事，保存即生效、重启自动加载，且不依赖任何 nginx 配置。**宝塔面板额外注意**：反代「目标URL」端口必须与服务 `listen` 一致（默认 8801；填错端口=整机 502）；若手工往站点 conf 注头，`proxy_set_header` 必须写进反代 location 内部（location 一旦自带一组，nginx 会丢弃 server 层全部定义），且面板任何一次保存都会按面板数据库整体重写 PROXY-CONF 块、手工加的行会被抹掉——所以优先用后台地域兜底或 ip138。
- **防火墙**：只放行 80/443（给 nginx）即可，8801 可只对内；直跑 8801 记得 `ufw allow 8801/tcp` 之类放行。
- **时钟**：签名 token（通行 cookie / 分享链接 / 落地有效期）全部依赖系统时间正确，务必开 NTP。
- **IPv6**：黑/白名单与判定链已支持 IPv6 CIDR，VPS 有 IPv6 建议开启（运营商 IPv6 访客比例很高）。
- **后台暴露**：`/admin` 默认随业务域名可达——生产务必改默认密码，最好独立 admin 子域 + IP 白名单（`nginx.conf.example` 末尾有示例）。
- **日志**：systemd 下日志进 journald；若手动重定向到文件（如 `devdata/run.log`）请配 logrotate，避免无限增长。
- **性能上限参考**：单核数千 QPS 量级（每请求毫秒级、纯内存判定 + 一次 SQLite 写）；瓶颈通常是滑块验证的人为流量而非机器。

### 新服务器快速部署（三条命令）

```bash
git clone https://github.com/mydengs/stemys-dispatch.git && cd stemys-dispatch
cp config.example.json config.json && $EDITOR config.json   # secret 先 `openssl rand -hex 32` 生成填入
go build -o dispatch . && sudo cp deploy/dispatch.service /etc/systemd/system/ && sudo systemctl enable --now dispatch
```

生产建议：

- 后台 `/admin` 用独立子域 + IP 白名单，或加 HTTP Basic 认证再暴露公网；
- 默认 `listen` 是 `0.0.0.0:8801`（对外可访问）。若只想让本机 nginx 反代访问，把 `config.json` 的 `listen` 改回 `127.0.0.1:8801`；
- 直连暴露时记得在防火墙放行端口（本机用 ufw）：`ufw allow 8801/tcp`；
- `secret` 固定写死并保密；
- 数据库放持久盘并定期备份 `*.db`；
- 前面挂 HTTPS（域名证书）。
