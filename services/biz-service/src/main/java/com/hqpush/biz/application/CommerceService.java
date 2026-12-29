package com.hqpush.biz.application;

import com.hqpush.biz.application.exception.BadRequestException;
import com.hqpush.biz.domain.UserVip;
import com.hqpush.biz.infrastructure.persistence.AuditMapper;
import com.hqpush.biz.infrastructure.persistence.UserMapper;
import com.hqpush.biz.infrastructure.persistence.UserVipMapper;
import com.hqpush.biz.infrastructure.redis.RateLimiter;
import com.hqpush.biz.infrastructure.redis.VipCache;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.stereotype.Service;
import org.springframework.transaction.PlatformTransactionManager;
import org.springframework.transaction.annotation.Transactional;
import org.springframework.transaction.support.TransactionSynchronization;
import org.springframework.transaction.support.TransactionSynchronizationManager;
import org.springframework.transaction.support.TransactionTemplate;

import java.util.Date;
import java.util.List;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicReference;
import java.util.regex.Pattern;

/**
 * 商业化套餐与用户联系方式绑定服务（套餐发放、过期行锁降级、邮箱与手机号自助绑定）。
 *
 * <p>多端点 Webhook/IM 绑定已统一收口至 {@link WebhookEndpointService}。</p>
 */
@Service
public class CommerceService {

    private static final Logger log = LoggerFactory.getLogger(CommerceService.class);
    private static final Pattern PHONE = Pattern.compile("^1[3-9]\\d{9}$");
    private static final Pattern EMAIL = Pattern.compile("^[^@\\s]+@[^@\\s]+\\.[^@\\s]+$");

    private final UserVipMapper vip;
    private final UserMapper users;
    private final AuditMapper audit;
    private final VipCache cache;
    private final RateLimiter rateLimiter;
    private final TransactionTemplate txTemplate;

    public CommerceService(UserVipMapper vip, UserMapper users, AuditMapper audit,
                           VipCache cache, RateLimiter rateLimiter,
                           PlatformTransactionManager txManager) {
        this.vip = vip;
        this.users = users;
        this.audit = audit;
        this.cache = cache;
        this.rateLimiter = rateLimiter;
        this.txTemplate = txManager == null ? null : new TransactionTemplate(txManager);
    }

    public static VipCache.Tier tier(String planType) {
        return VipCache.tier(planType);
    }

    /** 读取用户当前生效套餐（优先命中完整 {@link VipCache} 快照，未命中或缺失元数据时回源 PG 并回填）。 */
    public UserVip planOf(String userId) {
        VipCache.CachedVip cached = cache.get(userId);
        if (cached != null) {
            return VipCache.materialize(userId, cached.planType(), cached.channelDefault(), cached.expireTime());
        }
        UserVip stored = vip.findByUserId(userId);
        if (stored == null) {
            return freeUserVip(userId, "email");
        }
        String channel = normalizeChannel(stored.getChannelDefault());
        if (stored.getExpireTime() != null && !stored.getExpireTime().after(new Date())) {
            cache.set(userId, "free", null, channel);
            return freeUserVip(userId, channel);
        }
        cache.set(userId, stored.getPlanType(), stored.getExpireTime(), channel);
        return stored;
    }

    /** 管理端发放或续期套餐，并在事务提交后刷新 {@link VipCache}。 */
    @Transactional
    public UserVip grant(String userId, String planType, Date expire, String operator) {
        if (!tierSupported(planType)) {
            throw new BadRequestException("plan_type must be free|vip1|vip2|vip3");
        }
        UserVip existing = vip.findByUserId(userId);
        String channel = normalizeChannel(existing == null ? null : existing.getChannelDefault());
        VipCache.Tier t = tier(planType);
        UserVip v = new UserVip();
        v.setUserId(userId);
        v.setPlanType(planType);
        v.setExpireTime(expire);
        v.setH5MaxSub(t.h5());
        v.setApiMaxSub(t.api());
        v.setAllowSms(t.sms());
        v.setChannelDefault(channel);
        vip.upsert(v);
        runAfterCommit(() -> cache.set(userId, planType, expire, channel));
        audit.insert(operator == null || operator.isBlank() ? "admin" : operator,
                "grant_plan", "user", userId,
                "plan=" + planType + " expire=" + (expire == null ? "-" : expire));
        return v;
    }

