# 接口与安全规范

> 状态：`v1.0.0` 权威规范。本文补齐 [03-data-and-contracts.md](./03-data-and-contracts.md) §6/§7 之上的实施层规范：版本控制、报文信封、错误码注册表、鉴权矩阵、防重放与凭据管理。与冻结基线冲突时以 [06-slo-and-baseline.md](./06-slo-and-baseline.md) 为准。

## 1. 接口面与版本控制

### 1.1 接口面划分（五类，口径唯一）

| 接口面 | 前缀 | 暴露范围 | 鉴权 | 版本策略 |
|---|---|---|---|---|
| 公网用户面 | `/api/v1/*` | APISIX → 公网 | 边缘 JWT + 服务内复核（双层） | path 版本 `/api/v1`，破坏性变更升 `/api/v2` 并行一个过渡期 |
| 公网开放面 | `/open/v1/*` | APISIX → 公网 | AK/SK 签名（§5） | 同上 |
| 内部面 | `/internal/*` | 不出公网（APISIX 403 阻断） | X-Internal-Token | **不带版本**：内部面随 monorepo 同版本发布，无兼容承诺 |
| 源接入面 | `/ingest/*` | 不出公网 | 网络位置 + 白名单 | 同内部面 |
| 健康面 | `/healthz` `/readyz` `/metrics` `/actuator/*` | 内网管理端口 | 无（网络隔离） | 永不版本化 |

公网规范路径一律使用 `/api/v1/*`（历史短路径已移除，仅保留规范路径）。

### 1.2 版本升级规则

- **不算破坏性变更**（/v1 内直接做）：新增可选请求字段、新增响应字段、新增端点、新增错误码。
- **算破坏性变更**（必须 /v2）：删除/改名已有字段、改字段类型或语义、改错误码含义、改鉴权方式。
- WS 帧协议（[03-data-and-contracts.md](./03-data-and-contracts.md) §7）在 `sys` 帧预留 `{"code":"version","data":{"v":1}}` 协商标记，当前版本暂不启用。

## 2. 报文信封

### 2.1 REST 信封（全局唯一格式）

```json
{ "code": 0, "msg": "ok", "data": { } }
```

- 成功：`code=0`，`data` **必须存在**（无内容时为 `{}` 或 `[]`，禁止 null）。
- 失败：`code≠0`，`data` 省略；`msg` 为可直接展示的中文短句；`HTTP status` 按 §3 分段映射，禁止"业务错误恒 200"。
- 分页：游标式 `?cursor=&limit=`（默认 50，上限 200），响应 `data = {"items":[...], "next_cursor":"..."}`，`next_cursor` 为空串表示到底。不用 offset/页码。

### 2.2 实现载体

| 栈 | 载体 | 实现状态 |
|---|---|---|
| Java | `ApiResult.ok(data)` / `ApiResult.err(code,msg)` | ✅ 已落地 |
| Go | `packages/httpx`：`WriteJSON` / `Err(w, status, code, msg)` | ✅ 已落地 |
| Python | 路由返回统一 dict；`services/ai-query/app/main.py` 已注册 `RequestValidationError` 异常处理器转为 `{code: 40001, msg}`（HTTP 400） | ✅ 已落地 |

### 2.3 WS 帧信封（另一套，不混用）

- 服务端→客户端 `{type, data}`；客户端→服务端 `{type, ...}`（[03-data-and-contracts.md](./03-data-and-contracts.md) §7 冻结）。
- 演进预留：后续可新增错误帧 `{type:"error", data:{code,msg}}` 替换非法帧静默丢弃；`sys.code` 字符串枚举与 REST 数值 `code` 明确为两个命名空间。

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
| 40101 | 401 | 用户 JWT 无效 | biz-service（Go 内部令牌失败使用 40103） |
| 40102 | 401 | 服务商回调验签失败 | notify hooks |
| 40103 | 401 | X-Internal-Token 无效 | Go/Java/Python 内部面 |
| 40104 | 401 | AK/SK 签名无效 | `/open/v1/*` |
| 40105 | 401 | AK/SK 时间戳越窗 | `/open/v1/*` |
| 40106 | 401 | AK/SK nonce 重放 | `/open/v1/*` |
| 40301 | 403 | 功能开关未开启 | biz-admin bench |
| 40310 | 403 | 套餐不含该渠道权限（如短信） | biz-service |
| 40401 | 404 | 资源不存在 | 通用码（语义唯一，各服务可复用，同 40010 口径） |
| 40901 | 409 | sim 源未运行 | hq-gateway bench |
| 40902 | 409 | 资源已存在（内部管理面唯一键冲突，如 provider/model 重名） | ai-query internal admin |
| 42201 | 422 | AI 无法解析为白名单条件 | ai-query（HTTP 422） |
| 42901 | 429 | 触发限流 | APISIX limit-*（rejected_code）；/open/v1 per-AK 分钟滑窗（Retry-After=60）；ai-query LLM 日配额/上游限流（Retry-After=距 CST 午夜秒/60） |
| 42910 | 429 | 超出套餐订阅配额 | biz-service（Retry-After=3600 保守退避） |
| 50000 | 500 | 内部错误兜底 | 各服务 |
| 50300 | 503 | 依赖服务不可用兜底 | Java |
| 50301 | 503 | Kafka 发布失败 | hq-gateway ingest |
| 50302 | 503 | 告警补拉失败 | notify internal |
| 50303 | 503 | ACK 转发失败 | notify internal |
| 50304 | 503 | 退订处理失败 | notify hooks（HTTP 503） |
| 50310 | 503 | AI 上游/内部依赖不可用 | ai-query（LLM 网关、PostgreSQL pool、快照不可用） |
| 50311 | 503 | 通知渠道配置缺失（如密文主密钥未配） | notify 渠道 admin |
| 50312 | 502 | 渠道连通性测试失败（上游不可达/非 2xx） | notify `/internal/v1/channels/*/test` |
| 50313 | 503 | 渠道 admin 存储读写失败（PostgreSQL） | notify 渠道 admin |

