#!/usr/bin/env python3
"""受控 Kafka 行情回放脚本（ADR-047 待办 #1）。

安全约束：
- 默认 ``--dry-run`` 安全模式：只输出回放计划与审计摘要，不连接 Kafka、不生产消息；
- 需要真实回放时显式传 ``--apply``（或 ``--no-dry-run``）；
- 消费组强制以 ``replay-`` 开头，避免与实时链路消费组混用/提交生产 offset；
- 支持时间窗、限速、条数上限与结构化 JSON 审计摘要。

用法：
  python3 scripts/ops/replay_kafka_ticks.py --dry-run
  python3 scripts/ops/replay_kafka_ticks.py --apply --topic tick_raw \
      --from-ts 1767225600000 --to-ts 1767312000000 --group audit --limit 1000 --rate 200
"""
from __future__ import annotations

import argparse
import dataclasses
import datetime as _dt
import json
import os
import sys
import time
from typing import Any, Callable, Iterable, Iterator

DEFAULT_TOPIC = "tick_raw"
DEFAULT_BROKERS = os.environ.get("KAFKA_BROKERS", "127.0.0.1:23003")
GROUP_PREFIX = "replay-"


def ensure_replay_group(group: str | None, topic: str = DEFAULT_TOPIC) -> str:
    """强制隔离消费组前缀：任何消费组最终都必须以 ``replay-`` 开头。"""
    raw = (group or "").strip()
    if not raw:
        raw = (topic or DEFAULT_TOPIC).strip() or DEFAULT_TOPIC
    if not raw.startswith(GROUP_PREFIX):
        raw = GROUP_PREFIX + raw
    if raw == GROUP_PREFIX:
        raw += (topic or DEFAULT_TOPIC).strip() or DEFAULT_TOPIC
    return raw


def _group_arg(value: str) -> str:
    return ensure_replay_group(value)


def parse_timestamp_ms(value: Any, *, end_of_day: bool = False) -> int | None:
    """解析毫秒/秒时间戳或 ISO-8601 时间，统一返回毫秒；空值返回 None。"""
    if value is None:
        return None
    if isinstance(value, bool):
        raise ValueError("invalid timestamp: bool")
    if isinstance(value, (int, float)):
        num = float(value)
        if num < 0:
            raise ValueError(f"timestamp must be non-negative: {value}")
        # 10_000_000_000 秒约为公元 2286 年，10^10 以下按秒处理，否则按毫秒
        if abs(num) < 1e10:
            return int(round(num * 1000.0))
        return int(round(num))
    text = str(value).strip()
    if not text:
        return None
    try:
        num = float(text)
    except ValueError:
        num = None
    if num is not None:
        return parse_timestamp_ms(num)
    iso = text
    if iso.endswith("Z") or iso.endswith("z"):
        iso = iso[:-1] + "+00:00"
    try:
        if len(iso) == 10:
            day = _dt.date.fromisoformat(iso)
            hour, minute, second, micro = (23, 59, 59, 999999) if end_of_day else (0, 0, 0, 0)
            dt = _dt.datetime(day.year, day.month, day.day, hour, minute, second, micro)
        else:
            dt = _dt.datetime.fromisoformat(iso)
        if dt.tzinfo is None:
            return int(round(dt.timestamp() * 1000.0))
        return int(round(dt.timestamp() * 1000.0))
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
    """简单令牌间隔限速器（默认按 msg/s 匀速发送）。"""

    def __init__(self, rate: float | None):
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
    brokers: str = DEFAULT_BROKERS

    def effective_target(self) -> str:
        return (self.target_topic or self.topic).strip() or self.topic

    def validate(self) -> None:
        if not self.topic or not self.topic.strip():
            raise ValueError("topic must not be empty")
        if self.limit is not None and self.limit < 0:
            raise ValueError("limit must be >= 0")
        if self.rate is not None and self.rate <= 0:
            raise ValueError("rate must be > 0")
        if self.from_ms is not None and self.to_ms is not None and self.from_ms > self.to_ms:
            raise ValueError("from-ts must be <= to-ts")
        self.group = ensure_replay_group(self.group, self.topic)
        if not self.group.startswith(GROUP_PREFIX):
            raise ValueError(f"group must start with {GROUP_PREFIX}")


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