    /** 自助绑定邮箱（格式校验 + 账号动作限流 + 脱敏日志）。 */
    public void bindEmail(String userId, String email) {
        rateLimiter.checkAccountAction(userId);
        if (email == null || !EMAIL.matcher(email).matches()) {
            throw new BadRequestException("invalid email");
        }
        users.updateEmail(userId, email);
        log.info("bind email updated userId={} email={}", userId, PiiMasker.maskEmail(email));
    }

    /** 自助绑定手机号（格式校验 + 账号与手机号双维限流 + 脱敏日志）。 */
    public void bindPhone(String userId, String phone) {
        rateLimiter.checkAccountAction(userId);
        if (phone == null || !PHONE.matcher(phone).matches()) {
            throw new BadRequestException("invalid phone (1[3-9]xxxxxxxxx)");
        }
        rateLimiter.checkPhone(phone);
        users.updatePhone(userId, phone);
        log.info("bind phone updated userId={} phone={}", userId, PiiMasker.maskPhone(phone));
    }

    /**
     * 到期套餐批量降级：逐用户独立短事务内执行 {@code SELECT ... FOR UPDATE} 并复核 {@code expire_time}，
     * 防止与并发续期操作竞争覆盖；提交后刷新 {@link VipCache}。
     */
    public int expireOverdue() {
        Date now = new Date();
        List<String> expired = vip.findExpired(now);
        if (expired == null || expired.isEmpty()) {
            return 0;
        }
        int downgraded = 0;
        for (String userId : expired) {
            AtomicBoolean applied = new AtomicBoolean(false);
            AtomicReference<String> channelRef = new AtomicReference<>("email");
            Runnable work = () -> {
                UserVip locked = vip.findByUserIdForUpdate(userId);
                if (locked == null || "free".equals(locked.getPlanType())
                        || locked.getExpireTime() == null || locked.getExpireTime().after(now)) {
                    return;
                }
                String channel = normalizeChannel(locked.getChannelDefault());
                channelRef.set(channel);
                VipCache.Tier freeTier = tier("free");
                UserVip v = new UserVip();
                v.setUserId(userId);
                v.setPlanType("free");
                v.setExpireTime(null);
                v.setH5MaxSub(freeTier.h5());
                v.setApiMaxSub(freeTier.api());
                v.setAllowSms(false);
                v.setChannelDefault(channel);
                vip.upsert(v);
                audit.insert("scheduler", "expire_downgrade", "user", userId, "expire_time passed -> free");
                applied.set(true);
            };
            if (txTemplate != null) {
                txTemplate.executeWithoutResult(status -> work.run());
            } else {
                work.run();
            }
            if (applied.get()) {
                cache.set(userId, "free", null, channelRef.get());
                downgraded++;
            }
        }
        return downgraded;
    }

    private static UserVip freeUserVip(String userId, String channelDefault) {
        UserVip v = new UserVip();
        v.setUserId(userId);
        v.setPlanType("free");
        v.setH5MaxSub(5);
        v.setApiMaxSub(20);
        v.setAllowSms(false);
        v.setChannelDefault(channelDefault);
        return v;
    }

    private static String normalizeChannel(String channelDefault) {
        return (channelDefault == null || channelDefault.isBlank()) ? "email" : channelDefault.trim();
    }

    private static boolean tierSupported(String p) {
        return "free".equals(p) || "vip1".equals(p) || "vip2".equals(p) || "vip3".equals(p);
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
}
