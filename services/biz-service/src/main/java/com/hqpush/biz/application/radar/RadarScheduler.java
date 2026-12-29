package com.hqpush.biz.application.radar;

import com.hqpush.biz.domain.StrategyRadar;
import com.hqpush.biz.infrastructure.persistence.StrategyRadarMapper;
import com.hqpush.rulecore.calendar.MarketCalendar;
import jakarta.annotation.PreDestroy;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.stereotype.Component;

import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.Semaphore;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;

/**
 * 策略雷达无锁多副本定时调度器：通过 {@code FOR UPDATE SKIP LOCKED} 原子认领到期雷达，
 * 满批连续排空，并以 JDK 21 虚拟线程 + 有界信号量并发派发（支撑万级活跃雷达）。
 */
@Component
public class RadarScheduler {

    private static final Logger log = LoggerFactory.getLogger(RadarScheduler.class);
    static final int BATCH_LIMIT = 200;
    static final int DEFAULT_CONCURRENCY = 32;
    private static final int MAX_DRAIN_BATCHES = 200;

    private final StrategyRadarMapper mapper;
    private final RadarExecutionService executionService;
    private final boolean schedulerEnabled;
    private final Semaphore concurrencyGate;
    private final ExecutorService virtualExecutor = Executors.newVirtualThreadPerTaskExecutor();

    @Autowired
    public RadarScheduler(StrategyRadarMapper mapper,
                          RadarExecutionService executionService,
                          @Value("${hq.radar.enabled:true}") boolean schedulerEnabled,
                          @Value("${hq.radar.concurrency:32}") int maxConcurrency) {
        this.mapper = mapper;
        this.executionService = executionService;
        this.schedulerEnabled = schedulerEnabled;
        this.concurrencyGate = new Semaphore(Math.max(1, maxConcurrency));
    }

    public RadarScheduler(StrategyRadarMapper mapper,
                          RadarExecutionService executionService,
                          boolean schedulerEnabled) {
        this(mapper, executionService, schedulerEnabled, DEFAULT_CONCURRENCY);
    }

    @Scheduled(fixedDelayString = "${hq.radar.poll-ms:2000}")
    public void pollDueRadars() {
        if (!schedulerEnabled) {
            return;
        }
        for (int batchIdx = 0; batchIdx < MAX_DRAIN_BATCHES && !Thread.currentThread().isInterrupted(); batchIdx++) {
            List<StrategyRadar> claimed;
            try {
                claimed = mapper.claimDueActive(BATCH_LIMIT);
            } catch (Exception e) {
                log.debug("claimDueActive radars skipped: {}", e.getMessage());
                return;
            }
            if (claimed == null || claimed.isEmpty()) {
                return;
            }
            dispatchBatch(claimed);
            if (claimed.size() < BATCH_LIMIT) {
                return;
            }
        }
    }

    private void dispatchBatch(List<StrategyRadar> batch) {
        List<Future<?>> tasks = new ArrayList<>(batch.size());
        for (StrategyRadar r : batch) {
            if (r.isTradingHoursOnly() && !MarketCalendar.isTradingHours(r.getMarket())) {
                continue;
            }
            tasks.add(virtualExecutor.submit(() -> {
                boolean acquired = false;
                try {
                    concurrencyGate.acquire();
                    acquired = true;
                    executionService.evaluate(r, false);
                } catch (InterruptedException ie) {
                    Thread.currentThread().interrupt();
                } catch (Exception e) {
                    log.warn("evaluate radar {} failed: {}", r.getId(), e.getMessage());
                } finally {
                    if (acquired) {
                        concurrencyGate.release();
                    }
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
        virtualExecutor.shutdown();
        try {
            if (!virtualExecutor.awaitTermination(10, TimeUnit.SECONDS)) {
                virtualExecutor.shutdownNow();
            }
        } catch (InterruptedException e) {
            virtualExecutor.shutdownNow();
            Thread.currentThread().interrupt();
        }
    }
}
