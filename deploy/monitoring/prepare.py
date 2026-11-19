"""Create monitor secrets outside the checkout; never display their contents."""
import argparse
import os
from pathlib import Path
import secrets

parser = argparse.ArgumentParser()
parser.add_argument("directory", type=Path)
args = parser.parse_args()
directory = args.directory.resolve()
repository = Path(__file__).resolve().parents[2]
if directory == repository or repository in directory.parents:
    parser.error("Secrets must be stored outside the repository")
directory.mkdir(mode=0o700, parents=True, exist_ok=True)
os.chmod(directory, 0o700)
for name in ("monitor-token", "grafana-password"):
    destination = directory / name
    if not destination.exists():
        with destination.open("x", encoding="utf-8", newline="\n") as stream:
            stream.write(secrets.token_urlsafe(48) + "\n")
        # Parent directory is 0700; read-only bind mounts must be readable by
        # Prometheus UID 65534 and Grafana UID 472 inside their containers.
        os.chmod(destination, 0o444)
env = directory / "monitoring.env"
if not env.exists():
    env.write_text(
        f'MONITOR_TOKEN_FILE="{(directory / "monitor-token").as_posix()}"\n'
        f'GRAFANA_PASSWORD_FILE="{(directory / "grafana-password").as_posix()}"\n'
        'MONITOR_RECIPIENTS=\n', encoding="utf-8")
    os.chmod(env, 0o600)
print(f"Prepared monitoring environment: {env}")
