# ws-gateway 连接容量、keepalive 与 nofile/sysctl 运维说明

说明单实例连接上限、服务端 ping/keepalive、SIGTERM readiness drain，以及部署侧 `nofile`/`sysctl` 配置要求。

## 1. 运行时能力

| 配置（前缀 `WS_GATEWAY_`） | 默认 | 说明 |
|---|---|---|
| `MAX_CONNS` | `200000` | 单实例最大连接数（`<=0` 不限制）。超限在握手前返回 HTTP 503 + `Retry-After: 5`，并计数 `ws_connections_rejected_total`；名额在握手/在线期间占用、失败鉴权自动归还（`active` 原子计数，避免并发超卖） |
| `MAX_CONNS_PER_USER` | `10` | 单用户最大在线连接数（`<=0` 不限；`.env.example` 示例设为 `5`）；超限返回 HTTP `429` |
| `MAX_SUBS` | `200` | 单连接订阅标的上限（冻结契约） |
| `FRAME_RATE` | `20` | 单连接上行帧速率上限（帧/秒） |
| `ENTITLE_RECHECK` | `5m` | 在线连接套餐权益复核周期（见 ADR-040） |
| `PING_INTERVAL` | `30s` | 写循环周期发送 RFC6455 Ping（payload `ka`），发送成功计数 `ws_pings_sent_total`；`<=0` 关闭服务端 ping |
| `READ_TIMEOUT` | `90s` | 连接读超时；PongHandler 收到 pong 后顺延，超时无 pong/上行帧则关闭连接释放资源；客户端 `ping` 帧同样续期 |
| `DRAIN_GRACE` | `10s` | SIGTERM 后 drain 宽限等待 |

指标：`ws_connections`（当前在线连接）、`ws_connection_limit`（上限配置）、`ws_connections_rejected_total`（上限/摘流拒绝数）、`ws_pings_sent_total`（服务端 ping 数），沿用 `:23024/metrics`（`obs.Metrics.RegisterGin`）。

### SIGTERM 优雅摘流顺序

1. 收到 SIGTERM/SIGINT：`draining=true` + `wsSrv.SetDraining()`；
2. `/readyz` 立即返回 **503 not ready**（K8s 从 Service Endpoints 摘除，不再接新流量）；同时 `/ws` 对新握手直接返回 503；
3. 向全部在线连接发送 `SysData{code:"drain"}`，客户端应重连（由剩余副本/新 Pod 承接）；
4. 等待 `DRAIN_GRACE`（默认 10s）后关闭 HTTP server 退出；租约管理器同步释放槽位（`gwidslots:*` 移除、租约原子释放）。

> 建议 K8s `terminationGracePeriodSeconds` ≥ `DRAIN_GRACE` + 5s，并保留现有 `preStop` 让 Endpoints 摘除先于 drain。

## 2. 部署侧配置要求

以下内核与文件句柄参数需在生产部署清单或节点初始化脚本中落实：

### 2.1 文件描述符（nofile）

每在线连接至少占用 1 个服务端 fd；考虑握手瞬时连接、Redis/Kafka/日志连接与内部开销，建议：

- 容器/进程 `RLIMIT_NOFILE >= 2 * WS_GATEWAY_MAX_CONNS + 65536`；
  - 例：`MAX_CONNS=200000` → `nofile >= 465536`（可取整 `524288`）。
- 节点 `fs.file-max >= 2 * (副本数 * MAX_CONNS) + 65536`（每个 Pod 与宿主机共享内核文件表，但每个 Pod 有独立 limit）。
- K8s 未直接暴露 pod `ulimits` 字段：需通过容器运行时默认配置（containerd `default_ulimits`）或节点 `/etc/security/limits.conf`/systemd unit `LimitNOFILE` 下发；Docker Compose 可用 `ulimits: nofile: {soft: 524288, hard: 524288}`。
- 上线前校验：`cat /proc/<pid>/limits | grep open`、`ss -s`、`ss -tan state established | wc -l`。

### 2.2 内核 sysctl（节点级）

建议在节点初始化/NodeDaemonSet 中设置（按内存与网卡调优，示例为 20 万连接基线）：

```conf
fs.file-max = 2097152
net.core.somaxconn = 65535
net.ipv4.tcp_max_syn_backlog = 65535
net.ipv4.ip_local_port_range = 10240 65535
net.ipv4.tcp_tw_reuse = 1
net.ipv4.tcp_fin_timeout = 15
net.core.rmem_max = 16777216
net.core.wmem_max = 16777216
net.ipv4.tcp_rmem = 4096 87380 16777216
net.ipv4.tcp_wmem = 4096 65536 16777216
```

> 若节点启用 `net.ipv4.tcp_syncookies=1` 保持开启；`tcp_tw_recycle` 已在新内核移除，勿配置。

### 2.3 网关/边缘超时协同

- APISIX/负载均衡的 WS 上游读超时（idle timeout）必须 **大于** `PING_INTERVAL`（建议 ≥ 2×PING_INTERVAL 且 ≥ `READ_TIMEOUT`），避免 30s ping 被中间层提前断开；
- 边缘连接数/单 IP 连接限制不应低于实例 `MAX_CONNS` 的预期分摊值；
- HPA 若按连接数扩缩容，扩缩容阈值需低于 `MAX_CONNS`（建议 70%~80%），保留 `ws_connections_rejected_total` 告警作为兜底。

### 2.4 容量估算

- 单连接内存 ≈ gorilla 读写缓冲（4KB+4KB）+ Conn 结构 + 通道/索引开销，按 15~25KB/连接估算；20 万连接约 3~5GB 堆内存，Pod requests/limits 需留余量；
- 单实例 `MAX_CONNS` 与副本数取 `总连接目标 / 副本数`，并保证 HPA maxReplicas × `MAX_CONNS` 覆盖峰值（`ns-push` `ResourceQuota` 当前基线：`requests 20C/20Gi`、`limits 36C/36Gi`）；
- 压测（`bench`/`scripts/e2e`）需验证 `MAX_CONNS` 拒绝路径返回 503 且被拒绝连接不占用 goroutine 读循环。

## 3. 验证

```bash
CGO_ENABLED=0 go test ./services/ws-gateway/...
```

单测覆盖：连接上限拒绝（HTTP 503 + 拒绝计数）、SIGTERM drain 摘流拒绝、服务端主动 ping 到达客户端并触发计数、失败鉴权不泄漏连接名额、配置默认值与覆盖。
