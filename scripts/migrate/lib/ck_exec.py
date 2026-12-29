#!/usr/bin/env python3
"""ClickHouse HTTP 执行器：词法级 SQL 拆分 + 环境变量 Basic Auth。

安全与兼容性约定：
- 凭据仅从环境变量 HQ_CH_USER / HQ_CH_PASS 读取，禁止通过命令行参数传入密码；
- 只要 HQ_CH_USER 非空即显式发送 Authorization: Basic 头部（即使密码为空，避免回退至 default 用户）；
- split_sql 正确识别单引号字符串、双引号/反引号标识符、-- 单行注释与 /* */ 嵌套块注释。
"""
from __future__ import annotations

import argparse
import base64
import os
import pathlib
import sys
import urllib.error
import urllib.request


def split_sql(sql: str) -> list[str]:
    """按词法状态将 SQL 文本拆分为多条非空可执行语句。"""
    stmts: list[str] = []
    buf: list[str] = []
    n = len(sql)
    i = 0
    quote: str | None = None
    block_depth = 0
    in_line_comment = False

    def flush() -> None:
        stmt = "".join(buf).strip()
        buf.clear()
        if stmt:
            stmts.append(stmt)

    while i < n:
        ch = sql[i]
        nxt = sql[i + 1] if i + 1 < n else ""

        if in_line_comment:
            if ch == "\n":
                in_line_comment = False
                buf.append(ch)
            i += 1
            continue

        if block_depth > 0:
            if ch == "/" and nxt == "*":
                block_depth += 1
                i += 2
            elif ch == "*" and nxt == "/":
                block_depth -= 1
                i += 2
                if block_depth == 0:
                    buf.append(" ")
            else:
                i += 1
            continue

        if quote is not None:
            buf.append(ch)
            if ch == "\\" and quote != '"':
                if i + 1 < n:
                    buf.append(sql[i + 1])
                    i += 2
                    continue
            elif ch == quote:
                if nxt == quote:
                    buf.append(nxt)
                    i += 2
                    continue
                quote = None
            i += 1
            continue

        if ch == "-" and nxt == "-":
            in_line_comment = True
            i += 2
            continue
        if ch == "/" and nxt == "*":
            block_depth = 1
            i += 2
            continue
        if ch in ("'", '"', "`"):
            quote = ch
            buf.append(ch)
            i += 1
            continue
        if ch == ";":
            flush()
            i += 1
            continue

        buf.append(ch)
        i += 1

    flush()
    return stmts


def build_headers() -> dict[str, str]:
    """构造请求头；HQ_CH_USER 非空时始终发送 Basic Auth（支持空密码）。"""
    headers = {"Content-Type": "text/plain; charset=utf-8"}
    user = os.environ.get("HQ_CH_USER", "")
    pwd = os.environ.get("HQ_CH_PASS", "")
    if user:
        token = base64.b64encode(f"{user}:{pwd}".encode()).decode("ascii")
        headers["Authorization"] = f"Basic {token}"
    return headers


def exec_stmt(url: str, stmt: str, headers: dict[str, str], timeout: int) -> str:
    req = urllib.request.Request(
        f"{url.rstrip('/')}/",
        data=stmt.encode("utf-8"),
        headers=headers,
        method="POST",
    )
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            return resp.read().decode("utf-8", errors="replace")
    except urllib.error.HTTPError as exc:
        body = exc.read().decode("utf-8", errors="replace").strip()
        raise RuntimeError(f"ClickHouse HTTP {exc.code}: {body}") from exc


def main() -> int:
    parser = argparse.ArgumentParser(description="Execute ClickHouse SQL via HTTP")
    parser.add_argument("--url", required=True, help="ClickHouse HTTP base URL")
    parser.add_argument("--timeout", type=int, default=30, help="HTTP timeout seconds")
    src = parser.add_mutually_exclusive_group(required=True)
    src.add_argument("--file", help="SQL file path (split and executed statement by statement)")
    src.add_argument("--sql", help="Single SQL statement")
    src.add_argument("--stdin", action="store_true", help="Read single SQL statement from stdin")
    args = parser.parse_args()

    headers = build_headers()
    try:
        if args.file:
            raw = pathlib.Path(args.file).read_text(encoding="utf-8")
            stmts = split_sql(raw)
            if not stmts:
                raise RuntimeError(f"no executable SQL statements in {args.file}")
            for stmt in stmts:
                exec_stmt(args.url, stmt, headers, args.timeout)
        elif args.sql is not None:
            out = exec_stmt(args.url, args.sql, headers, args.timeout)
            sys.stdout.write(out)
        else:
            stmt = sys.stdin.read().strip()
            if stmt:
                out = exec_stmt(args.url, stmt, headers, args.timeout)
                sys.stdout.write(out)
    except (OSError, RuntimeError, UnicodeError, urllib.error.URLError) as exc:
        print(f"[ck_exec] {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
