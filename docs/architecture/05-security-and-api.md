# 接口与安全规范

> 状态：规范稿（2026-09-07）。本文补齐 docs/architecture/03-data-and-contracts.md §6/§7 之上的实施层规范：版本控制、报文信封、错误码注册表、鉴权矩阵、防重放与凭据管理。与冻结基线冲突时以 docs/architecture/06-slo-and-baseline.md 为准。现状审计基于 2026-09-07 代码（标注【现状】【修复】项由 Branch 17 落地）。

## 1. 接口面与版本控制

### 1.1 接口面划分（五类，口径唯一）

| 接口面 | 前缀 | 暴露范围 | 鉴权 | 版本策略 |
|---|---|---|---|---|
| 公网用户面 | `/api/v1/*` | APISIX → 公网 | 边缘 JWT + 服务内复核（双层） | path 版本 `/api/v1`，破坏性变更升 `/api/v2` 并行一个过渡期 |
| 公网开放面 | `/open/v1/*` | APISIX → 公网（Branch 18 起） | AK/SK 签名（§5） | 同上 |
| 内部面 | `/internal/*` | 不出公网（APISIX 黑洞路由） | X-Internal-Token | **不带版本**：内部面随 monorepo 同版本发布，无兼容承诺 |
| 源接入面 | `/ingest/*` | 不出公网 | 网络位置 + 白名单 | 同内部面 |
| 健康面 | `/healthz` `/readyz` `/metrics` `/actuator/*` | 内网管理端口 | 无（网络隔离） | 永不版本化 |

【现状】`/api/v1` 单档已全量执行（Java 全部 Controller、ai-query、APISIX 路由）；`/healthz` 等健康面无版本——均符合本节，成文固化即可。
【现状】ai-query 公网别名：APISIX `POST /ai/query` → rewrite `/api/v1/ai/query`。**规则：短别名只是边缘路由产物，契约文档只登记 `/api/v1` 规范路径。**
【修复·Branch 17】无。

### 1.2 版本升级规则

- **不算破坏性变更**（/v1 内直接做）：新增可选请求字段、新增响应字段、新增端点、新增错误码。
- **算破坏性变更**（必须 /v2）：删除/改名已有字段、改字段类型或语义、改错误码含义、改鉴权方式。
- WS 帧协议（docs/architecture/03-data-and-contracts.md §7）在 `sys` 帧预留 `{"code":"version","data":{"v":1}}` 协商标记，阶段 前不启用。

## 2. 报文信封

### 2.1 REST 信封（全局唯一格式）

```json
{ "code": 0, "msg": "ok", "data": { } }
```

- 成功：`code=0`，`data` **必须存在**（无内容时为 `{}` 或 `[]`，禁止 null）。
- 失败：`code≠0`，`data` 省略；`msg` 为可直接展示的中文短句；`HTTP status` 按 §3 分段映射，禁止"业务错误恒 200"。
- 分页：游标式 `?cursor=&limit=`（默认 50，上限 200），响应 `data = {"items":[...], "next_cursor":"..."}`，`next_cursor` 为空串表示到底。不用 offset/页码。

### 2.2 实现载体

| 栈 | 载体 | 现状→修复 |
|---|---|---|
| Java | `ApiResult.ok(data)` / `ApiResult.err(code,msg)` | ✅ 已做（阶段 收尾：10 文件手写 Map.of 全量替换；OpenApi 1 处随 D11-3 收口） |
| Go | `packages/httpx`：`WriteJSON` / `Err(w, status, code, msg)` | ✅ 已做（阶段 收尾：httpx 共享包，37 调用点统一） |
| Python | 保持 routes 内联 dict；FastAPI 校验错误挂全局 exception_handler 转信封 | 【登记 阶段，版本演进记录 §2.6】 |

### 2.3 WS 帧信封（另一套，不混用）

- 服务端→客户端 `{type, data}`；客户端→服务端 `{type, ...}`（docs/architecture/03-data-and-contracts.md §7 冻结）。
- 【登记 阶段，版本演进记录 §2.6】新增错误帧 `{type:"error", data:{code,msg}}` 替换静默丢弃（ws_server.go 非法帧 continue）；`sys.code` 字符串枚举与 REST 数值 code 明确为两个命名空间（文档口径，不改代码）。

