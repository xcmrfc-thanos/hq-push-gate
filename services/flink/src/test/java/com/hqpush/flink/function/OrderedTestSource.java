package com.hqpush.flink.function;

import org.apache.flink.api.connector.source.Boundedness;
import org.apache.flink.api.connector.source.ReaderOutput;
import org.apache.flink.api.connector.source.Source;
import org.apache.flink.api.connector.source.SourceReader;
import org.apache.flink.api.connector.source.SourceReaderContext;
import org.apache.flink.api.connector.source.SourceSplit;
import org.apache.flink.api.connector.source.SplitEnumerator;
import org.apache.flink.api.connector.source.SplitEnumeratorContext;
import org.apache.flink.core.io.InputStatus;
import org.apache.flink.core.io.SimpleVersionedSerializer;

import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.function.Supplier;

/**
 * 基于 Flink 2.3.1 FLIP-27 {@link Source} API 的有序有界测试源（不依赖遗留 {@code SourceFunction}）。
 *
 * <p>通过 {@link CompletableFuture} 协调双流发射顺序，使规则流先于行情流完成注入且不阻塞 Flink 邮箱线程。</p>
 */
final class OrderedTestSource<T> implements Source<T, OrderedTestSource.SingleSplit, Void> {

    private static final long serialVersionUID = 1L;
    private static final Map<String, Spec<?>> SPECS = new ConcurrentHashMap<>();
    private static final AtomicInteger SEQ = new AtomicInteger();

    private final String id;

    private OrderedTestSource(String id) {
        this.id = id;
    }

    static <T> OrderedTestSource<T> of(
            List<T> items, CompletableFuture<Void> signalDone,
            CompletableFuture<Void> waitFor, long delayMs) {
        return holdUntil(items, signalDone, waitFor, delayMs, null);
    }

    static <T> OrderedTestSource<T> holdUntil(
            List<T> items, CompletableFuture<Void> signalDone,
            CompletableFuture<Void> waitFor, long delayMs, CompletableFuture<Void> holdOpen) {
        String id = "src-" + SEQ.incrementAndGet();
        SPECS.put(id, new Spec<>(items, signalDone, waitFor, delayMs, holdOpen));
        return new OrderedTestSource<>(id);
    }

    private record Spec<T>(
            List<T> items, CompletableFuture<Void> signalDone,
            CompletableFuture<Void> waitFor, long delayMs, CompletableFuture<Void> holdOpen) {}

    static final class SingleSplit implements SourceSplit {
        @Override public String splitId() { return "0"; }
    }

    @Override public Boundedness getBoundedness() { return Boundedness.BOUNDED; }

    @Override
    @SuppressWarnings("unchecked")
    public SourceReader<T, SingleSplit> createReader(SourceReaderContext ctx) {
        return new Reader<>(id, (Spec<T>) SPECS.get(id));
    }

    @Override
    public SplitEnumerator<SingleSplit, Void> createEnumerator(
            SplitEnumeratorContext<SingleSplit> ctx) {
        return new Enumerator(ctx);
    }

    @Override
    public SplitEnumerator<SingleSplit, Void> restoreEnumerator(
            SplitEnumeratorContext<SingleSplit> ctx, Void cp) {
        return new Enumerator(ctx);
    }

    @Override
    public SimpleVersionedSerializer<SingleSplit> getSplitSerializer() {
        return emptySerializer(SingleSplit::new);
    }

    @Override
    public SimpleVersionedSerializer<Void> getEnumeratorCheckpointSerializer() {
        return emptySerializer(() -> null);
    }

    private static <V> SimpleVersionedSerializer<V> emptySerializer(Supplier<V> factory) {
        return new SimpleVersionedSerializer<>() {
            @Override public int getVersion() { return 1; }
            @Override public byte[] serialize(V obj) { return new byte[0]; }
            @Override public V deserialize(int version, byte[] bytes) { return factory.get(); }
        };
    }

    private static final class Enumerator implements SplitEnumerator<SingleSplit, Void> {
        private final SplitEnumeratorContext<SingleSplit> ctx;
        private boolean assigned;

        Enumerator(SplitEnumeratorContext<SingleSplit> ctx) { this.ctx = ctx; }

        @Override public void start() {}
        @Override public void handleSplitRequest(int subtaskId, String host) {}
        @Override public void addSplitsBack(List<SingleSplit> splits, int subtaskId) {}
        @Override public Void snapshotState(long checkpointId) { return null; }
        @Override public void close() {}

        @Override
        public void addReader(int subtaskId) {
            if (!assigned) {
                assigned = true;
                ctx.assignSplit(new SingleSplit(), subtaskId);
            }
            ctx.signalNoMoreSplits(subtaskId);
        }
    }

    private static final class Reader<T> implements SourceReader<T, SingleSplit> {
        private final String id;
        private final Spec<T> spec;
        private final CompletableFuture<Void> splitFuture = new CompletableFuture<>();
        private boolean hasSplit;
        private boolean noMoreSplits;
        private int index;

        Reader(String id, Spec<T> spec) {
            this.id = id;
            this.spec = spec;
        }

        @Override public void start() {}
        @Override public List<SingleSplit> snapshotState(long cpId) { return Collections.emptyList(); }
        @Override public void close() { SPECS.remove(id); }

        @Override
        public InputStatus pollNext(ReaderOutput<T> output) {
            if (!hasSplit) {
                return noMoreSplits ? InputStatus.END_OF_INPUT : InputStatus.NOTHING_AVAILABLE;
            }
            if (spec.waitFor != null && !spec.waitFor.isDone()) {
                return InputStatus.NOTHING_AVAILABLE;
            }
            if (index < spec.items.size()) {
                output.collect(spec.items.get(index++));
                return InputStatus.MORE_AVAILABLE;
            }
            if (spec.signalDone != null && !spec.signalDone.isDone()) {
                if (spec.delayMs > 0) {
                    CompletableFuture.delayedExecutor(spec.delayMs, TimeUnit.MILLISECONDS)
                            .execute(() -> spec.signalDone.complete(null));
                } else {
                    spec.signalDone.complete(null);
                }
            }
            if (spec.holdOpen != null && !spec.holdOpen.isDone()) {
                return InputStatus.NOTHING_AVAILABLE;
            }
            return InputStatus.END_OF_INPUT;
        }

        @Override
        public CompletableFuture<Void> isAvailable() {
            if (!hasSplit && !noMoreSplits) {
                return splitFuture;
            }
            if (spec.waitFor != null && !spec.waitFor.isDone()) {
                return spec.waitFor;
            }
            if (index >= spec.items.size() && spec.holdOpen != null && !spec.holdOpen.isDone()) {
                return spec.holdOpen;
            }
            return CompletableFuture.completedFuture(null);
        }

        @Override public void addSplits(List<SingleSplit> splits) {
            if (!splits.isEmpty()) { hasSplit = true; }
            splitFuture.complete(null);
        }

        @Override public void notifyNoMoreSplits() {
            noMoreSplits = true;
            splitFuture.complete(null);
        }
    }
}
