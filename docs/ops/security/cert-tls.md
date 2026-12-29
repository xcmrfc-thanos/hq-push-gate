# TLS 证书自动签发与到期监控

## 1. 清单与拓扑

| 资源 | 文件 | 说明 |
|---|---|---|
| ClusterIssuer `letsencrypt-prod` / `letsencrypt-staging` | `deploy/k8s/50-edge/cert-manager.yaml` | ACME HTTP-01（`ingressClassName: apisix`）；域名占位 `hqpush.example.com` / `api.hqpush.example.com` / `status.hqpush.example.com` |
| Certificate `apisix-public-tls`（ns-push） | 同上 | 90d 有效期，到期前 15d 自动续期（`renewBefore: 360h`），ECDSA P-256，Secret `apisix-tls-public` |
| ApisixTls `apisix-public-tls`（ns-push） | 同上 | 将 Secret 绑定到 SNI hosts，APISIX 终止 TLS |
| APISIX Helm values | `deploy/k8s/50-edge/apisix-helm-values.yaml` | `gateway.tls.enabled: true`，插件白名单含 `redirect`；证书不手工粘贴 PEM |
| 开发自签证书 | `scripts/gen-dev-cert.sh` + `deploy/apisix/apisix.yaml` | 仅本地 standalone 开发用，不用于集群 |

前置条件：
1. 集群已安装 cert-manager（CRD + controller）与 APISIX Ingress Controller；
2. DNS A/AAAA 记录（建议由 `deploy/terraform/modules/dns` 管理）指向 APISIX `LoadBalancer` 地址；
3. 公网 80 端口可达 APISIX（HTTP-01 挑战）；若使用 DNS-01 或泛域名证书，需替换 ClusterIssuer 的 solver 为对应 DNS webhook；
4. 部署时替换占位域名与 ACME 邮箱（通过 overlay/流水线，不提交真实邮箱/私钥）。

## 2. 签发与续期验证

```bash
kubectl -n ns-push get certificate,secret apisix-tls-public
kubectl -n ns-push describe certificate apisix-public-tls   # Events 查看 ACME 挑战
kubectl get clusterissuer letsencrypt-prod -o wide
# TLS 握手验证（替换实际域名/入口 IP）
curl -vI https://api.hqpush.example.com/ 2>&1 | grep -E 'subject|issuer|expire'
kubectl -n ns-push get certificaterequest,order,challenge
```

常见故障：
- Challenge 一直 pending：检查 DNS 是否指向 APISIX、80 端口/安全组是否放通、`ingressClassName` 是否与 APISIX Ingress Controller 一致；
- `secret "apisix-tls-public" not found`：Certificate 未 Ready，ApisixTls 无法加载；
- 续期失败：先看 `kubectl describe certificate`，临时可手工 `kubectl cert-manager renew apisix-public-tls -n ns-push`（cert-manager kubectl 插件）。

回滚：若自动签发不可用，可暂时从密钥管理/流水线创建 Secret `apisix-tls-public`（`tls.crt`/`tls.key` PEM）并删除 Certificate，ApisixTls 仍可加载；恢复后再切回自动签发。

## 3. 到期监控与告警要求（位于 `deploy/observability/prometheus/rules/platform-and-capacity.yml`）

cert-manager 暴露 `certmanager_certificate_expiration_timestamp_seconds`（Unix 秒）、
`certmanager_certificate_ready_status{condition="True|False"}` 等指标：

```yaml
- alert: CertificateExpiringSoon
  expr: (certmanager_certificate_expiration_timestamp_seconds - time()) < 14 * 86400
  for: 1h
  labels: { severity: warning }
  annotations:
    summary: "TLS 证书即将到期 ({{ $labels.namespace }}/{{ $labels.name }})"
    description: "证书剩余有效期不足 14 天，cert-manager 自动续期可能失败，检查 Certificate/Challenge。"

- alert: CertificateExpiringCritical
  expr: (certmanager_certificate_expiration_timestamp_seconds - time()) < 3 * 86400
  for: 10m
  labels: { severity: critical }
  annotations:
    summary: "TLS 证书 3 天内到期 ({{ $labels.namespace }}/{{ $labels.name }})"
    description: "证书即将过期，公网 HTTPS/WSS 将中断；立即人工介入续期或替换 Secret。"

- alert: CertificateNotReady
  expr: certmanager_certificate_ready_status{condition="False"} == 1
  for: 15m
  labels: { severity: warning }
  annotations:
    summary: "cert-manager Certificate 未就绪 ({{ $labels.namespace }}/{{ $labels.name }})"
    description: "自动签发/续期失败，检查 ACME Challenge、DNS 与 APISIX Ingress。"

- alert: CertManagerAbsent
  expr: absent(up{job=~".*cert-manager.*"})
  for: 30m
  labels: { severity: info }
  annotations:
    summary: "未发现 cert-manager 抓取目标"
    description: "确认 cert-manager 监控抓取已配置，否则证书到期告警失效。"
```

> 若 Prometheus 未抓取 cert-manager（默认 `:9402/metrics`），需补充 scrape job；上架前用
> `kubectl -n cert-manager port-forward svc/cert-manager 9402` + `curl localhost:9402/metrics | grep certmanager_certificate` 核对指标名。

## 4. 待外部环境落实
- 真实域名与 DNS 托管记录、ACME 邮箱注入；
- 公网 80/443 入口与 APISIX Ingress Controller 实际部署验证（ACME 挑战实测）；
- §3 告警规则已纳入 `deploy/observability/prometheus/rules/platform-and-capacity.yml`，上线前需在集群 Prometheus 配置 `cert-manager`（`:9402/metrics`）抓取目标。
