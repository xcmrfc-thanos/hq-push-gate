package com.hqpush.biz.application;

import com.hqpush.biz.domain.*;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.stereotype.Service;
import org.springframework.transaction.PlatformTransactionManager;
import org.springframework.transaction.annotation.Transactional;
import org.springframework.transaction.support.TransactionSynchronization;
import org.springframework.transaction.support.TransactionSynchronizationManager;
import org.springframework.transaction.support.TransactionTemplate;

import java.util.Date;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.regex.Pattern;

/** 商业化闭环（docs/12 B19）：套餐发放/续期（管理端）+ 自助绑定（用户面）。
 *  档位数值以 docs/10 §3.1 为准（free 5/20 · vip1 10/50 · vip2 20/100 · vip3 50/300），
 *  B19 首次把 vip1~3 档位落代码（原仅文档）。 */
@Service
public class CommerceService {

    private static final Logger log = LoggerFactory.getLogger(CommerceService.class);
    private static final Pattern PHONE = Pattern.compile("^1[3-9]\\d{9}$");
    private static final Pattern EMAIL = Pattern.compile("^[^@\\s]+@[^@\\s]+\\.[^@\\s]+$");

    public record Tier(int h5, int api, boolean sms) {
    }

    public static Tier tier(String planType) {
        return switch (planType == null ? "free" : planType) {
            case "vip1" -> new Tier(10, 50, true);
            case "vip2" -> new Tier(20, 100, true);
            case "vip3" -> new Tier(50, 300, true);
            default -> new Tier(5, 20, false);
        };
    }

    /** 套餐读取（无记录按 free 默认值，docs/10 §3.1）。B22：优先 Redis 缓存（VipCache），
     *  未命中回源 PostgreSQL 并回填（配额按 tier() 推导，与落库值一致——档位硬编码于业务层）。 */
    public UserVip planOf(String userId) {
        // 完整快照命中（planType/channelDefault/expireTime）：直接物化，不再回查 PostgreSQL。
        VipCache.CachedVip cached = cache.get(userId);
        if (cached != null) {
            return VipCache.materialize(userId, cached.planType(), cached.channelDefault(), cached.expireTime());
        }
        String pt = cache.planType(userId);
        if (pt != null) {
            // 兼容存量旧缓存（缺元数据）：回源一次补齐 channelDefault/expireTime 并回填完整快照。
            UserVip stored = vip.findByUserId(userId);
            if (stored != null) {
                cache.set(userId, pt, stored.getExpireTime(), stored.getChannelDefault());
                return VipCache.materialize(userId, pt, stored.getChannelDefault(), stored.getExpireTime());
            }
            UserVip materialized = VipCache.materialize(userId, pt);
            cache.set(userId, pt, null, materialized.getChannelDefault());
            return materialized;
        }
        UserVip v = vip.findByUserId(userId);
        if (v == null) {
            v = freeUserVip(userId);
        } else {
            cache.set(userId, v.getPlanType(), v.getExpireTime(), v.getChannelDefault()); // 回填缓存
        }
        return v;
    }

    private static UserVip freeUserVip(String userId) {
        UserVip v = new UserVip();
        v.setUserId(userId);
        v.setPlanType("free");
        v.setH5MaxSub(5);
        v.setApiMaxSub(20);
        v.setAllowSms(false);
        v.setChannelDefault("email");
        return v;
    }

    private final UserVipMapper vip;
    private final UserMapper users;
    private final AuditMapper audit;
    private final VipCache cache;
    private final RateLimiter rateLimiter;
    private final JdbcTemplate jdbc;
    private final boolean prod;
    private final TransactionTemplate txTemplate;

    public CommerceService(UserVipMapper vip, UserMapper users, AuditMapper audit, VipCache cache,
                           RateLimiter rateLimiter) {
        this(vip, users, audit, cache, rateLimiter, null, "dev", null);
    }

    public CommerceService(UserVipMapper vip, UserMapper users, AuditMapper audit, VipCache cache,
                           RateLimiter rateLimiter, JdbcTemplate jdbc) {
        this(vip, users, audit, cache, rateLimiter, jdbc, "dev", null);
    }

