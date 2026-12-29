#!/usr/bin/env python3
"""Controlled Kafka tick replay script with isolated ``replay-`` consumer groups.

Safety defaults:
- ``--dry-run`` is the default mode (no Kafka connection, emits audit JSON only).
- Pass ``--apply`` to consume from the source topic and produce to the target topic.
- Consumer groups are always forced to start with ``replay-``.

Usage:
  python3 scripts/ops/replay_kafka_ticks.py --dry-run
  python3 scripts/ops/replay_kafka_ticks.py --apply --topic tick_raw \\
      --from-ts 1767225600000 --to-ts 1767312000000 --group audit --limit 1000 --rate 200
"""
from __future__ import annotations

import argparse
import dataclasses
import datetime as _dt
import json
import os
import time
from collections.abc import Callable, Iterable, Iterator
from typing import Any

DEFAULT_TOPIC = "tick_raw"
DEFAULT_BROKERS = os.environ.get("KAFKA_BROKERS", "127.0.0.1:23003")
GROUP_PREFIX = "replay-"
DEFAULT_IDLE_TIMEOUT_S = 5.0


def ensure_replay_group(group: str | None, topic: str = DEFAULT_TOPIC) -> str:
    """Enforce the ``replay-`` prefix on any consumer group name."""
    raw = (group or "").strip() or (topic or DEFAULT_TOPIC).strip() or DEFAULT_TOPIC
    if not raw.startswith(GROUP_PREFIX):
        raw = GROUP_PREFIX + raw
    if raw == GROUP_PREFIX:
        raw += (topic or DEFAULT_TOPIC).strip() or DEFAULT_TOPIC
    return raw


def _group_arg(value: str) -> str:
    return ensure_replay_group(value)


def parse_timestamp_ms(value: Any, *, end_of_day: bool = False) -> int | None:
    """Parse millisecond/second epoch or ISO-8601 string into epoch milliseconds."""
    if value is None:
        return None
    if isinstance(value, bool):
        raise ValueError("invalid timestamp: bool")
    if isinstance(value, (int, float)):
        num = float(value)
        if num < 0:
            raise ValueError(f"timestamp must be non-negative: {value}")
        return int(round(num * 1000.0)) if abs(num) < 1e10 else int(round(num))
    text = str(value).strip()
    if not text:
        return None
    try:
        return parse_timestamp_ms(float(text))
    except ValueError:
        pass
    iso = text[:-1] + "+00:00" if text.endswith(("Z", "z")) else text
    try:
        if len(iso) == 10:
            day = _dt.date.fromisoformat(iso)
            h, m, s, us = (23, 59, 59, 999999) if end_of_day else (0, 0, 0, 0)
            parsed_dt = _dt.datetime(day.year, day.month, day.day, h, m, s, us)
        else:
            parsed_dt = _dt.datetime.fromisoformat(iso)
        return int(round(parsed_dt.timestamp() * 1000.0))
    except ValueError as exc:
        raise ValueError(f"invalid timestamp: {value!r}") from exc


def should_replay(timestamp_ms: int | None, from_ms: int | None, to_ms: int | None) -> bool:
    if from_ms is None and to_ms is None:
        return True
    if timestamp_ms is None:
        return False
    if from_ms is not None and timestamp_ms < from_ms:
        return False
    if to_ms is not None and timestamp_ms > to_ms:
        return False
    return True


class RateLimiter:
    """Simple fixed-interval rate limiter in messages per second."""

    def __init__(self, rate: float | None) -> None:
        if rate is not None and rate <= 0:
            raise ValueError("rate must be > 0")
        self.rate = float(rate) if rate is not None else 0.0
        self.interval = (1.0 / self.rate) if self.rate > 0 else 0.0
        self._next_at: float | None = None

    def wait(
        self,
        clock: Callable[[], float] = time.monotonic,
        sleep: Callable[[float], None] = time.sleep,
    ) -> None:
        if self.interval <= 0:
            return
        now = clock()
        if self._next_at is None or now >= self._next_at:
            self._next_at = now + self.interval
            return
        delay = self._next_at - now
        if delay > 0:
            sleep(delay)
        self._next_at += self.interval


