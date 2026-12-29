"""Automated regression tests for scripts/migrate/apply.sh via mock psql and ClickHouse HTTP."""
from __future__ import annotations

import base64
import hashlib
import json
import os
import re
import shutil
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
PG_MIG_NAME = "0001_init.sql"
CK_MIG_NAME = "0001_init.sql"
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
if 'INSERT INTO schema_migrations' in stdin_sql and ":'ver'" in stdin_sql and ":'sum'" in stdin_sql:
    state.setdefault(vars_map['ver'], vars_map['sum'])
    save_state(state)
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

        def log_message(self, format: str, *args: Any) -> None:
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


def _run_apply(script: Path, env: dict[str, str], *args: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        ["bash", str(script), *args],
        env=env,
        capture_output=True,
        text=True,
        check=False,
    )


def test_migrate_apply_pg_idempotent_modes_and_no_password_in_argv(tmp_path: Path):
    bin_dir = tmp_path / "bin"
    state_path = tmp_path / "pg_state.json"
    argv_log = tmp_path / "argv.log"
    run_tmp = tmp_path / "run_tmp"
    run_tmp.mkdir()
    secret = "super-secret-pg-pass-98765"
    _install_psql_stub(bin_dir, state_path, argv_log)
    env = _env(bin_dir, "http://127.0.0.1:1", secret, "hqpush", "")
    env["TMPDIR"] = str(run_tmp)

    status_before = _run_apply(APPLY_SH, env, "--target", "pg", "--status")
    assert status_before.returncode == 0, status_before.stderr
    assert "PENDING" in status_before.stdout
    assert not state_path.exists()

    dry = _run_apply(APPLY_SH, env, "--target", "pg", "--dry-run")
    assert dry.returncode == 0, dry.stderr
    assert "dry-run apply:" in dry.stdout
    assert not state_path.exists()

    verify_before = _run_apply(APPLY_SH, env, "--target", "pg", "--verify")
    assert verify_before.returncode == 0, verify_before.stderr
    assert "pending=1" in verify_before.stdout

    first = _run_apply(APPLY_SH, env, "--target", "pg")
    assert first.returncode == 0, first.stderr
    assert "apply done: applied=1 skipped=0 pending=0" in first.stdout

    second = _run_apply(APPLY_SH, env, "--target", "pg")
    assert second.returncode == 0, second.stderr
    assert "apply done: applied=0 skipped=1 pending=0" in second.stdout

    status_after = _run_apply(APPLY_SH, env, "--target", "pg", "--status")
    assert status_after.returncode == 0, status_after.stderr
    assert "APPLIED" in status_after.stdout

    verify_after = _run_apply(APPLY_SH, env, "--target", "pg", "--verify")
    assert verify_after.returncode == 0, verify_after.stderr
    assert "skipped=1 pending=0" in verify_after.stdout

    raw_argv = argv_log.read_text(encoding="utf-8")
    assert secret not in raw_argv

    # Checksum drift rejection & tmpdir cleanup on failure
    state_path.write_text(json.dumps({PG_MIG_NAME: "0" * 64}), encoding="utf-8")
    drift = _run_apply(APPLY_SH, env, "--target", "pg")
    assert drift.returncode != 0
    assert "CHECKSUM MISMATCH" in drift.stderr
    assert list(run_tmp.iterdir()) == []

    verify_drift = _run_apply(APPLY_SH, env, "--target", "pg", "--verify")
    assert verify_drift.returncode != 0
    assert "CHECKSUM MISMATCH" in verify_drift.stderr
    assert list(run_tmp.iterdir()) == []