    @Autowired
    public CommerceService(UserVipMapper vip, UserMapper users, AuditMapper audit, VipCache cache,
                           RateLimiter rateLimiter, JdbcTemplate jdbc,
                           @Value("${hq.profile:dev}") String profile,
                           PlatformTransactionManager txManager) {
        this.vip = vip;
        this.users = users;
        this.audit = audit;
        this.cache = cache;
        this.rateLimiter = rateLimiter;
        this.jdbc = jdbc;
        this.prod = "prod".equals(profile);
        this.txTemplate = txManager == null ? null : new TransactionTemplate(txManager);
    }

    /** 管理端发放/变更套餐（操作审计留痕，operator=管理端标识）。 */
    @Transactional
    public UserVip grant(String userId, String planType, Date expire, String operator) {
        if (!tierSupported(planType)) {
            throw new RuleService.BadRequestException("plan_type must be free|vip1|vip2|vip3");
        }
        // upsert 保留已有非空 channel_default，仅在缺失/空白时回落 email。
        UserVip existing = vip.findByUserId(userId);
        String channel = existing != null && existing.getChannelDefault() != null
                && !existing.getChannelDefault().isBlank()
                ? existing.getChannelDefault().trim() : "email";
        Tier t = tier(planType);
        UserVip v = new UserVip();
        v.setUserId(userId);
        v.setPlanType(planType);
        v.setExpireTime(expire);
        v.setH5MaxSub(t.h5());
        v.setApiMaxSub(t.api());
        v.setAllowSms(t.sms());
        v.setChannelDefault(channel);
        vip.upsert(v);
        // B22：事务提交后再写缓存，防事务回滚写脏缓存。
        runAfterCommit(() -> cache.set(userId, planType, expire, channel));
        audit.insert(operator == null || operator.isBlank() ? "admin" : operator, "grant_plan", "user",
                userId, "plan=" + planType + " expire=" + (expire == null ? "-" : expire));
        return v;
    }

    private static void runAfterCommit(Runnable action) {
        if (TransactionSynchronizationManager.isSynchronizationActive()) {
            TransactionSynchronizationManager.registerSynchronization(new TransactionSynchronization() {
                @Override
                public void afterCommit() {
                    action.run();
                }
            });
        } else {
            action.run();
        }
    }

    /** 自助绑定（用户面，JWT）：email/phone 严格格式校验（违规即 400）+ Redis 按账号/手机号限频。 */
    public void bindEmail(String userId, String email) {
        rateLimiter.checkAccountAction(userId);
        if (email == null || !EMAIL.matcher(email).matches()) {
            throw new RuleService.BadRequestException("invalid email");
        }
        users.updateEmail(userId, email);
        log.info("bind email updated userId={} email={}", userId, PiiMasker.maskEmail(email));
    }

    public void bindPhone(String userId, String phone) {
        rateLimiter.checkAccountAction(userId);
        if (phone == null || !PHONE.matcher(phone).matches()) {
            throw new RuleService.BadRequestException("invalid phone (1[3-9]xxxxxxxxx)");
        }
        rateLimiter.checkPhone(phone);
        users.updatePhone(userId, phone);
        log.info("bind phone updated userId={} phone={}", userId, PiiMasker.maskPhone(phone));
    }