## 3. 错误码注册表

分段：`0` 成功；`400xx` 参数；`401xx` 鉴权；`403xx` 权限/开关；`404xx` 不存在；`409xx` 冲突；`422xx` 语义不可处理；`429xx` 配额/限流；`500xx` 内部；`503xx` 依赖不可用/降级（**唯一映射例外：50312 上游不可达映射 HTTP 502**）。**全局唯一分配，禁止跨服务复用同码**；例外：40010/40401 为语义唯一的通用码，各服务可复用。

### 3.1 注册表（含现状码 + 新分配）

| code | HTTP | 含义 | 首用位置 |
|---|---|---|---|
| 0 | 200 | 成功 | — |
| 40001 | 400 | 请求体非法/参数缺失 | hq-gateway ingest、ai-query（保留，语义一致化：仅"请求体解析/参数非法"） |
| 40002 | 400 | 空批次 | hq-gateway ingest |
| 40003 | 400 | 批次超上限 | hq-gateway ingest |
| 40004 | 400 | 内部面：user_id 非法 | notify `/internal/alerts`（bench 已用 40020，无同码复用） |
| 40005 | 400 | 内部面：参数缺失/越界 | notify `/internal/alerts/ack`（hq-gateway bench 已改 40021） |
| 40020 | 400 | bench 专用：请求体解析失败 | hq-gateway `/internal/bench/tick-source`（原 40004 复用收口） |
| 40021 | 400 | bench 专用：rate 越界 | hq-gateway `/internal/bench/tick-source`（原 40005 复用收口） |
| 40006 | 400 | 读取请求体失败 | notify hooks |
| 40007 | 400 | 回调事件体非法 | notify hooks |
| 40010 | 400 | 通用业务校验失败 | 通用码（语义唯一，各服务可复用：biz GlobalExceptionHandler / notify 渠道 admin / ai-query internal admin） |
| 40101 | 401 | 用户 JWT 无效 | biz-service（【修复·17】Go 内部 token 失败改用 40103，消除双语义） |
| 40102 | 401 | 服务商回调验签失败 | notify hooks |
| 40103 | 401 | X-Internal-Token 无效 | Go 内部面（新分配） |
| 40104 | 401 | AK/SK 签名无效 | /open/v1（预留，Branch 18） |
| 40105 | 401 | AK/SK 时间戳越窗 | /open/v1（预留，Branch 18） |
| 40106 | 401 | AK/SK nonce 重放 | /open/v1（预留，Branch 18） |
| 40301 | 403 | 功能开关未开启 | biz-admin bench |
| 40310 | 403 | 套餐不含该渠道权限（如短信） | biz-service（【修复·17】替代 SmsNotAllowed 误入 50300） |
| 40401 | 404 | 资源不存在 | 通用码（语义唯一，各服务可复用，同 40010 口径） |
| 40901 | 409 | sim 源未运行 | hq-gateway bench |
| 40902 | 409 | 资源已存在（内部管理面唯一键冲突，如 provider/model 重名） | ai-query internal admin（原误用 40901，2026-09-10 收口） |
| 42201 | 422 | AI 无法解析为白名单条件 | ai-query（【修复·17】HTTP 200→422） |
| 42901 | 429 | 触发限流 | APISIX limit-*（rejected_code）；/open/v1 per-AK 分钟滑窗（v1.0，Retry-After=60）；ai-query LLM 日配额/上游限流（Retry-After=距 CST 午夜秒/60） |
| 42910 | 429 | 超出套餐订阅配额 | biz-service（【修复·17】替代 QuotaExceeded 误入 50300；Retry-After=3600 保守退避） |
| 50000 | 500 | 内部错误兜底 | 各服务（【修复·17】Java 兜底 Exception 从 50300 改入；GlobalExceptionHandler 落地随 2026-09-10 批次） |
| 50300 | 503 | 依赖服务不可用兜底 | Java（Bean 异常类保留；通用兜底已让位 50000） |
| 50301 | 503 | Kafka 发布失败 | hq-gateway ingest |
| 50302 | 503 | 告警补拉失败 | notify internal |
| 50303 | 503 | ACK 转发失败 | notify internal |
| 50304 | 503 | 退订处理失败 | notify hooks（hooks.go StatusServiceUnavailable，503xx→503 分段） |
| 50310 | 503 | AI 上游/内部依赖不可用 | ai-query（LLM 网关、PostgreSQL pool；【修复·17】与 50301 去重） |
| 50311 | 503 | 通知渠道配置缺失（admin 操作前置条件不满足，如密文主密钥未配） | notify 渠道 admin（原误用 50310，2026-09-10 收口） |
| 50312 | 502 | 渠道连通性测试失败（上游不可达/非 2xx） | notify `/internal/v1/channels/*/test`（原误用 50302+HTTP502，2026-09-10 收口） |
| 50313 | 503 | 渠道 admin 存储读写失败（PostgreSQL） | notify 渠道 admin（原误用 50302，2026-09-10 收口） |

