# 特性开关与灰度发布（feature flags）

对应 `docs/13` §三「配置中心与特性开关」缺口：提供**环境变量驱动、按用户哈希稳定分桶的百分比灰度开关**，不依赖新增配置中心组件。

## 1. 公共包

实现：`packages/featureflags`（Go 1.27，零外部依赖）。

```go
ff := featureflags.New("FF", map[string]int{
    "notify_im_dispatch":      100, // 代码默认值（未配置环境变量时）
    "notify_webhook_dispatch": 100,
})
for _, err := range ff.Errors() { // 非法环境变量已回退默认值并记录
    log.Warn("feature flag config ignored", "err", err)
}
if ff.Enabled("notify_im_dispatch", userID) {
    // 对新用户/会话生效
}
```

- **环境变量名**：`<PREFIX>_<FLAG_NAME>`，名称统一大写，`-`/`.`/空格 转为 `_`。例如前缀 `FF`，开关 `notify_im_dispatch` → `FF_NOTIFY_IM_DISPATCH`。
- **取值**：
  - `on` / `true` / `all` / `enabled` → 100%
  - `off` / `false` / `none` / `disabled` → 0%
  - `0..100` 或 `N%`（如 `25`、`25%`）→ 按百分比灰度
  - 非法值：回退到代码默认值，并通过 `Set.Errors()` 暴露，不阻塞启动。
- **分桶算法**：`FNV-1a 64(flag_name + "\x00" + subject) % 10000 < percent * 100`。
  - `subject` 通常为 `user_id`（UUID），同一用户在不同实例/重启后结果稳定；
  - 不同开关名加盐，避免所有开关命中同一批用户；
  - `subject` 为空时仍为固定桶，但 0%/100% 强制开关不依赖 subject。
- **不可变读取**：开关集合创建后只读，进程内无锁；调整配置通过滚动发布/重启生效（与 `HQ_BENCH_ENABLED` 同口径）。

## 2. 当前接入点

### notify 渠道分发（`services/notify`）

`Dispatcher` 通过 `WithFeatureFlags(ff)` 接入，未注入开关集合时保持既有全量行为（兼容单测）。

| 开关 | 默认 | 作用 | 关闭时行为 |
|---|---|---|---|
| `notify_im_dispatch` | 100% | 控制钉钉/飞书 IM 群机器人通道发送 | 自动降级为邮件，累计 `notify_channel_degraded_total{reason="feature_flag"}` 并记录日志 |
| `notify_webhook_dispatch` | 100% | 控制开发者 Webhook 出站投递 | 跳过 webhook 投递，邮件等用户通道照常 |

灰度示例（K8s Deployment env / Compose environment）：

```yaml
# 仅对 10% 用户启用新版 IM 分发观察一周
FF_NOTIFY_IM_DISPATCH: "10%"
# 关闭开发者 Webhook（保留邮件）
FF_NOTIFY_WEBHOOK_DISPATCH: "off"
```

回滚：将对应环境变量改为 `off`/`0`（或删除变量回退到代码默认 `100`），滚动重启即可；分桶无状态，无需清理存储。

## 3. 验证

```bash
CGO_ENABLED=0 go test ./packages/featureflags ./services/notify/...
```

单测覆盖：环境变量解析（on/off/百分比/非法回退）、100%/0% 边界、按用户哈希稳定性与分布、dispatcher 灰度降级与 webhook 跳过。

## 4. 扩展约定

- 新开关在代码中声明默认百分比，不要直接 `os.Getenv` 散落判断；
- 面向用户的灰度统一传 `user_id` 作 `subject`，面向租户/设备的可传稳定 ID；
- 开关名保持语义化（`<组件>_<能力>`），废弃开关先改为 `off` 观察一个发布周期后再删除代码分支；
- Python/Java 服务如需同口径灰度，可按同一 FNV-1a 算法或后续接入统一配置中心（见 `docs/13` §三）。