### 3.2 降级标记

`503xx` 且涉及"读到旧数据"的场景，`data` 中附 `"stale": true`（[03-data-and-contracts.md](./03-data-and-contracts.md) 冻结口径）。

### 3.3 429 必带 Retry-After（2026-09-10 契约登记，缺陷 #24 收口）

所有 `429xx` 响应必须携带 `Retry-After` 头（秒数，整数字符串）：

| code | Retry-After | 依据 |
|---|---|---|
| 42901（/open/v1 per-AK） | `60` | 限流窗口为 60s 滑窗（OpenApiVerifier） |
| 42901（ai-query） | 距 CST 午夜秒数；上游 429 冷却场景 `60` | 与 `llm:quota:*:{date}` 配额键过期时刻一致 |
| 42910（套餐配额） | `3600` | 配额为非周期重置硬上限，给保守小时级退避 |

## 4. 鉴权矩阵

| 接口面 | 边缘（APISIX `3.21`） | 服务内校验 |
|---|---|---|
| `/api/v1/*` 用户面 | `jwt-auth`（校验 `key` 与签名） | `biz-service` 复核 `typ=access`、`exp`、`uid` |
| `/api/v1/ai/*` | `jwt-auth` + 剥离伪造头后注入可信 `X-User-Id` | `ai-query` 校验可信代理与 `revoke:access:{jti}` / `auth:deleted:{uid}` |
| `/api/v1/scores/*` | `jwt-auth`（路由至 `ai-query`） | 服务内复核；返回客观统计与固定 `SCORE_DISCLAIMER`（ADR-050/052） |
| `/api/v1/rum` | 匿名精确路由（120/min/IP） | `hq-gateway` Origin 白名单（prod 禁 `*`）+ 两段式 SLRU+TTL 按 IP 限流 |
| `/ws` | 透传 Upgrade + `limit-conn: 100` | `ws-gateway` 校验一次性 `tk_` 票据优先，兼容 JWT（强制 `typ=access` + `exp` + `uid`） |
| `/api/v1/admin/*` | **显式 403 阻断公网访问** | 内网 `ADMIN` JWT 或 `X-Internal-Token`（恒时比较，双层防线 + 审计日志） |
| `/internal/*`（Go/Java/Python） | **显式 403 阻断公网访问** | `X-Internal-Token` 恒时比较（`hmac.Equal` / `hmac.compare_digest`） |
| `/open/v1/*` | 路由 + `limit-count`（120/min/IP） | AK/SK 签名 + 时间戳 ±300s + Redis nonce 防重放（§5） |
| `/ingest/ticks` | 无公网路由 | 内网网络隔离 |
| `/internal/hooks/*`（服务商回调） | 独立路由 + 限流（60/min/IP） | `X-Hook-Sign` HMAC 恒时比较；dev 兜底仅 `HQ_PROFILE=dev` 生效 |

内部服务间调用统一使用 `X-Internal-Token`（详见 [security-context.md](../ops/security/security-context.md) 与 [apisix-gateway.md](../ops/security/apisix-gateway.md)）。

## 5. 开放面安全协议（AK/SK + Timestamp + Nonce + Sign）

> 设计目标：防篡改、防重放、防密钥入 URL/日志。基于 `api_developer_config`（`access_key` / AES-256-GCM 密文 `app_secret`），**禁止使用裸 `Bearer accessKey`**。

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