### 3.2 降级标记

`503xx` 且涉及"读到旧数据"的场景，`data` 中附 `"stale": true`（docs/architecture/03-data-and-contracts.md:250 冻结口径，目前无场景触发；快照兜底缓存启用时接入）。

### 3.3 429 必带 Retry-After（2026-09-10 契约登记，缺陷 #24 收口）

所有 `429xx` 响应必须携带 `Retry-After` 头（秒数，整数字符串）：

| code | Retry-After | 依据 |
|---|---|---|
| 42901（/open/v1 per-AK） | `60` | 限流窗口为 60s 滑窗（OpenApiVerifier） |
| 42901（ai-query） | 距 CST 午夜秒数；上游 429 冷却场景 `60` | 与 `llm:quota:*:{date}` 配额键过期时刻一致 |
| 42910（套餐配额） | `3600` | 配额为非周期重置硬上限，给保守小时级退避 |

## 4. 鉴权矩阵

| 接口面 | 边缘 | 服务内 | 【修复·17】 |
|---|---|---|---|
| `/api/v1/*` 用户面 | APISIX jwt-auth | Java `currentUid`（typ=access 复核） | ✅ quote/snapshot\|kline\|search 已补服务内复核 |
| `/ws` | APISIX jwt-auth(query token) | ws-gateway JWTAuth | 验 `typ=access` + `exp`（现状只验签名+uid，**refresh token 可直上 WS**）+ claim 三方对齐（见 §7.1） |
| `/api/v1/admin/*` | APISIX jwt-auth | X-Internal-Token 恒时比较 | 保持 |
| `/api/v1/scores/*`、`GET /api/v1/ai/scores/{market}/{symbol}` | APISIX jwt-auth（同报价/AI 路由策略） | 服务内复核；返回客观统计与固定免责声明（零诱导合规边界，ADR-050） | 保持 |
| `/internal/*` Go/Python 面 | 黑洞 | X-Internal-Token（含 `POST /internal/v1/ai/cache/refresh`） | 恒时比较 `hmac.Equal` / `hmac.compare_digest` |
| `/open/v1/*` | APISIX 路由 + limit-count | AK/SK 签名（§5） | Branch 18 |
| `/ingest/ticks` | 无路由不出公网 | 无 | 保持，Runbook 注明 |
| 服务商回调 `/internal/hooks/*` | 单独路由 + IP 白名单 | X-Hook-Sign HMAC | 保持；dev 兜底 token 仅 `HQ_PROFILE=dev` 生效 |

内部服务间调用统一 `X-Internal-Token`（biz→notify、biz→hq-gateway、ws-gateway→notify 已有）。

## 5. 开放面安全协议（AK/SK + Timestamp + Nonce + Sign）

> Branch 18 实装。设计目标：防篡改、防重放、防密钥入 URL/日志。兼容现有 docs/product/02-plans-and-channels.md §6.1 的 api_developer_config 表（access_key/app_secret），**不再用裸 `Bearer accessKey`**（该写法仅允许在内网调试，公网禁用）。

### 5.1 REST 签名协议

请求头：

```
X-Access-Key:  <access_key>
X-Timestamp:   <毫秒时间戳>
X-Nonce:       <UUID v4，一次一换>
X-Signature:   <hex>
```

签名串（\n 连接）：

```
StringToSign = METHOD \n PATH \n CANONICAL_QUERY \n X-Timestamp \n X-Nonce \n SHA256_HEX(BODY)
X-Signature  = HEX( HMAC-SHA256( app_secret, StringToSign ) )
```