    /** 自助绑定钉钉/飞书群机器人（格式 URL|secret|keyword；空字符串解绑）。
     *  channelDefault 可选（sms|email|dd|feishu，docs/10 §3.1）——绑定 IM 后即可切默认通道，
     *  打通 dispatcher 的 dd/feishu 路径（Step1 D10-3 死路径修复）。
     *  凭据入库前 SecretBox 加密；免费用户无 user_vip 行时 UPSERT 建行真实落盘。 */
    public void bindWebhooks(String userId, String dingtalk, String feishu, String channelDefault) {
        rateLimiter.checkAccountAction(userId);
        // null=保持不变；非 null（含空串 ""）更新字段，空串表示显式清空（channelDefault 空串回落 email）。
        // 含 *** 的值为脱敏回显占位，必须保留库中真实 webhook 不被覆盖（映射为 null 走 COALESCE）。
        boolean masked = isMaskedWebhook(dingtalk) || isMaskedWebhook(feishu);
        String dt = dingtalk == null ? null : safeWebhook(dingtalk);
        String fs = feishu == null ? null : safeWebhook(feishu);
        String cd = null;
        if (channelDefault != null) {
            String trimmed = channelDefault.trim();
            cd = trimmed.isEmpty() ? "email" : trimmed;
            if (!List.of("sms", "email", "dd", "feishu").contains(cd)) {
                throw new RuleService.BadRequestException("invalid channel_default");
            }
        }
        if (dt == null && fs == null && cd == null && !masked) {
            return;
        }
        String storedDt = protectWebhook(dt);
        String storedFs = protectWebhook(fs);
        if (jdbc != null) {
            jdbc.update("INSERT INTO user_vip (user_id, plan_type, expire_time, h5_max_sub, api_max_sub, allow_sms, "
                            + "channel_default, dingtalk_webhook, feishu_webhook) "
                            + "VALUES (?, 'free', NULL, 5, 20, false, COALESCE(CAST(? AS text), 'email'), "
                            + "CAST(? AS text), CAST(? AS text)) "
                            + "ON CONFLICT (user_id) DO UPDATE SET "
                            + "dingtalk_webhook = COALESCE(CAST(? AS text), user_vip.dingtalk_webhook), "
                            + "feishu_webhook = COALESCE(CAST(? AS text), user_vip.feishu_webhook), "
                            + "channel_default = COALESCE(CAST(? AS text), user_vip.channel_default)",
                    userId, cd, storedDt, storedFs, storedDt, storedFs, cd);
            return;
        }
        if (masked && dt == null && fs == null && cd == null) {
            return;
        }
        // 兼容无 JdbcTemplate 的单测构造路径（Mapper 同样为 UPSERT + COALESCE 局部更新）
        vip.updateWebhooks(userId, storedDt, storedFs, cd);
    }

    private static boolean isMaskedWebhook(String raw) {
        return raw != null && raw.contains("***");
    }

    /** 入库前加密 webhook 凭据；dev 无主密钥回退明文兼容，prod fail-closed。 */
    private String protectWebhook(String raw) {
        if (raw == null || raw.isEmpty()) {
            return raw;
        }
        try {
            return SecretBox.encrypt(raw);
        } catch (IllegalStateException e) {
            if (prod) {
                throw new SecretStorageUnavailableException(
                        "HQ_MASTER_KEYS not configured; refusing plaintext webhook in prod");
            }
            log.warn("HQ_MASTER_KEYS not configured; webhook stored plaintext (dev legacy 口径)");
            return raw;
        }
    }

    /** 读取 webhook 凭据：v1: 密文透明解密，历史明文原样返回。 */
    static String decryptStoredWebhook(String stored) {
        if (stored == null || stored.isBlank()) {
            return "";
        }
        if (!stored.startsWith("v1:")) {
            return stored;
        }
        try {
            return SecretBox.decrypt(stored);
        } catch (Exception e) {
            log.warn("decrypt webhook failed: {}", e.getMessage());
            return "";
        }
    }

    /** /api/v1/me/plan 安全回显绑定状态：仅返回 URL 掩码与 "|***" 密钥占位，不泄露加签密钥。 */
    public Map<String, String> maskedWebhookBindings(String userId) {
        Map<String, String> out = new LinkedHashMap<>();
        out.put("dingtalkWebhook", "");
        out.put("feishuWebhook", "");
        if (jdbc == null) {
            return out;
        }
        try {
            List<String[]> rows = jdbc.query(
                    "SELECT COALESCE(dingtalk_webhook, ''), COALESCE(feishu_webhook, '') "
                            + "FROM user_vip WHERE user_id = ?",
                    (rs, rowNum) -> new String[]{rs.getString(1), rs.getString(2)}, userId);
            if (!rows.isEmpty()) {
                out.put("dingtalkWebhook", maskWebhookBinding(decryptStoredWebhook(rows.get(0)[0])));
                out.put("feishuWebhook", maskWebhookBinding(decryptStoredWebhook(rows.get(0)[1])));
            }
        } catch (Exception e) {
            log.warn("query webhook bindings failed userId={}: {}", userId, e.getMessage());
        }
        return out;
    }

    /** 脱敏 IM webhook 绑定：URL query 参数值掩码，|secret 段以 *** 替代（保留关键词段）。 */
    static String maskWebhookBinding(String raw) {
        if (raw == null || raw.isBlank()) {
            return "";
        }
        String[] parts = raw.trim().split("\\|", -1);
        StringBuilder sb = new StringBuilder(maskUrlQuery(maskUrlPath(parts[0].trim())));
        if (parts.length > 1) {
            sb.append('|');
            if (!parts[1].isBlank()) {
                sb.append("***");
            }
        }
        if (parts.length > 2 && !parts[2].isBlank()) {
            sb.append('|').append(parts[2].trim());
        }
        return sb.toString();
    }