### 5.3 出站 Webhook 防重放（v2）

出站 Webhook 签名格式：

```
X-Hook-Sign:  sha256=HEX( HMAC-SHA256( app_secret, ts + "." + nonce + "." + SHA256_HEX(body) ) )
X-Hook-Timestamp / X-Hook-Nonce 头同步携带
```

接收方校验时间窗 ±300s + nonce 去重；旧格式保留一个过渡版本（`X-Hook-Version: 1|2`）。重试沿用 2s/5s/10s，nonce 每次重试重新生成。

## 6. 服务商回调安全（入站）

- `POST /internal/hooks/dmail|sms`：APISIX 单独路由 + IP 白名单 + `X-Hook-Sign`（HEX(HMAC-SHA256(HOOK_SECRET, body))）恒时比较。
- 重放威胁模型成文：退订/回执类事件按 `(event_id, user)` 幂等落库，重放无副作用，不引入 nonce（服务商 EventBridge 不支持回传自定义 nonce）。

## 7. 凭据与密钥管理

### 7.1 JWT claim 契约（三方统一）

统一 claim：`sub`=UUIDv7 字符串、`uid`=UUIDv7 字符串、`typ`=`access|refresh`、`key`=APISIX consumer key（`hq.jwt.consumer-key`，默认 `hqweb-key`）、`jti`=唯一令牌 ID、`exp`=过期时间。

- **签发**：`biz-service` `TokenService` 统一写入上述 claim 并带 JWS header `kid`；
- **校验**：APISIX `jwt-auth` 按 `key` 对齐验签；`ws-gateway` 优先原子核销 60s 一次性 `tk_` 票据（`POST /api/v1/auth/ws-ticket`），兼容路径强制校验 `typ=access` + `exp` + 非空 `uid`；
- **吊销与复核**：登出写入 `revoke:access:{jti}` 并删除 `refresh:{uid}`，账号注销写入 2h `auth:deleted:{uid}` 墓碑；`ws-gateway` 每 5 分钟复核 Redis `user_vip:{uid}`（miss 回源 `/internal/v1/entitlement/{uid}`），降级/封号后下一复核周期内自动降档或摘除。

### 7.2 平台主密钥（渠道凭据密文化）

- `HQ_MASTER_KEYS="k1=<hex64>[,k0=<hex64>...]"`：主密钥表（KID 轮换，首个为当前加密钥，其余仅解密）；32 字节 hex（`openssl rand -hex 32`），env/K8s Secret 注入。`HQ_MASTER_KEY=<hex64>` 兼容为 `k1=` 单钥（legacy）。三端实现同格式：Go `packages/secretx` / Java `SecretBox` / Python `secrets.py`。
- 密文格式（Go/Java/Python 三端实现一致，ADR-035）：`v1:<kid>:` + base64( 12B nonce ‖ AES-256-GCM ciphertext ‖ 16B tag )。
- 适用：`llm_provider.api_key_enc`、`notify_channel.config_enc`、`api_developer_config.app_secret`、`user_webhook_endpoint.secret`。
- 口径：源码/测试/示例零凭据字面量；凭据只进 env 或 DB 密文；日志脱敏（`sk-***last4`）。
- 完整轮换流程（含存量重加密与回填接口 `POST /api/v1/admin/secrets/backfill`）见 [secrets-rotation.md](../ops/security/secrets-rotation.md)。

### 7.3 默认凭据与生产 profile 加固状态

- 代码和配置里的凭据默认值（`dev-jwt-secret`、`dev-internal-token`、`hqpush` 等）只服务本机 Compose，任何部署清单都不得依赖它们。
- 所有 K8s 部署清单（`deploy/k8s/10-config/infra.yaml` 及 `overlays/{staging,prod}`）已显式设置 **`HQ_PROFILE=prod`** 并通过 Secret 注入凭据；`HQ_PROFILE=prod` 下凭据为空、长度不足或仍等于 dev 默认值时，进程 fail-closed 拒绝启动。
- APISIX（`deploy/apisix/apisix.yaml` 与 `deploy/k8s/50-edge/routes/`）已对公网 `/api/v1/admin/*` 与 `/internal/*`（除 `/internal/hooks/*`）显式返回 403；管理面同时要求内网 `ADMIN` JWT 或 `X-Internal-Token`（详见 [security-context.md](../ops/security/security-context.md)）。
- 静态加固校验 `scripts/security/check-k8s-hardening.py` 与 `scripts/security/check-apisix-sync.py` 已纳入 CI 硬门禁；密钥轮换详见 [secrets-rotation.md](../ops/security/secrets-rotation.md)。