- `CANONICAL_QUERY`：query 参数按参数名字典序、值 RFC3986 urlencode 后 `k=v&k=v` 拼接；无参数为空串。
- 空 body 取 `SHA256("")`。

服务端校验顺序（biz-service open filter，Redis 缓存 developer 配置 60s）：

1. `X-Access-Key` 查 `api_developer_config`，不存在/禁用 → 40104；
2. `|server_now - X-Timestamp| ≤ 300s` → 否则 40105（服务器间时钟偏差按 NTP ±60s 保障）；
3. nonce 防重放：`SET open:nonce:{ak}:{nonce} 1 NX EX 300`，失败 → 40106；
4. 常时比较签名（`hmac.Equal`），不符 → 40104。

**Redis 依赖故障口径（fail-close，2026-09-11 补）**：nonce 防重放与配置缓存依赖 Redis；
Redis 不可用时开放面一律 **fail-close**（返回 50300，不放行）——防重放窗口是安全边界，
fail-open 等于关闭防重放。渠道凭据热加载（§7.2，notify 侧）同理：缓存过期且回源失败时
沿用最后已知配置继续投递（可用性优先，凭据非增量安全边界），两类依赖口径不同、各自成文。

### 5.2 开发者 WS 接入（ticket 模式）

禁止 `?accessKey=` 直连（AK 会进访问日志）。改为：

1. 开发者先用 §5.1 签名调用 `POST /open/v1/ws-ticket` → 返回 60s 一次性 ticket（Redis，`open:ws:{ticket}` → user_id）；
2. `wss://…/ws?ticket=xxx`，ws-gateway Authenticator 加 ticket 分支换 uid 后立即删除。

### 5.3 出站 Webhook 防重放补齐

现格式 `X-Hook-Sign: sha256=HEX(HMAC(body))` 可被无限重放。Branch 18 升级为：

```
X-Hook-Sign:  sha256=HEX( HMAC-SHA256( app_secret, ts + "." + nonce + "." + SHA256_HEX(body) ) )
X-Hook-Timestamp / X-Hook-Nonce 头同步携带
```

接收方校验时间窗 ±300s + nonce 去重；旧格式保留一个过渡版本（`X-Hook-Version: 1|2`）。重试沿用 2s/5s/10s，nonce 每次重试重新生成。

## 6. 服务商回调安全（入站）

- `POST /internal/hooks/dmail|sms`：APISIX 单独路由 + IP 白名单 + `X-Hook-Sign`（HEX(HMAC-SHA256(HOOK_SECRET, body))）恒时比较。
- 重放威胁模型成文：退订/回执类事件按 `(event_id, user)` 幂等落库，重放无副作用，不引入 nonce（服务商 EventBridge 不支持回传自定义 nonce）。

## 7. 凭据与密钥管理

### 7.1 JWT claim 契约（三方对齐——现状断裂，Branch 17 修复）

统一 claim：`sub`=uid 字符串（UUIDv7）、`uid`=UUIDv7 字符串（ws-gateway 用）、`typ`=access|refresh（三端都验）、`key`=APISIX consumer key（`hq.jwt.consumer-key` 配置，默认 hqweb-key）。

- 签发：`TokenService` 增补 `uid`/`key` claim；
- ws-gateway：验 `typ=access`（golang-jwt 默认验 exp 保留）+ `uid` 为非空 UUID 字符串；
- APISIX：jwt-auth 现有 consumer 配置不动，靠 `key` claim 对齐。
- 【现状审计】现网三处不一致：TokenService 无 uid/key claim → ws-gateway 拒真实用户（"missing uid"）→ APISIX 拒无 key claim 的 token；**当前端到端只有 bench 自签 token 能走通**。
- 【bench 例外（Step1 D07-1 口径修正）】ws-bench 直连 ws-gateway 不经 APISIX，自签 token 仅需 `uid/typ`（`sub/key` 非必需）。
- **token 吊销语义（ADR-040，2026-09-07 成文）**：阶段 接受 access 2h 不可吊销（无黑名单）；ws-gateway 每 5min 按 user_id 复核 user_vip 配额/状态（Redis 缓存 user_vip，变更即失效），降级/封号后存量 WS 连接在下一复核周期被摘除——兜底"套餐降级持旧配额"与"封号仍收告警"。