def consume_kafka_messages(config: ReplayConfig) -> Iterator[ReplayMessage]:
    """通过 confluent-kafka 消费源 topic（仅真实回放路径触发）。"""
    try:
        from confluent_kafka import Consumer, KafkaError  # type: ignore
    except Exception as exc:  # noqa: BLE001
        raise RuntimeError(
            "confluent-kafka is required for live replay; use --dry-run for safe audit"
        ) from exc

    consumer = Consumer(
        {
            "bootstrap.servers": config.brokers,
            "group.id": config.group,
            "enable.auto.commit": False,
            "auto.offset.reset": "earliest",
        }
    )
    consumer.subscribe([config.topic])
    try:
        while True:
            raw = consumer.poll(1.0)
            if raw is None:
                continue
            err = raw.error()
            if err is not None:
                if getattr(err, "code", lambda: None)() == KafkaError._PARTITION_EOF:
                    continue
                raise RuntimeError(f"kafka consume error: {err}")
            ts_type, ts_ms = raw.timestamp()
            # confluent_kafka.TIMESTAMP_NOT_AVAILABLE == 0
            if ts_type == 0:
                ts_ms = None
            yield ReplayMessage(
                key=raw.key(),
                value=raw.value(),
                timestamp_ms=int(ts_ms) if ts_ms is not None else None,
                headers=raw.headers(),
                offset=raw.offset(),
                partition=raw.partition(),
            )
    finally:
        consumer.close()


def kafka_producer_sink(brokers: str) -> tuple[Callable[[ReplayMessage, str], None], Callable[[], None]]:
    """创建真实 Kafka 生产者 sink，返回 (produce_fn, flush_fn)。"""
    try:
        from confluent_kafka import Producer  # type: ignore
    except Exception as exc:  # noqa: BLE001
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
    """执行受控回放并返回结构化审计摘要（纯逻辑，可注入消息与 sink 单测）。"""
    config.validate()
    started_iso = _dt.datetime.now(_dt.timezone.utc).isoformat()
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
        # 默认安全模式：离线输出计划，不触碰 Kafka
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

    finished_iso = _dt.datetime.now(_dt.timezone.utc).isoformat()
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
        "duration_ms": elapsed_ms,
    }
    if config.dry_run:
        audit["note"] = "dry-run safety mode: no Kafka connection and no production"
    return audit


def build_parser() -> argparse.ArgumentParser:
    ap = argparse.ArgumentParser(
        description="受控 Kafka 行情回放（默认 dry-run 安全模式，消费组强制 replay- 前缀隔离）"
    )
    ap.add_argument("--topic", default=DEFAULT_TOPIC, help="源 topic（默认 tick_raw）")
    ap.add_argument("--target-topic", default=None, help="目标 topic（默认与 --topic 相同）")
    ap.add_argument("--from-ts", default=None, help="起始事件时间（毫秒/秒时间戳或 ISO-8601）")
    ap.add_argument("--to-ts", default=None, help="结束事件时间（毫秒/秒时间戳或 ISO-8601）")
    ap.add_argument(
        "--group",
        type=_group_arg,
        default=ensure_replay_group(None, DEFAULT_TOPIC),
        help="隔离消费组（自动强制 replay- 前缀，默认 replay-tick_raw）",
    )
    ap.add_argument("--rate", type=float, default=None, help="限速 msg/s（默认不限速）")
    ap.add_argument("--limit", type=int, default=1000, help="最多回放条数（默认 1000）")
    ap.add_argument(
        "--brokers",
        default=DEFAULT_BROKERS,
        help="Kafka bootstrap servers（默认 KAFKA_BROKERS 或 127.0.0.1:23003）",
    )
    mode = ap.add_mutually_exclusive_group()
    mode.add_argument(
        "--dry-run",
        dest="dry_run",
        action="store_true",
        help="安全模式：仅输出审计计划，不连接 Kafka、不生产消息（默认）",
    )
    mode.add_argument(
        "--no-dry-run",
        "--apply",
        dest="dry_run",
        action="store_false",
        help="真实回放：从源 topic 消费并写入目标 topic",
    )
    ap.set_defaults(dry_run=True)
    return ap


def main(argv: list[str] | None = None) -> int:
    ap = build_parser()
    args = ap.parse_args(argv)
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
            brokers=args.brokers,
        )
        cfg.validate()
    except ValueError as exc:
        print(json.dumps({"event": "replay_audit", "status": "error", "errors": [str(exc)]}, ensure_ascii=False))
        return 2

    audit = execute_replay(cfg)
    print(json.dumps(audit, ensure_ascii=False, sort_keys=True))
    return 0 if audit["status"] in ("ok", "dry_run") else 1


if __name__ == "__main__":
    sys.exit(main())