def test_migrate_apply_ck_idempotent_empty_password_basic_auth_and_drift(tmp_path: Path):
    bin_dir = tmp_path / "bin"
    argv_log = tmp_path / "argv.log"
    run_tmp = tmp_path / "run_tmp"
    run_tmp.mkdir()
    _install_python_argv_spy(bin_dir, argv_log)

    with _mock_ck_migrate_server() as (ck_url, migrations, requests):
        env_empty = _env(bin_dir, ck_url, "pg-secret", "hqpush", "")
        env_empty["TMPDIR"] = str(run_tmp)

        status_before = _run_apply(APPLY_SH, env_empty, "--target", "ck", "--status")
        assert status_before.returncode == 0, status_before.stderr
        assert "PENDING" in status_before.stdout
        assert migrations == {}

        dry = _run_apply(APPLY_SH, env_empty, "--target", "ck", "--dry-run")
        assert dry.returncode == 0, dry.stderr
        assert "dry-run apply:" in dry.stdout
        assert migrations == {}

        first = _run_apply(APPLY_SH, env_empty, "--target", "ck")
        assert first.returncode == 0, first.stderr
        assert "apply done: applied=1 skipped=0 pending=0" in first.stdout
        assert migrations[CK_MIG_NAME] == CK_MIG_SHA

        expected_empty_auth = "Basic " + base64.b64encode(b"hqpush:").decode("ascii")
        assert requests
        assert all(r["auth"] == expected_empty_auth for r in requests)

        second = _run_apply(APPLY_SH, env_empty, "--target", "ck")
        assert second.returncode == 0, second.stderr
        assert "apply done: applied=0 skipped=1 pending=0" in second.stdout

        verify_ok = _run_apply(APPLY_SH, env_empty, "--target", "ck", "--verify")
        assert verify_ok.returncode == 0, verify_ok.stderr
        assert "skipped=1 pending=0" in verify_ok.stdout

        # Non-empty password must be sent via Basic Auth header and never in CLI argv.
        ck_secret = "super-secret-ck-pass-54321"
        env_secret = _env(bin_dir, ck_url, "pg-secret", "hqpush", ck_secret)
        env_secret["TMPDIR"] = str(run_tmp)
        before_idx = len(requests)
        with_pwd = _run_apply(APPLY_SH, env_secret, "--target", "ck", "--status")
        assert with_pwd.returncode == 0, with_pwd.stderr
        expected_pwd_auth = "Basic " + base64.b64encode(f"hqpush:{ck_secret}".encode()).decode("ascii")
        assert requests[before_idx:]
        assert all(r["auth"] == expected_pwd_auth for r in requests[before_idx:])
        assert ck_secret not in argv_log.read_text(encoding="utf-8")

        # Checksum drift rejection & tmpdir cleanup
        migrations[CK_MIG_NAME] = "f" * 64
        drift = _run_apply(APPLY_SH, env_empty, "--target", "ck")
        assert drift.returncode != 0
        assert "CHECKSUM MISMATCH" in drift.stderr
        assert list(run_tmp.iterdir()) == []


def test_migrate_octal_version_sorting_0008_0009_0010(tmp_path: Path):
    """Regression test: 0008_foo.sql, 0009_bar.sql, 0010_baz.sql sort cleanly without Bash octal errors."""
    sandbox = tmp_path / "repo"
    shutil.copytree(ROOT / "scripts" / "migrate", sandbox / "scripts" / "migrate")
    pg_dir = sandbox / "migrations" / "postgres"
    pg_dir.mkdir(parents=True)

    names = [
        "0001_init.sql",
        "0002_step.sql",
        "0003_step.sql",
        "0004_step.sql",
        "0005_step.sql",
        "0006_step.sql",
        "0007_step.sql",
        "0008_foo.sql",
        "0009_bar.sql",
        "0010_baz.sql",
    ]
    for name in names:
        (pg_dir / name).write_text(f"-- {name}\nSELECT 1;\n", encoding="utf-8")

    bin_dir = tmp_path / "bin"
    state_path = tmp_path / "pg_state.json"
    argv_log = tmp_path / "argv.log"
    _install_psql_stub(bin_dir, state_path, argv_log)
    env = _env(bin_dir, "http://127.0.0.1:1", "pg-secret", "hqpush", "")
    sandbox_apply = sandbox / "scripts" / "migrate" / "apply.sh"

    dry = _run_apply(sandbox_apply, env, "--target", "pg", "--dry-run")
    assert dry.returncode == 0, dry.stderr
    assert "octal" not in dry.stderr.lower()
    dry_names = re.findall(r"dry-run apply: ([0-9]{4}_[a-z0-9_]+\.sql)", dry.stdout)
    assert dry_names == names
    assert dry_names[-3:] == ["0008_foo.sql", "0009_bar.sql", "0010_baz.sql"]

    # Baseline up to 0008 (using leading-zero --base 0008 to also guard base-10 parsing),
    # then verify 0009_bar.sql and 0010_baz.sql apply cleanly in order.
    applied = _run_apply(sandbox_apply, env, "--target", "pg", "--base", "0008")
    assert applied.returncode == 0, applied.stderr
    assert "apply done: applied=2 skipped=8 pending=0" in applied.stdout
    state = json.loads(state_path.read_text(encoding="utf-8"))
    assert sorted(state) == names

    # Non-contiguous gap (remove 0009_bar.sql) must be rejected.
    (pg_dir / "0009_bar.sql").unlink()
    gap = _run_apply(sandbox_apply, env, "--target", "pg", "--dry-run")
    assert gap.returncode != 0
    assert "non-contiguous" in gap.stderr
