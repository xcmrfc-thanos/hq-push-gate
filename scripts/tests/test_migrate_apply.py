"""Automated regression tests for scripts/migrate/apply.sh via mock psql and ClickHouse HTTP."""
from __future__ import annotations

import base64
import hashlib
import json
import os
import re
import stat
import subprocess
import sys
import threading
from collections.abc import Iterator
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parents[2]
APPLY_SH = ROOT / "scripts" / "migrate" / "apply.sh"
PG_MIG_NAME = "V1__init.sql"
CK_MIG_NAME = "V1__init.sql"
PG_MIG_SHA = hashlib.sha256((ROOT / "migrations" / "postgres" / PG_MIG_NAME).read_bytes()).hexdigest()
CK_MIG_SHA = hashlib.sha256((ROOT / "migrations" / "clickhouse" / CK_MIG_NAME).read_bytes()).hexdigest()


def _write_exec(path: Path, body: str) -> None:
    path.write_text(body, encoding="utf-8")
    path.chmod(path.stat().st_mode | stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH)


def _install_psql_stub(bin_dir: Path, state_path: Path, argv_log: Path) -> None:
    """Install a stateful Python psql stub implementing the subset used by lib/pg.sh."""
    bin_dir.mkdir(parents=True, exist_ok=True)
    script = f"""#!/usr/bin/env python3
import json, pathlib, sys

STATE = pathlib.Path({str(state_path)!r})
ARGV_LOG = pathlib.Path({str(argv_log)!r})
args = sys.argv[1:]
with ARGV_LOG.open('a', encoding='utf-8') as f:
    f.write(json.dumps({{'tool': 'psql', 'args': args}}) + '\\n')

def load_state():
    if STATE.exists():
        return json.loads(STATE.read_text(encoding='utf-8'))
    return {{}}

def save_state(st):
    STATE.write_text(json.dumps(st), encoding='utf-8')

vars_map = {{}}
cmd = None
i = 0
while i < len(args):
    if args[i] == '-v' and i + 1 < len(args):
        k, _, v = args[i + 1].partition('=')
        vars_map[k] = v
        i += 2
    elif args[i] == '-c' and i + 1 < len(args):
        cmd = args[i + 1]
        i += 2
    else:
        i += 1

state = load_state()
if cmd is not None:
    if 'CREATE TABLE IF NOT EXISTS schema_migrations' in cmd:
        sys.exit(0)
    if 'SELECT version' in cmd and 'schema_migrations' in cmd:
        for ver in sorted(state):
            print(f"{{ver}}\\t{{state[ver]}}")
        sys.exit(0)
    if 'INSERT INTO schema_migrations' in cmd:
        import re
        m = re.search(r"VALUES\\('([^']+)',\\s*'([^']+)'\\)", cmd)
        if m:
            state.setdefault(m.group(1), m.group(2))
            save_state(state)
        sys.exit(0)
    sys.exit(0)

stdin_sql = sys.stdin.read()
if '__MIGRATE_APPLIED__' in stdin_sql:
    ver = vars_map['ver']
    checksum = vars_map['sum']
    if ver in state:
        print('__MIGRATE_SKIPPED__')
    else:
        state[ver] = checksum
        save_state(state)
        print('__MIGRATE_APPLIED__')
    sys.exit(0)
"""
    _write_exec(bin_dir / "psql", script)


def _install_python_argv_spy(bin_dir: Path, argv_log: Path) -> None:
    """Wrap python3 in PATH to record CLI argv passed to ck_exec.py."""
    bin_dir.mkdir(parents=True, exist_ok=True)
    real_py = sys.executable
    recorder = bin_dir / "_record_argv.py"
    _write_exec(
        recorder,
        (
            f"#!{real_py}\n"
            "import json, pathlib, sys\n"
            f"log = pathlib.Path({str(argv_log)!r})\n"
            "with log.open('a', encoding='utf-8') as f:\n"
            "    f.write(json.dumps({'tool': 'ck_exec', 'args': sys.argv[1:]}) + '\\n')\n"
        ),
    )
    script = (
        "#!/usr/bin/env bash\n"
        'if [[ "$*" == *"ck_exec.py"* ]]; then\n'
        f'  "{real_py}" "{recorder}" "$@"\n'
        "fi\n"
        f'exec "{real_py}" "$@"\n'
    )
    _write_exec(bin_dir / "python3", script)


