"""Render Alertmanager direct SMTP config from a protected native SMTP export.

The JSON input contains SMTPServer, SMTPPort, SMTPAccount, SMTPToken, SMTPFrom,
SMTPStartTLSEnabled. This tool sends no mail and never prints configuration.
"""
import argparse
from email.utils import parseaddr
import json
import os
from pathlib import Path

parser = argparse.ArgumentParser()
parser.add_argument("native_settings", type=Path)
parser.add_argument("output", type=Path)
parser.add_argument("--recipients", required=True)
args = parser.parse_args()
output = args.output.resolve()
repository = Path(__file__).resolve().parents[2]
if output == repository or repository in output.parents:
    parser.error("SMTP configuration must be outside the repository")
settings = json.loads(args.native_settings.read_text(encoding="utf-8-sig"))
server = str(settings.get("SMTPServer", "")).strip()
sender = str(settings.get("SMTPFrom", "")).strip()
port = int(settings.get("SMTPPort", 587))
if not server or any(c in server for c in "\r\n/@") or not 1 <= port <= 65535:
    parser.error("Invalid native SMTP host or port")
recipients = [part.strip() for part in args.recipients.split(",")]
for value in [sender, *recipients]:
    if "\r" in value or "\n" in value or parseaddr(value)[1] != value or "@" not in value:
        parser.error("Invalid sender or recipient")
if not recipients or len(recipients) > 10:
    parser.error("One to ten recipients required")
def enabled(name):
    return str(settings.get(name, False)).lower() in ("true", "1")
if enabled("SMTPForceAuthLogin"):
    parser.error("This SMTP account requires LOGIN auth; use the native bridge instead")
if enabled("SMTPSSLEnabled") or port == 465:
    parser.error("Use this SMTP account's STARTTLS port for independent Alertmanager delivery")
if not enabled("SMTPStartTLSEnabled"):
    parser.error("Independent SMTP requires the existing account's STARTTLS endpoint")
config = {
    "global": {
        "resolve_timeout": "5m",
        "smtp_smarthost": f"{server}:{port}",
        "smtp_from": sender,
        "smtp_require_tls": True,
    },
    "route": {"receiver": "existing-smtp", "group_by": ["alertname"],
              "group_wait": "30s", "group_interval": "5m", "repeat_interval": "4h"},
    "receivers": [{"name": "existing-smtp", "email_configs": [{
        "to": ", ".join(recipients), "send_resolved": True,
        "headers": {"Subject": "New API 运行监控：{{ .Status }} {{ .CommonLabels.alertname }}"},
    }]}],
}
if settings.get("SMTPAccount"):
    config["global"]["smtp_auth_username"] = settings["SMTPAccount"]
    config["global"]["smtp_auth_password"] = settings.get("SMTPToken", "")
output.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
with output.open("x", encoding="utf-8") as stream:
    json.dump(config, stream, ensure_ascii=False, indent=2)
    stream.write("\n")
os.chmod(output, 0o444)
print(f"Prepared independent SMTP configuration: {output}")
