#!/usr/bin/env python3
"""Idempotently initialize a NEW Compose install; never overwrite config or tokens."""
import argparse
import os
from pathlib import Path
import secrets
import subprocess
import sys

def initialize(root, full=False):
    root = Path(root).resolve()
    if os.geteuid() != 0:
        raise RuntimeError("Run as root: bind mounts require uid/gid 10001")
    state = root / "state"
    if state.is_symlink():
        raise RuntimeError("Refusing symlinked state directory")
    for part in ("home", "cpa-auth", "cpa-logs"):
        directory = state / part
        if directory.is_symlink():
            raise RuntimeError("Refusing symlinked state subdirectory")
        directory.mkdir(parents=True, exist_ok=True)
    home = root / "state/home"
    if home.is_symlink():
        raise RuntimeError("Refusing symlinked account directory")
    os.chown(home, 10001, 10001)
    os.chmod(home, 0o700)
    token = root / "state/bridge-token"
    if token.is_symlink():
        raise RuntimeError("Refusing symlinked token")
    try:
        fd = os.open(token, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o400)
    except FileExistsError:
        if len(token.read_text().strip()) < 32:
            raise RuntimeError("Existing bridge-token is invalid; not replaced")
    else:
        with os.fdopen(fd, "w") as out:
            out.write(secrets.token_hex(32) + "\n")
    os.chown(token, 10001, 10001)
    os.chmod(token, 0o400)
    if full:
        config = root / "config.yaml"
        if not config.exists():
            source = root / "deploy/cpa-compose.example.yaml"
            text = source.read_text().replace("CHANGE_ME_MANAGEMENT_KEY", secrets.token_hex(32)).replace("CHANGE_ME_API_KEY", secrets.token_hex(32))
            fd = os.open(config, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
            with os.fdopen(fd, "w") as out:
                out.write(text)
    network = os.environ.get("ACP_NETWORK", "cpanet")
    result = subprocess.run(["docker", "network", "inspect", network], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    if result.returncode:
        subprocess.run(["docker", "network", "create", network], check=True, stdout=subprocess.DEVNULL)
    print("Initialized. Credentials stay in config.yaml; do not commit or share state/. Existing files retained.")

if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--full", action="store_true", help="initialize new standalone CPA config")
    parser.add_argument("--directory", default=".")
    args = parser.parse_args()
    try:
        initialize(args.directory, args.full)
    except (OSError, RuntimeError, subprocess.CalledProcessError) as exc:
        print(f"Initialization failed: {exc}", file=sys.stderr)
        sys.exit(1)