@dataclasses.dataclass
class ReplayConfig:
    topic: str = DEFAULT_TOPIC
    target_topic: str | None = None
    from_ms: int | None = None
    to_ms: int | None = None
    group: str = "replay-tick_raw"
    rate: float | None = None
    limit: int = 1000
    dry_run: bool = True
    allow_same_topic: bool = False
    brokers: str = DEFAULT_BROKERS
    idle_timeout_s: float = DEFAULT_IDLE_TIMEOUT_S

    def effective_target(self) -> str:
        return (self.target_topic or self.topic).strip() or self.topic

    def validate(self) -> None:
        if not self.topic or not self.topic.strip():
            raise ValueError("topic must not be empty")
        if self.limit is not None and self.limit < 0:
            raise ValueError("limit must be >= 0")
        if self.rate is not None and self.rate <= 0:
            raise ValueError("rate must be > 0")
        if self.idle_timeout_s <= 0:
            raise ValueError("idle-timeout must be > 0")
        if self.from_ms is not None and self.to_ms is not None and self.from_ms > self.to_ms:
            raise ValueError("from-ts must be <= to-ts")
        if not self.dry_run and self.effective_target() == self.topic.strip() and not self.allow_same_topic:
            raise ValueError("refusing to replay into the same topic; pass --allow-same-topic or --target-topic")
        self.group = ensure_replay_group(self.group, self.topic)


@dataclasses.dataclass
class ReplayMessage:
    key: bytes | str | None = None
    value: bytes | str | None = None
    timestamp_ms: int | None = None
    headers: Any = None
    offset: int | None = None
    partition: int | None = None


def _normalize_message(msg: Any) -> ReplayMessage:
    if isinstance(msg, ReplayMessage):
        return msg
    if isinstance(msg, dict):
        ts = msg.get("timestamp_ms", msg.get("timestamp"))
        return ReplayMessage(
            key=msg.get("key"),
            value=msg.get("value"),
            timestamp_ms=int(ts) if ts is not None else None,
            headers=msg.get("headers"),
            offset=msg.get("offset"),
            partition=msg.get("partition"),
        )
    ts = getattr(msg, "timestamp_ms", None)
    if ts is None:
        raw_ts = getattr(msg, "timestamp", None)
        if callable(raw_ts):
            try:
                raw_ts = raw_ts()
            except Exception:  # noqa: BLE001
                raw_ts = None
        if isinstance(raw_ts, (tuple, list)) and len(raw_ts) == 2:
            ts = raw_ts[1]
        elif raw_ts is not None:
            ts = raw_ts
    return ReplayMessage(
        key=getattr(msg, "key", None),
        value=getattr(msg, "value", None),
        timestamp_ms=int(ts) if ts is not None else None,
        headers=getattr(msg, "headers", None),
        offset=getattr(msg, "offset", None),
        partition=getattr(msg, "partition", None),
    )


def resolve_start_and_watermarks(
    consumer: Any,
    topic: str,
    from_ms: int | None,
    topic_partition_cls: Any,
) -> tuple[list[Any], dict[int, int]]:
    """Resolve initial partition high-watermarks and seek positions via ``offsets_for_times``."""
    meta = consumer.list_topics(topic, timeout=10.0)
    topic_meta = meta.topics.get(topic)
    if topic_meta is None or not topic_meta.partitions:
        return [], {}
    part_ids = sorted(topic_meta.partitions.keys())
    watermarks: dict[int, int] = {}
    start_tps: list[Any] = []
    for pid in part_ids:
        lo, hi = consumer.get_watermark_offsets(topic_partition_cls(topic, pid), timeout=10.0)
        watermarks[pid] = int(hi)
        start_tps.append(topic_partition_cls(topic, pid, int(lo)))
    if from_ms is not None:
        lookup = [topic_partition_cls(topic, pid, int(from_ms)) for pid in part_ids]
        resolved = consumer.offsets_for_times(lookup, timeout=10.0)
        start_tps = []
        for tp in resolved:
            hi = watermarks[int(tp.partition)]
            offset = int(tp.offset)
            start_tps.append(topic_partition_cls(topic, int(tp.partition), hi if offset < 0 else min(offset, hi)))
    return start_tps, watermarks