### 7.2 平台主密钥（渠道凭据密文化）

- `HQ_MASTER_KEYS="k1=<hex64>[,k0=<hex64>...]"`：主密钥表（KID 轮换，首个为当前加密钥，其余仅解密）；32 字节 hex（`openssl rand -hex 32`），env/K8s Secret 注入。`HQ_MASTER_KEY=<hex64>` 兼容为 `k1=` 单钥（legacy）。三端实现同格式：Go `packages/secretx` / Java `SecretBox` / Python `secrets.py`。
- 密文格式（Go/Java/Python 三端实现一致，格式含 KID 支持轮换，ADR-035）：`v1:<kid>:` + base64( 12B nonce ‖ AES-256-GCM ciphertext ‖ 16B tag )。
- 适用：`llm_provider.api_key_enc`、`notify_channel.config_enc`（Branch 16 起）；`api_developer_config.app_secret` 加密化随 Branch 18。
- 口径：源码/测试/示例零凭据字面量；凭据只进 env 或 DB 密文；日志脱敏（`sk-***last4`）。
- **轮换 Runbook（2026-09-11 补，格式支持≠流程可执行）**：
  1. **上线新钥**：`HQ_MASTER_KEYS` 头部追加新 KID（如 `k2=<new>,k1=<old>`）——三端"首个为加密钥"语义即切换新写入；
  2. **灰度滚动**：按 notify → ai-query → biz-service 顺序重启，滚动期间新旧密文并存（旧密文 k1 可解，无窗口故障）；
  3. **存量重加密**：管理端批处理（读时用旧钥解密 → 新钥加密 → 回写），或懒式"读时透明重写"（读取命中非首个 KID 时解密后立即以新钥回写，带重写失败仅记日志不阻塞）；
  4. **移除旧钥**：扫描确认三表无 `<旧kid>:` 前缀密文残留后，从 `HQ_MASTER_KEYS` 移除旧项并重启；移除后旧密文不可解（不可逆，扫描前置为硬性步骤）。

### 7.3 默认凭据与生产 profile

- 代码和配置里的凭据默认值（`dev-jwt-secret`、`dev-internal-token`、`hqpush` 等）只服务本机 Compose，任何部署清单都不得依赖它们。
- 所有部署清单（k8s、非本机 compose）必须设置 `HQ_PROFILE=prod`，并通过 Secret 注入该服务读取的**全部**凭据。`HQ_PROFILE=prod` 下凭据为空或仍等于 dev 默认值时，进程拒绝启动（Go `packages/configx` 的 `GuardProd`，Java `TokenService`）。
- 新增凭据配置项时，同一提交内接入上述启动门禁，并在部署清单中补齐 Secret 注入。
- 运维接口（`/api/v1/admin/*`）与 `/internal/*` 同口径：不经公网网关暴露，只在内网经 X-Internal-Token 访问；`apps/admin` 开发态直连 biz-service，不依赖公网路由。

> ⚠️ **已知局限**（2026-11-27 巡检）：`deploy/k8s` 未设置 `HQ_PROFILE`，所有启动门禁实际不生效；biz-service 与 hq-gateway 的工作负载未注入内部 token，会回落到仓库里的 `dev-internal-token`；biz-service 的 prod 门禁只覆盖 JWT 密钥，不含内部 token；`/api/v1/admin/*` 仍落在公网 `/api/*` 路由下（边缘只验 JWT，而注册是开放的），叠加前一条，任何注册用户带上默认 token 即可调用套餐发放等运维接口。

## 8. 落地批次

| 项 | 批次 |
|---|---|
| 本文规范本身（§1~§4 成文） | Branch 17 同步合入 docs/architecture/03-data-and-contracts.md §6 引用 |
| 信封载体（ApiResult/httpx）、错误码修正、HTTP status 正名、JWT 三方对齐、恒时比较统一、quote 服务内鉴权 | **Branch 17** |
| AK/SK 签名 + ticket + 出站 webhook v2 + developer CRUD | **Branch 18** |
| 渠道凭据密文化 + 热加载（本文 §7.2 的首批使用方） | **Branch 16** |