    /** 飞书等 path 型 webhook token（/hook/<token>）同样脱敏，防止明文下发前端。 */
    private static String maskUrlPath(String rawUrl) {
        int q = rawUrl.indexOf('?');
        String base = q >= 0 ? rawUrl.substring(0, q) : rawUrl;
        String query = q >= 0 ? rawUrl.substring(q) : "";
        int scheme = base.indexOf("://");
        int pathStart = base.indexOf('/', scheme >= 0 ? scheme + 3 : 0);
        if (pathStart < 0) {
            return rawUrl;
        }
        String[] segs = base.substring(pathStart).split("/", -1);
        for (int i = 0; i < segs.length - 1; i++) {
            if ("hook".equalsIgnoreCase(segs[i]) || "webhook".equalsIgnoreCase(segs[i])) {
                if (!segs[i + 1].isEmpty()) {
                    segs[i + 1] = "***";
                }
                break;
            }
        }
        return base.substring(0, pathStart) + String.join("/", segs) + query;
    }

    private static String maskUrlQuery(String rawUrl) {
        int q = rawUrl.indexOf('?');
        if (q < 0 || q == rawUrl.length() - 1) {
            return rawUrl;
        }
        String base = rawUrl.substring(0, q + 1);
        String query = rawUrl.substring(q + 1);
        StringBuilder masked = new StringBuilder();
        for (String pair : query.split("&")) {
            if (pair.isEmpty()) {
                continue;
            }
            if (masked.length() > 0) {
                masked.append('&');
            }
            int eq = pair.indexOf('=');
            if (eq >= 0) {
                masked.append(pair, 0, eq).append("=***");
            } else {
                masked.append(pair);
            }
        }
        return base + masked;
    }

    private static String safeWebhook(String raw) {
        if (raw == null || raw.isBlank()) {
            return "";
        }
        String url = raw.trim();
        if (url.contains("***")) {
            return null; // 掩码回显占位：保留原值不覆盖
        }
        if (url.length() > 512) {
            throw new RuleService.BadRequestException("webhook too long");
        }
        String urlPart = url.contains("|") ? url.substring(0, url.indexOf('|')) : url;
        SafeUrlValidator.validateHttpsUrl(urlPart, 512);
        return url;
    }

    /** 到期降级（docs/12 §2.2 B19 收尾）：expire_time 过期的非 free 套餐批量降为 free（停短信）。
     *  由 CommerceScheduler 定时触发；每用户独立短事务更新并写一条审计记录。 */
    public int expireOverdue() {
        Date now = new Date();
        List<String> expired = vip.findExpired(now);
        if (expired == null || expired.isEmpty()) {
            return 0;
        }
        int n = 0;
        for (String uid : expired) {
            final String userId = uid;
            final String[] channelRef = {"email"};
            Runnable work = () -> {
                UserVip stored = vip.findByUserId(userId);
                String channel = stored != null && stored.getChannelDefault() != null
                        && !stored.getChannelDefault().isBlank()
                        ? stored.getChannelDefault().trim() : "email";
                channelRef[0] = channel;
                Tier t = tier("free");
                UserVip v = new UserVip();
                v.setUserId(userId);
                v.setPlanType("free");
                v.setH5MaxSub(t.h5());
                v.setApiMaxSub(t.api());
                v.setAllowSms(false);
                v.setChannelDefault(channel);
                vip.upsert(v);
                audit.insert("scheduler", "expire_downgrade", "user", userId, "expire_time passed -> free");
            };
            if (txTemplate != null) {
                txTemplate.executeWithoutResult(status -> work.run());
            } else {
                work.run();
            }
            // 事务提交后写缓存（每用户独立短事务），下个复核周期摘权。
            cache.set(userId, "free", null, channelRef[0]);
            n++;
        }
        return n;
    }

    private static boolean tierSupported(String p) {
        return "free".equals(p) || "vip1".equals(p) || "vip2".equals(p) || "vip3".equals(p);
    }
}