def consume_kafka_messages(config: ReplayConfig) -> Iterator[ReplayMessage]:
    """Seek via ``offsets_for_times`` and stop once all partitions reach initial high-watermarks."""
    try:
        from confluent_kafka import Consumer, KafkaError, TopicPartition  # type: ignore[import-not-found]
    except Exception as exc:
        raise RuntimeError(
            "confluent-kafka is required for live replay; use --dry-run for safe audit"
        ) from exc

    consumer = Consumer(
        {
            "bootstrap.servers": config.brokers,
            "group.id": config.group,
            "enable.auto.commit": False,
            "enable.partition.eof": True,
            "auto.offset.reset": "earliest",
        }
    )
    try:
        start_tps, high_watermarks = resolve_start_and_watermarks(
            consumer, config.topic, config.from_ms, TopicPartition
        )
        if not start_tps:
            return
        done_partitions: set[int] = {
            int(tp.partition) for tp in start_tps if int(tp.offset) >= high_watermarks[int(tp.partition)]
        }
        if len(done_partitions) >= len(high_watermarks):
            return
        consumer.assign([tp for tp in start_tps if int(tp.partition) not in done_partitions])
        last_msg_at = time.monotonic()
        while len(done_partitions) < len(high_watermarks):
            raw = consumer.poll(1.0)
            if raw is None:
                if (time.monotonic() - last_msg_at) >= config.idle_timeout_s:
                    break
                continue
            err = raw.error()
            if err is not None:
                if getattr(err, "code", lambda: None)() == KafkaError._PARTITION_EOF:
                    done_partitions.add(int(raw.partition()))
                    continue
                raise RuntimeError(f"kafka consume error: {err}")
            pid = int(raw.partition())
            offset = int(raw.offset())
            hw = high_watermarks.get(pid, offset + 1)
            if offset >= hw:
                done_partitions.add(pid)
                continue
            last_msg_at = time.monotonic()
            ts_type, ts_ms = raw.timestamp()
            if ts_type == 0:
                ts_ms = None
            yield ReplayMessage(
                key=raw.key(),
                value=raw.value(),
                timestamp_ms=int(ts_ms) if ts_ms is not None else None,
                headers=raw.headers(),
                offset=offset,
                partition=pid,
            )
            if offset >= hw - 1:
                done_partitions.add(pid)
    finally:
        consumer.close()


def kafka_producer_sink(brokers: str) -> tuple[Callable[[ReplayMessage, str], None], Callable[[], None]]:
    """Create a Kafka producer sink returning ``(produce_fn, flush_fn)``."""
    try:
        from confluent_kafka import Producer  # type: ignore[import-not-found]
    except Exception as exc:
        raise RuntimeError(
            "confluent-kafka is required for live replay; use --dry-run for safe audit"
        ) from exc

    producer = Producer({"bootstrap.servers": brokers})

    def _produce(message: ReplayMessage, target_topic: str) -> None:
        kwargs: dict[str, Any] = {
            "topic": target_topic,
            "key": message.key,
            "value": message.value,
            "headers": message.headers,
        }
        if message.timestamp_ms is not None:
            kwargs["timestamp"] = int(message.timestamp_ms)
        producer.produce(**kwargs)
        producer.poll(0)

    def _flush() -> None:
        producer.flush(30)

    return _produce, _flush


