"""Automated regression tests for scripts/backup/backup.sh and scripts/restore/restore.sh."""
from __future__ import annotations

import json
import os
import stat
import subprocess
import threading
import urllib.parse
from collections.abc import Iterator
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parents[2]
BACKUP_SH = ROOT / "scripts" / "backup" / "backup.sh"
RESTORE_SH = ROOT / "scripts" / "restore" / "restore.sh"

V3_CH_TABLES = [
    "tick_local",
    "kline_local",
    "stock_daily",
    "stock_snapshot_latest",
    "stock_daily_indicator",
]


def _write_exec(path: Path, body: str) -> None:
    path.write_text(body, encoding="utf-8")
    path.chmod(path.stat().st_mode | stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH)


def _install_cli_stubs(bin_dir: Path, log_path: Path) -> None:
    """Install temporary PATH stubs for pg_dump, pg_restore, psql, clickhouse-client, and aws."""
    bin_dir.mkdir(parents=True, exist_ok=True)
    header = (
        "#!/usr/bin/env python3\n"
        "import json, pathlib, sys\n"
        f"LOG = pathlib.Path({str(log_path)!r})\n"
        "def record(tool, args):\n"
        "    with LOG.open('a', encoding='utf-8') as f:\n"
        "        f.write(json.dumps({'tool': tool, 'args': args}) + '\\n')\n"
    )
    _write_exec(
        bin_dir / "pg_dump",
        header
        + (
            "args = sys.argv[1:]\n"
            "record('pg_dump', args)\n"
            "if '-f' in args:\n"
            "    out = pathlib.Path(args[args.index('-f') + 1])\n"
            "    out.write_bytes(b'PGDMP-MOCK')\n"
        ),
    )
    _write_exec(
        bin_dir / "pg_restore",
        header + "record('pg_restore', sys.argv[1:])\n",
    )
    _write_exec(
        bin_dir / "psql",
        header + "record('psql', sys.argv[1:])\n",
    )
    _write_exec(
        bin_dir / "clickhouse-client",
        header + "record('clickhouse-client', sys.argv[1:])\n",
    )
    _write_exec(
        bin_dir / "aws",
        header + "record('aws', sys.argv[1:])\n",
    )


def _read_calls(log_path: Path) -> list[dict[str, Any]]:
    if not log_path.exists():
        return []
    return [json.loads(line) for line in log_path.read_text(encoding="utf-8").splitlines() if line.strip()]


@contextmanager
def _mock_ck_server(*, fail_table: str | None = None) -> Iterator[tuple[str, list[dict[str, str]]]]:
    requests: list[dict[str, str]] = []

    class Handler(BaseHTTPRequestHandler):
        def do_POST(self) -> None:
            length = int(self.headers.get("Content-Length", "0"))
            raw = self.rfile.read(length).decode("utf-8", errors="replace")
            parsed = urllib.parse.parse_qs(raw)
            query = parsed["query"][0] if "query" in parsed else raw
            requests.append(
                {
                    "path": self.path,
                    "auth": self.headers.get("Authorization", ""),
                    "query": query,
                }
            )
            if fail_table and fail_table in query:
                self.send_response(500)
                self.end_headers()
                self.wfile.write(f"freeze failed for {fail_table}".encode())
                return
            self.send_response(200)
            self.end_headers()
            self.wfile.write(b"ok\n")

        def log_message(self, format: str, *args: Any) -> None:  # noqa: A002
            return

    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    port = server.server_address[1]
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        yield f"http://127.0.0.1:{port}", requests
    finally:
        server.shutdown()
        server.server_close()
        thread.join(timeout=2)


def _base_env(bin_dir: Path, backup_root: Path, ck_url: str, **extra: str) -> dict[str, str]:
    env = os.environ.copy()
    env.update(
        {
            "PATH": f"{bin_dir}:{env.get('PATH', '')}",
            "BACKUP_ROOT": str(backup_root),
            "STAMP": "20261229_120000",
            "PGHOST": "127.0.0.1",
            "PGPORT": "23001",
            "PGUSER": "hqpush",
            "PGPASSWORD": "test-pg-password",
            "PGDATABASE": "hqpush",
            "CH_URL": ck_url,
            "CH_USER": "hqpush",
            "CH_PASSWORD": "test-ck-password",
            "NO_PROXY": "127.0.0.1,localhost",
            "no_proxy": "127.0.0.1,localhost",
        }
    )
    env.update(extra)
    return env