@contextmanager
def _mock_ck_migrate_server() -> Iterator[tuple[str, dict[str, str], list[dict[str, str]]]]:
    migrations: dict[str, str] = {}
    requests: list[dict[str, str]] = []

    class Handler(BaseHTTPRequestHandler):
        def do_POST(self) -> None:
            length = int(self.headers.get("Content-Length", "0"))
            sql = self.rfile.read(length).decode("utf-8", errors="replace").strip()
            requests.append(
                {
                    "auth": self.headers.get("Authorization", ""),
                    "sql": sql,
                }
            )
            self.send_response(200)
            self.end_headers()
            if sql.startswith("CREATE TABLE IF NOT EXISTS schema_migrations_ck"):
                return
            if "SELECT version, checksum FROM schema_migrations_ck" in sql:
                lines = [f"{v}\t{migrations[v]}" for v in sorted(migrations)]
                if lines:
                    self.wfile.write(("\n".join(lines) + "\n").encode("utf-8"))
                return
            m_sel = re.search(r"WHERE version='([^']+)'", sql)
            if sql.startswith("SELECT checksum FROM schema_migrations_ck") and m_sel:
                val = migrations.get(m_sel.group(1), "")
                if val:
                    self.wfile.write(f"{val}\n".encode())
                return
            m_ins = re.search(r"VALUES \('([^']+)', '([^']+)'\)", sql)
            if sql.startswith("INSERT INTO schema_migrations_ck") and m_ins:
                migrations[m_ins.group(1)] = m_ins.group(2)
                return

        def log_message(self, format: str, *args: Any) -> None:  # noqa: A002
            return

    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    port = server.server_address[1]
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        yield f"http://127.0.0.1:{port}", migrations, requests
    finally:
        server.shutdown()
        server.server_close()
        thread.join(timeout=2)


def _env(bin_dir: Path, ck_url: str, pg_pass: str, ck_user: str, ck_pass: str) -> dict[str, str]:
    env = os.environ.copy()
    env.update(
        {
            "PATH": f"{bin_dir}:{env.get('PATH', '')}",
            "PGHOST": "127.0.0.1",
            "PGPORT": "23001",
            "PGUSER": "hqpush",
            "PGPASSWORD": pg_pass,
            "PGDATABASE": "hqpush",
            "CH_URL": ck_url,
            "CH_USER": ck_user,
            "CH_PASSWORD": ck_pass,
            "NO_PROXY": "127.0.0.1,localhost",
            "no_proxy": "127.0.0.1,localhost",
        }
    )
    return env


def test_migrate_apply_pg_idempotent_modes_and_no_password_in_argv(tmp_path: Path):
    bin_dir = tmp_path / "bin"
    state_path = tmp_path / "pg_state.json"
    argv_log = tmp_path / "argv.log"
    secret = "super-secret-pg-pass-98765"
    _install_psql_stub(bin_dir, state_path, argv_log)
    env = _env(bin_dir, "http://127.0.0.1:1", secret, "hqpush", "")

    status_before = subprocess.run(
        ["bash", str(APPLY_SH), "--target", "pg", "--status"],
        env=env,
        capture_output=True,
        text=True,
    )
    assert status_before.returncode == 0, status_before.stderr
    assert "PENDING" in status_before.stdout
    assert not state_path.exists()

    dry = subprocess.run(
        ["bash", str(APPLY_SH), "--target", "pg", "--dry-run"],
        env=env,
        capture_output=True,
        text=True,
    )
    assert dry.returncode == 0, dry.stderr
    assert "dry-run apply:" in dry.stdout
    assert not state_path.exists()

    verify_before = subprocess.run(
        ["bash", str(APPLY_SH), "--target", "pg", "--verify"],
        env=env,
        capture_output=True,
        text=True,
    )
    assert verify_before.returncode == 0, verify_before.stderr
    assert "pending=1" in verify_before.stdout

    first = subprocess.run(
        ["bash", str(APPLY_SH), "--target", "pg"],
        env=env,
        capture_output=True,
        text=True,
    )
    assert first.returncode == 0, first.stderr
    assert "apply done: applied=1 skipped=0 pending=0" in first.stdout

    second = subprocess.run(
        ["bash", str(APPLY_SH), "--target", "pg"],
        env=env,
        capture_output=True,
        text=True,
    )
    assert second.returncode == 0, second.stderr
    assert "apply done: applied=0 skipped=1 pending=0" in second.stdout

    status_after = subprocess.run(
        ["bash", str(APPLY_SH), "--target", "pg", "--status"],
        env=env,
        capture_output=True,
        text=True,
    )
    assert status_after.returncode == 0, status_after.stderr
    assert "APPLIED" in status_after.stdout

    verify_after = subprocess.run(
        ["bash", str(APPLY_SH), "--target", "pg", "--verify"],
        env=env,
        capture_output=True,
        text=True,
    )
    assert verify_after.returncode == 0, verify_after.stderr
    assert "skipped=1 pending=0" in verify_after.stdout

    raw_argv = argv_log.read_text(encoding="utf-8")
    assert secret not in raw_argv

    # Checksum drift rejection
    state_path.write_text(json.dumps({PG_MIG_NAME: "0" * 64}), encoding="utf-8")
    drift = subprocess.run(
        ["bash", str(APPLY_SH), "--target", "pg"],
        env=env,
        capture_output=True,
        text=True,
    )
    assert drift.returncode != 0
    assert "CHECKSUM MISMATCH" in drift.stderr
    verify_drift = subprocess.run(
        ["bash", str(APPLY_SH), "--target", "pg", "--verify"],
        env=env,
        capture_output=True,
        text=True,
    )
    assert verify_drift.returncode != 0
    assert "CHECKSUM MISMATCH" in verify_drift.stderr