def execute_replay(
    config: ReplayConfig,
    messages: Iterable[Any] | None = None,
    sink: Callable[[ReplayMessage, str], None] | None = None,
    *,
    sleep: Callable[[float], None] = time.sleep,
    clock: Callable[[], float] = time.monotonic,
) -> dict[str, Any]:
    """Execute replay logic and return a canonical structured audit summary."""
    config.validate()
    started_iso = _dt.datetime.now(_dt.UTC).isoformat()
    started = clock()
    limiter = RateLimiter(config.rate)
    target = config.effective_target()

    scanned = 0
    matched = 0
    filtered_out = 0
    produced = 0
    errors: list[str] = []
    status = "dry_run" if config.dry_run else "ok"
    flush_fn: Callable[[], None] | None = None

    if config.limit == 0:
        source: Iterable[Any] = []
    elif messages is not None:
        source = messages
    elif config.dry_run:
        source = []
    else:
        source = consume_kafka_messages(config)

    try:
        if not config.dry_run and sink is None:
            sink, flush_fn = kafka_producer_sink(config.brokers)

        for raw in source:
            if config.limit is not None and matched >= config.limit:
                break
            scanned += 1
            try:
                msg = _normalize_message(raw)
                if not should_replay(msg.timestamp_ms, config.from_ms, config.to_ms):
                    filtered_out += 1
                    continue
                matched += 1
                if config.dry_run:
                    continue
                limiter.wait(clock=clock, sleep=sleep)
                if sink is None:
                    raise RuntimeError("replay sink is not configured")
                sink(msg, target)
                produced += 1
            except Exception as exc:  # noqa: BLE001
                errors.append(f"{type(exc).__name__}: {exc}")
        if flush_fn is not None:
            flush_fn()
    except Exception as exc:  # noqa: BLE001
        errors.append(f"{type(exc).__name__}: {exc}")
        status = "error"
    finally:
        elapsed_ms = int(round((clock() - started) * 1000.0))

    if config.dry_run:
        status = "dry_run" if not errors else "error"
    elif errors:
        status = "partial" if produced > 0 else "error"
    elif status != "error":
        status = "ok"

    finished_iso = _dt.datetime.now(_dt.UTC).isoformat()
    audit: dict[str, Any] = {
        "event": "replay_audit",
        "status": status,
        "mode": "dry_run" if config.dry_run else "apply",
        "dry_run": bool(config.dry_run),
        "topic": config.topic,
        "target_topic": target,
        "group": config.group,
        "from_ts": config.from_ms,
        "to_ts": config.to_ms,
        "rate": config.rate,
        "limit": config.limit,
        "brokers": None if config.dry_run else config.brokers,
        "scanned": scanned,
        "matched": matched,
        "filtered_out": filtered_out,
        "produced": produced,
        "would_produce": matched if config.dry_run else 0,
        "errors": errors,
        "error_count": len(errors),
        "started_at": started_iso,
        "finished_at": finished_iso,
        "elapsed_ms": elapsed_ms,
    }
    if config.dry_run:
        audit["note"] = "dry-run safety mode: no Kafka connection and no production"
    return audit


def build_parser() -> argparse.ArgumentParser:
    ap = argparse.ArgumentParser(
        description="Controlled Kafka tick replay (defaults to --dry-run; enforces replay- group prefix)."
    )
    ap.add_argument("--topic", default=DEFAULT_TOPIC, help="Source topic (default: tick_raw)")
    ap.add_argument("--target-topic", default=None, help="Target topic (default: same as --topic)")
    ap.add_argument("--from-ts", default=None, help="Start event time (epoch ms/s or ISO-8601)")
    ap.add_argument("--to-ts", default=None, help="End event time (epoch ms/s or ISO-8601)")
    ap.add_argument(
        "--group",
        type=_group_arg,
        default=ensure_replay_group(None, DEFAULT_TOPIC),
        help="Consumer group (forced replay- prefix)",
    )
    ap.add_argument("--rate", type=float, default=None, help="Rate limit in msg/s")
    ap.add_argument("--limit", type=int, default=1000, help="Maximum messages to replay")
    ap.add_argument("--idle-timeout", type=float, default=DEFAULT_IDLE_TIMEOUT_S, help="Stop after idle seconds")
    ap.add_argument("--brokers", default=DEFAULT_BROKERS, help="Kafka bootstrap servers")
    ap.add_argument(
        "--allow-same-topic",
        action="store_true",
        help="Explicitly allow live replay when target_topic equals topic",
    )
    mode = ap.add_mutually_exclusive_group()
    mode.add_argument("--dry-run", dest="dry_run", action="store_true", help="Plan only (default)")
    mode.add_argument("--apply", dest="dry_run", action="store_false", help="Execute live replay")
    ap.set_defaults(dry_run=True)
    return ap


def main(argv: list[str] | None = None) -> int:
    args = build_parser().parse_args(argv)
    try:
        from_ms = parse_timestamp_ms(args.from_ts)
        to_ms = parse_timestamp_ms(args.to_ts, end_of_day=True)
        cfg = ReplayConfig(
            topic=args.topic,
            target_topic=args.target_topic,
            from_ms=from_ms,
            to_ms=to_ms,
            group=ensure_replay_group(args.group, args.topic),
            rate=args.rate,
            limit=args.limit,
            dry_run=bool(args.dry_run),
            allow_same_topic=bool(args.allow_same_topic),
            brokers=args.brokers,
            idle_timeout_s=args.idle_timeout,
        )
        cfg.validate()
    except ValueError as exc:
        print(json.dumps({"event": "replay_audit", "status": "error", "errors": [str(exc)]}, ensure_ascii=False))
        return 2

    audit = execute_replay(cfg)
    print(json.dumps(audit, ensure_ascii=False, sort_keys=True))
    return 0 if audit["status"] in ("ok", "dry_run") else 1


if __name__ == "__main__":
    raise SystemExit(main())
