package com.hqpush.biz.application.radar;

import com.hqpush.biz.domain.StrategyRadar;
import com.hqpush.biz.infrastructure.persistence.StrategyRadarMapper;
import com.hqpush.biz.infrastructure.redis.DistributedLockTemplate;
import com.hqpush.rulecore.calendar.MarketCalendar;
import jakarta.annotation.PreDestroy;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.stereotype.Component;

import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;

/**
 * 策略雷达定时调度器：按 {@code next_run_at} 拉取到期雷达，基于 {@link MarketCalendar} 过滤开市窗口并并发派发。
 */
@Component
public class RadarScheduler {

    private static final Logger log = LoggerFactory.getLogger(RadarScheduler.class);
    private static final String POLL_LOCK_KEY = "lock:radar:poll";

    private final StrategyRadarMapper mapper;
    private final RadarExecutionService executionService;
    private final DistributedLockTemplate lockTemplate;
    private final boolean schedulerEnabled;
    private final ExecutorService radarPool = Executors.newFixedThreadPool(4, r -> {
        Thread t = new Thread(r, "radar-eval");
        t.setDaemon(true);
        return t;
    });

    public RadarScheduler(StrategyRadarMapper mapper,
                          RadarExecutionService executionService,
                          DistributedLockTemplate lockTemplate,
                          @Value("${hq.radar.enabled:true}") boolean schedulerEnabled) {
        this.mapper = mapper;
        this.executionService = executionService;
        this.lockTemplate = lockTemplate;
        this.schedulerEnabled = schedulerEnabled;
    }

    @Scheduled(fixedDelayString = "${hq.radar.poll-ms:30000}")
    public void pollDueRadars() {
        if (!schedulerEnabled) {
            return;
        }
        if (lockTemplate != null) {
            lockTemplate.executeScheduled(POLL_LOCK_KEY, Duration.ofSeconds(50), "radar.pollDueRadars", this::runBatch);
        } else {
            runBatch();
        }
    }

    private void runBatch() {
        List<StrategyRadar> active;
        try {
            active = mapper.listDueActive(200);
        } catch (Exception e) {
            log.debug("listDueActive radars skipped: {}", e.getMessage());
            return;
        }
        List<Future<?>> tasks = new ArrayList<>();
        for (StrategyRadar r : active) {
            if (r.isTradingHoursOnly() && !MarketCalendar.isTradingHours(r.getMarket())) {
                continue;
            }
            tasks.add(radarPool.submit(() -> {
                try {
                    executionService.evaluate(r, false);
                } catch (Exception e) {
                    log.warn("evaluate radar {} failed: {}", r.getId(), e.getMessage());
                }
            }));
        }
        if (tasks.isEmpty()) {
            return;
        }
        long deadlineNs = System.nanoTime() + TimeUnit.SECONDS.toNanos(45);
        int cancelled = 0;
        for (Future<?> task : tasks) {
            long remainingNs = deadlineNs - System.nanoTime();
            if (remainingNs <= 0L) {
                if (task.cancel(true)) {
                    cancelled++;
                }
                continue;
            }
            try {
                task.get(remainingNs, TimeUnit.NANOSECONDS);
            } catch (TimeoutException te) {
                if (task.cancel(true)) {
                    cancelled++;
                }
            } catch (InterruptedException ie) {
                Thread.currentThread().interrupt();
                for (Future<?> pending : tasks) {
                    pending.cancel(true);
                }
                log.warn("radar poll batch wait interrupted, cancelled pending futures");
                return;
            } catch (Exception e) {
                log.warn("radar poll task ended with error: {}", e.getMessage());
            }
        }
        if (cancelled > 0) {
            log.warn("radar poll batch wait timed out, interrupted {} pending futures", cancelled);
        }
    }

    @PreDestroy
    public void shutdown() {
        radarPool.shutdown();
        try {
            if (!radarPool.awaitTermination(10, TimeUnit.SECONDS)) {
                radarPool.shutdownNow();
            }
        } catch (InterruptedException e) {
            radarPool.shutdownNow();
            Thread.currentThread().interrupt();
        }
    }
}