def test_migrate_apply_ck_idempotent_empty_password_basic_auth_and_drift(tmp_path: Path):
    bin_dir = tmp_path / "bin"
    argv_log = tmp_path / "argv.log"
    _install_python_argv_spy(bin_dir, argv_log)

    with _mock_ck_migrate_server() as (ck_url, migrations, requests):
        env_empty = _env(bin_dir, ck_url, "pg-secret", "hqpush", "")

        status_before = subprocess.run(
            ["bash", str(APPLY_SH), "--target", "ck", "--status"],
            env=env_empty,
            capture_output=True,
            text=True,
        )
        assert status_before.returncode == 0, status_before.stderr
        assert "PENDING" in status_before.stdout
        assert migrations == {}

        dry = subprocess.run(
            ["bash", str(APPLY_SH), "--target", "ck", "--dry-run"],
            env=env_empty,
            capture_output=True,
            text=True,
        )
        assert dry.returncode == 0, dry.stderr
        assert "dry-run apply:" in dry.stdout
        assert migrations == {}

        first = subprocess.run(
            ["bash", str(APPLY_SH), "--target", "ck"],
            env=env_empty,
            capture_output=True,
            text=True,
        )
        assert first.returncode == 0, first.stderr
        assert "apply done: applied=1 skipped=0 pending=0" in first.stdout
        assert migrations[CK_MIG_NAME] == CK_MIG_SHA

        expected_empty_auth = "Basic " + base64.b64encode(b"hqpush:").decode("ascii")
        assert requests
        assert all(r["auth"] == expected_empty_auth for r in requests)

        second = subprocess.run(
            ["bash", str(APPLY_SH), "--target", "ck"],
            env=env_empty,
            capture_output=True,
            text=True,
        )
        assert second.returncode == 0, second.stderr
        assert "apply done: applied=0 skipped=1 pending=0" in second.stdout

        verify_ok = subprocess.run(
            ["bash", str(APPLY_SH), "--target", "ck", "--verify"],
            env=env_empty,
            capture_output=True,
            text=True,
        )
        assert verify_ok.returncode == 0, verify_ok.stderr
        assert "skipped=1 pending=0" in verify_ok.stdout

        # Non-empty password must be sent via Basic Auth header and never in CLI argv.
        ck_secret = "super-secret-ck-pass-54321"
        env_secret = _env(bin_dir, ck_url, "pg-secret", "hqpush", ck_secret)
        before_idx = len(requests)
        with_pwd = subprocess.run(
            ["bash", str(APPLY_SH), "--target", "ck", "--status"],
            env=env_secret,
            capture_output=True,
            text=True,
        )
        assert with_pwd.returncode == 0, with_pwd.stderr
        expected_pwd_auth = "Basic " + base64.b64encode(f"hqpush:{ck_secret}".encode()).decode("ascii")
        assert requests[before_idx:]
        assert all(r["auth"] == expected_pwd_auth for r in requests[before_idx:])
        assert ck_secret not in argv_log.read_text(encoding="utf-8")

        # Checksum drift rejection
        migrations[CK_MIG_NAME] = "f" * 64
        drift = subprocess.run(
            ["bash", str(APPLY_SH), "--target", "ck"],
            env=env_empty,
            capture_output=True,
            text=True,
        )
        assert drift.returncode != 0
        assert "CHECKSUM MISMATCH" in drift.stderr