def test_backup_full_freezes_v3_tables_quoted_manifest_and_aws_upload(tmp_path: Path):
    bin_dir = tmp_path / "bin"
    log_path = tmp_path / "cli.log"
    backup_root = tmp_path / "backups"
    _install_cli_stubs(bin_dir, log_path)

    with _mock_ck_server() as (ck_url, requests):
        res = subprocess.run(
            ["bash", str(BACKUP_SH)],
            env=_base_env(bin_dir, backup_root, ck_url, S3_BUCKET="hq-test-bucket"),
            capture_output=True,
            text=True,
        )
    assert res.returncode == 0, res.stderr

    out_dir = backup_root / "20261229_120000"
    assert (out_dir / "_SUCCESS").is_file()
    manifest = json.loads((out_dir / "manifest.json").read_text(encoding="utf-8"))
    assert manifest["stamp"] == "20261229_120000"
    assert manifest["mode"] == "full"
    assert manifest["pg_skipped"] is False
    assert manifest["ck_skipped"] is False
    assert manifest["s3_uri"] == "s3://hq-test-bucket/backups/20261229_120000"
    file_paths = {item["path"] for item in manifest["files"]}
    assert "pg_hqpush.dump" in file_paths
    assert "clickhouse-freeze.txt" in file_paths

    queries = [r["query"] for r in requests]
    assert queries == [f"ALTER TABLE {t} FREEZE WITH NAME 'bk_20261229_120000'" for t in V3_CH_TABLES]

    calls = _read_calls(log_path)
    pg_calls = [c for c in calls if c["tool"] == "pg_dump"]
    aws_calls = [c for c in calls if c["tool"] == "aws"]
    assert len(pg_calls) == 1
    assert any(c["args"][:3] == ["s3", "cp", "--recursive"] for c in aws_calls)


def test_backup_preserves_env_skip_ck_and_valid_manifest(tmp_path: Path):
    bin_dir = tmp_path / "bin"
    log_path = tmp_path / "cli.log"
    backup_root = tmp_path / "backups"
    _install_cli_stubs(bin_dir, log_path)

    with _mock_ck_server() as (ck_url, requests):
        res = subprocess.run(
            ["bash", str(BACKUP_SH), "--no-upload"],
            env=_base_env(bin_dir, backup_root, ck_url, SKIP_CK="1"),
            capture_output=True,
            text=True,
        )
    assert res.returncode == 0, res.stderr
    assert requests == []

    out_dir = backup_root / "20261229_120000"
    assert (out_dir / "_SUCCESS").is_file()
    assert not (out_dir / "clickhouse-freeze.txt").exists()
    manifest = json.loads((out_dir / "manifest.json").read_text(encoding="utf-8"))
    assert manifest["ck_skipped"] is True
    assert manifest["pg_skipped"] is False


def test_backup_hard_fails_without_success_on_ck_error(tmp_path: Path):
    bin_dir = tmp_path / "bin"
    log_path = tmp_path / "cli.log"
    backup_root = tmp_path / "backups"
    _install_cli_stubs(bin_dir, log_path)

    with _mock_ck_server(fail_table="stock_daily_indicator") as (ck_url, requests):
        res = subprocess.run(
            ["bash", str(BACKUP_SH), "--no-upload"],
            env=_base_env(bin_dir, backup_root, ck_url),
            capture_output=True,
            text=True,
        )
    assert res.returncode != 0
    assert any("stock_daily_indicator" in r["query"] for r in requests)
    out_dir = backup_root / "20261229_120000"
    assert not (out_dir / "_SUCCESS").exists()


def test_restore_pg_uses_exit_on_error_without_on_error_stop(tmp_path: Path):
    bin_dir = tmp_path / "bin"
    log_path = tmp_path / "cli.log"
    backup_root = tmp_path / "backups"
    _install_cli_stubs(bin_dir, log_path)

    with _mock_ck_server() as (ck_url, _requests):
        bk = subprocess.run(
            ["bash", str(BACKUP_SH), "--no-upload"],
            env=_base_env(bin_dir, backup_root, ck_url, SKIP_CK="1"),
            capture_output=True,
            text=True,
        )
        assert bk.returncode == 0, bk.stderr

        out_dir = backup_root / "20261229_120000"
        verify = subprocess.run(
            ["bash", str(RESTORE_SH), "verify", str(out_dir)],
            env=_base_env(bin_dir, backup_root, ck_url),
            capture_output=True,
            text=True,
        )
        assert verify.returncode == 0, verify.stderr

        res = subprocess.run(
            ["bash", str(RESTORE_SH), "pg", str(out_dir), "--clean", "--single-transaction"],
            env=_base_env(bin_dir, backup_root, ck_url),
            capture_output=True,
            text=True,
        )
    assert res.returncode == 0, res.stderr

    pg_restore_calls = [c for c in _read_calls(log_path) if c["tool"] == "pg_restore"]
    assert len(pg_restore_calls) == 1
    args = pg_restore_calls[0]["args"]
    assert "-v" in args
    assert "--exit-on-error" in args
    assert not any("ON_ERROR_STOP" in a for a in args)


def test_restore_ck_rejects_backup_name_injection(tmp_path: Path):
    bin_dir = tmp_path / "bin"
    log_path = tmp_path / "cli.log"
    backup_root = tmp_path / "backups"
    _install_cli_stubs(bin_dir, log_path)

    bad_names = [
        "bk_1'; DROP TABLE tick_local; --",
        "../escape",
        "bk name",
        "bk$(id)",
    ]
    with _mock_ck_server() as (ck_url, requests):
        for name in bad_names:
            res = subprocess.run(
                ["bash", str(RESTORE_SH), "ck", name],
                env=_base_env(bin_dir, backup_root, ck_url),
                capture_output=True,
                text=True,
            )
            assert res.returncode == 2, f"expected exit 2 for {name!r}, got {res.returncode}"
            assert "invalid backup name" in res.stderr
        assert requests == []
