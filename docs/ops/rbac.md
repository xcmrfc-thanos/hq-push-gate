# 运维管理面 RBAC 与审计（biz-service）

> 适用范围：`biz-service` 暴露的 `/api/v1/admin/**`（bench、metrics overview、commerce grant）。
> 契约来源：docs/11 §4/§7.3、docs/13 §四（认证与权限）、docs/14 P1-4。

## 1. 鉴权矩阵

| 凭据 | 条件 | 结果 | 审计操作人 |
|---|---|---|---|
| `Authorization: Bearer <access JWT>` | JWT 有效（`typ=access`）、`user.status=1`、`user.role=ADMIN` | 允许 | `user.username`（真实管理员账号） |
| `Authorization: Bearer <access JWT>` | JWT 有效但 `role != ADMIN`（如普通用户） | 403 `40300` | — |
| `X-Internal-Token: <token>` | 恒时比较匹配 `HQ_INTERNAL_TOKEN`（兼容 `HQ_INTERNAL_TOKEN_PREVIOUS` 灰度期） | 允许 | `internal-token`（共享口令无个人身份，明确标注） |
| 缺失 / 无效 | — | 401（JWT 失败 `40101`；内部口令失败 `40103`） | — |

共享内部口令路径继续保留，供 `apps/admin` 内网管理台与内网运维工具使用；公网 `/api/v1/admin/*` 仍由 APISIX 显式 403 阻断（docs/13 P0-1），两道防线均不可省略。

## 2. 多管理员账号

`user.role` 为每账号独立字段，可直接支持多个 ADMIN 账号（无需共享口令、无需改表）：

```sql
-- 查看管理员
SELECT id, username, role, status FROM "user" WHERE role = 'ADMIN';

-- 提升已有账号为管理员（运维在受控通道执行；注册接口只能创建 USER）
UPDATE "user" SET role = 'ADMIN' WHERE username = 'alice';

-- 撤销管理员
UPDATE "user" SET role = 'USER' WHERE username = 'alice';
```

启动/运维建议：
- 迁移完成后管理员账号仍使用 BCrypt 口令，适合配置较长随机口令并独立保管；
- 生产环境 `HQ_PROFILE=prod` 下必须通过 Secret 注入强 `HQ_JWT_SECRET` 与 `HQ_INTERNAL_TOKEN`（见 `docs/ops/secrets-rotation.md`），禁止回落仓库默认值；
- 管理端写操作全部写入 `admin_audit_log(operator, action, target_type, target_id, detail)`，`operator` 只取自已认证主体，**忽略请求体中的 `operator` 字段**（防伪造审计）。

## 3. 已覆盖审计动作

| 接口 | action | operator 来源 |
|---|---|---|
| `POST /api/v1/admin/commerce/grant` | `grant_plan`（CommerceService） | AdminGuard principal（username / internal-token） |
| `POST /api/v1/admin/bench/tick-source` | `bench_tick_source` | AdminGuard principal |
| `POST /api/v1/admin/bench/users` | `bench_create_users` | AdminGuard principal |
| `POST /api/v1/admin/bench/rules` | `bench_create_rules` | AdminGuard principal |
| `POST /api/v1/admin/secrets/backfill` | `backfill_plaintext_secrets` | AdminGuard principal |

`GET /api/v1/admin/metrics/overview` 为只读观测接口，仅鉴权不写审计。
