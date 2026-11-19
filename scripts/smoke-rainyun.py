#!/usr/bin/env python3
"""Explicitly authorized smoke test of the isolated Rainyun gateway over SSH.

No external dependencies. The only accepted endpoint is the dedicated local
SSH forward at 127.0.0.1:13005. No SMTP operation or real provider is used.
Native setup/login, token management, pricing and accounting APIs remain the
authority; this script never bypasses authentication or writes the database.
"""

import argparse
import copy
import datetime
import json
import os
from pathlib import Path
import secrets
import sys
import time
import urllib.error
import urllib.parse
import urllib.request


BASE_URL = "http://127.0.0.1:13005"
PUBLIC_ORIGIN = "https://api.ydyczzpt.tech"
EXPECTED_VERSION = "v1.0.0-rc.51-lines.4"
MOCK_MODEL = "rainyun-mock-model"
FIXTURE_PREFIX = "Rainyun smoke "
WORKSPACE = Path(__file__).resolve().parent.parent


class SmokeFailure(Exception):
    """A deliberately non-secret diagnostic suitable for the receipt."""


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        raise SmokeFailure("HTTP redirect refused; credentials were not forwarded")


def require(condition, message):
    if not condition:
        raise SmokeFailure(message)


def outside_workspace(path):
    resolved = Path(path).expanduser().resolve()
    require(not resolved.is_relative_to(WORKSPACE), "Credentials and receipts must be outside the source checkout")
    return resolved


def write_private_json(path, value):
    temporary = path.with_name(path.name + "." + secrets.token_hex(6) + ".tmp")
    descriptor = os.open(temporary, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(descriptor, "w", encoding="utf-8") as stream:
        json.dump(value, stream, ensure_ascii=False, indent=2)
        stream.write("\n")
    os.replace(temporary, path)


class Client:
    def __init__(self):
        # Ignore ambient HTTP proxies and never follow a redirect with secrets.
        self.opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())
        self.access_token = ""
        self.user_id = 0

    def request(self, method, path, body=None, auth=True, token=None):
        require(path.startswith("/") and not path.startswith("//"), "Invalid API path")
        # Address the configured public application origin through the fixed SSH
        # transport. Secure-session origin protection remains enabled server-side.
        headers = {"Accept": "application/json", "User-Agent": "newapi-isolated-rainyun-smoke/1",
                   "Host": urllib.parse.urlsplit(PUBLIC_ORIGIN).netloc, "Origin": PUBLIC_ORIGIN}
        if auth:
            require(bool(self.access_token), "Native administrator session is missing")
            headers.update({"Authorization": "Bearer " + self.access_token, "New-Api-User": str(self.user_id)})
        if token is not None:
            require(not auth, "Inference must use its own API token")
            headers["Authorization"] = "Bearer " + token
        encoded = None
        if body is not None:
            encoded = json.dumps(body, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
            headers["Content-Type"] = "application/json"
        request = urllib.request.Request(BASE_URL + path, data=encoded, method=method, headers=headers)
        try:
            response = self.opener.open(request, timeout=40)
        except urllib.error.HTTPError as error:
            response = error
        except (urllib.error.URLError, OSError, TimeoutError):
            raise SmokeFailure(f"Transport failed for {method} {path}; details suppressed") from None
        with response:
            data = response.read((4 << 20) + 1)
            require(len(data) <= 4 << 20, "API response exceeded the smoke-test limit")
            try:
                parsed = json.loads(data)
            except (ValueError, UnicodeError):
                raise SmokeFailure(f"Non-JSON response for {method} {path}; body suppressed") from None
            return response.status, parsed, response.headers

    def api(self, method, path, body=None, auth=True):
        status, parsed, _ = self.request(method, path, body, auth)
        require(status == 200 and isinstance(parsed, dict) and parsed.get("success") is True,
                f"Native API rejected {method} {path} (HTTP {status}); response suppressed")
        return parsed.get("data")

    def publish(self, snapshot, config, note):
        return self.api("PUT", "/api/line-manager/config", {
            "expected_revision": snapshot["revision"], "config": config, "note": note,
        })


class SmokeRun:
    def __init__(self, args, credentials, result_path):
        self.args = args
        self.credentials = credentials
        self.result_path = result_path
        self.client = Client()
        self.tag = "rainyun-smoke-" + secrets.token_hex(6)
        self.receipt = {
            "tag": self.tag, "base_url": BASE_URL, "started_at": datetime.datetime.now(datetime.timezone.utc).isoformat(),
            "status": "running", "checks": [], "fixture_channel_ids": [], "fixture_token_id": None,
            "smtp_touched": False, "external_email_sent": False, "real_provider_called": False,
            "credential_material_saved": False, "cleanup": [],
        }
        self.original = None
        self.current = None
        self.option_original = {}
        self.option_expected = {}
        self.changed_options = []
        self.created_channels = []
        self.token_id = None

    def passed(self, name):
        self.receipt["checks"].append(name)
        write_private_json(self.result_path, self.receipt)
        print("PASS " + name, flush=True)

    def setup_and_login(self):
        status = self.client.api("GET", "/api/status", auth=False)
        require(status.get("version") == EXPECTED_VERSION, "Unexpected gateway version; no setup was attempted")
        self.receipt["version"] = status["version"]
        self.passed("expected " + EXPECTED_VERSION + " gateway at the dedicated endpoint")
        setup = self.client.api("GET", "/api/setup", auth=False)
        if not setup.get("status"):
            require(not setup.get("root_init"), "Partially initialized server has an existing root; refusing to take over setup")
            self.client.api("POST", "/api/setup", {
                "username": self.credentials["username"], "password": self.credentials["password"],
                "confirmPassword": self.credentials["password"], "SelfUseModeEnabled": True, "DemoSiteEnabled": False,
            }, auth=False)
            require(self.client.api("GET", "/api/setup", auth=False).get("status") is True, "Native setup did not finish")
            self.receipt["initialized_new_database"] = True
            self.passed("native setup created the isolated administrator")
        else:
            self.receipt["initialized_new_database"] = False
        anonymous, _, _ = self.client.request("GET", "/api/line-manager/config", auth=False)
        require(anonymous == 401, "Anonymous line-manager access was not rejected with 401")
        self.passed("anonymous management access rejected")
        login = self.client.api("POST", "/api/user/login", {
            "username": self.credentials["username"], "password": self.credentials["password"],
        }, auth=False)
        require(isinstance(login, dict) and login.get("access_token") and login.get("user"),
                "Native login requires additional verification or did not issue a session; no bypass attempted")
        require(login["user"].get("role", 0) >= 100, "A native root account is required for this isolated fixture")
        self.client.access_token = login["access_token"]
        self.client.user_id = login["user"]["id"]
        self.passed("native administrator login")

    def readonly_and_isolation(self):
        state = self.client.api("GET", "/api/line-manager/status")
        require(state.get("ready") and state.get("worker_running"), "Line manager workers are not ready")
        self.original = self.client.api("GET", "/api/line-manager/config")
        self.current = self.original
        channels = self.client.api("GET", "/api/line-manager/channels")
        require(isinstance(channels, list), "Unexpected channel summary shape")
        require(all(c.get("name", "").startswith(FIXTURE_PREFIX) for c in channels),
                "Non-fixture channels exist; refusing to change a possibly shared gateway")
        require(not self.original["config"]["routing"]["lines"], "Existing routing is not an empty isolated fixture")
        require(not self.original["config"]["notifications"]["enabled"], "Notifications must already be disabled; SMTP settings will not be changed")
        user = self.client.api("GET", "/api/user/self")
        require(user.get("group") == "default", "The isolated fixture requires the native default user group")
        require(user.get("quota", 0) >= 10000, "Administrator quota is insufficient; this script never tops up an existing account")
        for path in (
            "/api/channel/?p=1&page_size=1", "/api/token/?p=1&page_size=1", "/api/log/?p=1&page_size=1",
            "/api/line-manager/versions", "/api/line-manager/states", "/api/line-manager/traces?page=1&page_size=1",
            "/api/line-manager/probes/tasks?page=1&page_size=1", "/api/line-manager/probes/batches?page=1&page_size=1",
            "/api/line-manager/probes/budgets?page=1&page_size=1", "/api/line-manager/notifications/status",
            "/api/line-manager/diagnostics/spool/quarantine?page=1&page_size=1", "/api/line-manager/exports?page=1&page_size=1",
        ):
            self.client.api("GET", path)
        diagnostics = self.client.api("GET", "/api/line-manager/diagnostics")
        require(diagnostics.get("database_available") is True, "Diagnostics database is unavailable")
        require(diagnostics.get("spool", {}).get("ready") is True, "Persistent diagnostic spool is not ready")
        self.passed("native and enhanced queries, database, workers and persistent spool")

    def config_round_trip(self):
        self.current = self.client.publish(self.current, self.original["config"], self.tag + " checkpoint")
        checkpoint = self.current["revision"]
        response, _, _ = self.client.request("PUT", "/api/line-manager/config", {
            "expected_revision": self.original["revision"], "config": self.original["config"], "note": self.tag + " stale CAS",
        })
        require(response == 409, "A stale configuration revision was not rejected with 409")
        altered = copy.deepcopy(self.original["config"])
        altered["quality"]["min_output_tokens"] = 1 if altered["quality"]["min_output_tokens"] != 1 else 2
        self.current = self.client.publish(self.current, altered, self.tag + " temporary policy")
        self.current = self.client.api("POST", "/api/line-manager/rollback", {
            "revision": checkpoint, "expected_revision": self.current["revision"], "note": self.tag + " restore checkpoint",
        })
        require(self.current["config"] == self.original["config"], "Historical rollback did not restore the original configuration")
        self.passed("configuration publish, stale-CAS rejection and historical rollback")

    def mock_relay(self):
        options = {item["key"]: item["value"] for item in self.client.api("GET", "/api/option/")}
        require(options.get("LogConsumeEnabled") == "true", "Native consumption logging must already be enabled")
        for key in ("ModelPrice", "billing_setting.billing_mode"):
            require("a" not in json.loads(options.get(key) or "{}"), "Fixture alias a has an existing price override")
        for key in ("ModelRatio", "CompletionRatio", "GroupRatio"):
            require(key in options, "Native pricing option is unavailable: " + key)
            self.option_original[key] = options[key]
            mapping = json.loads(options[key] or "{}")
            mapping["default" if key == "GroupRatio" else "a"] = 1
            self.option_expected[key] = json.dumps(mapping, separators=(",", ":"))
        recovery_path = self.result_path.with_name(self.result_path.stem + "-restore.json")
        write_private_json(recovery_path, {"tag": self.tag, "config": self.original["config"], "pricing_options": self.option_original})
        self.receipt["restore_snapshot_file"] = recovery_path.name
        for key, value in self.option_expected.items():
            # Record intent before transport so an ambiguous HTTP acknowledgement
            # is included in cleanup. No unrelated settings or SMTP are written.
            self.changed_options.append(key)
            self.client.api("PUT", "/api/option/", {"key": key, "value": value})
        for kind in ("bad", "good"):
            response = self.client.api("POST", "/api/channel/", {"mode": "single", "channel": {
                "type": 1, "name": FIXTURE_PREFIX + self.tag + " " + kind,
                "key": "rainyun-mock-fixture-only", "status": 1, "models": MOCK_MODEL,
                "group": "default", "base_url": "http://newapi-mock:8080/" + kind, "weight": 1, "priority": 0,
                "auto_ban": 0,
            }})
            channel_id = response.get("id")
            require(isinstance(channel_id, int) and channel_id > 0, "Native channel creation did not return its ID")
            self.created_channels.append(channel_id)
            self.receipt["fixture_channel_ids"] = self.created_channels.copy()
            write_private_json(self.result_path, self.receipt)
        token_name = FIXTURE_PREFIX + self.tag
        self.client.api("POST", "/api/token/", {
            "name": token_name, "remain_quota": 1000000, "expired_time": int(time.time()) + 3600,
            "unlimited_quota": False, "model_limits_enabled": True, "model_limits": "a", "group": "default",
        })
        tokens = self.client.api("GET", "/api/token/search?" + urllib.parse.urlencode({"keyword": token_name, "p": 1, "page_size": 100}))
        matches = [item for item in tokens["items"] if item["name"] == token_name]
        require(len(matches) == 1, "Fixture token could not be identified uniquely")
        self.token_id = matches[0]["id"]
        self.receipt["fixture_token_id"] = self.token_id
        token_key = self.client.api("POST", f"/api/token/{self.token_id}/key")["key"]
        if not token_key.startswith("sk-"):
            token_key = "sk-" + token_key
        config = copy.deepcopy(self.original["config"])
        config["routing"] = {"lines": [{
            "id": self.tag, "version": 1, "enabled": True,
            "budget": {"candidate": 1, "channel": 1, "line": 2, "total": 2, "timeout_ms": 30000},
            "pools": [{"alias": "a", "mode": "sequential", "channels": [
                {"id": channel_id, "enabled": True, "priority": 1 if index == 0 else 0, "weight": 1,
                 "model_mode": "rotate", "models": [{"name": MOCK_MODEL, "enabled": True}]}
                for index, channel_id in enumerate(self.created_channels)
            ]}],
        }], "bindings": {"global": "", "groups": {}, "tokens": {str(self.token_id): self.tag}}}
        config["quality"].update({"min_output_tokens": 0, "max_output_tokens": 0, "require_text": False})
        config["recovery"]["enabled"] = False
        config["notifications"]["enabled"] = False
        config["policies"]["enabled"] = False
        self.current = self.client.publish(self.current, config, self.tag + " mock-only relay")
        user_before = self.client.api("GET", "/api/user/self")
        token_before = self.client.api("GET", f"/api/token/{self.token_id}")
        status, completion, headers = self.client.request("POST", "/v1/chat/completions", {
            "model": "a", "stream": False, "max_tokens": 8,
            "messages": [{"role": "user", "content": "Synthetic isolated acceptance " + self.tag}],
        }, auth=False, token=token_key)
        token_key = ""
        require(status == 200, "Mock relay did not return 200; response suppressed")
        require(completion.get("choices", [{}])[0].get("message", {}).get("content"), "Mock relay returned no text")
        require(all(completion.get("usage", {}).get(key) == value for key, value in
                    {"prompt_tokens": 2, "completion_tokens": 3, "total_tokens": 5}.items()),
                "Mock relay usage does not match the declared 2/3/5 fixture")
        request_id = headers.get("X-Oneapi-Request-Id")
        require(bool(request_id), "Native request ID response header is missing")
        self.receipt["request_id"] = request_id
        trace_path = "/api/line-manager/traces/" + urllib.parse.quote(request_id, safe="")
        deadline = time.monotonic() + 90
        while True:
            trace = self.client.api("GET", trace_path)
            bills = self.client.api("GET", trace_path + "/billing")
            user_after = self.client.api("GET", "/api/user/self")
            token_after = self.client.api("GET", f"/api/token/{self.token_id}")
            settled = (bills.get("status") == "linked" and len(bills.get("items", [])) == 1 and
                       token_before["remain_quota"] - token_after["remain_quota"] == 5 and
                       user_before["quota"] - user_after["quota"] == 5)
            if trace.get("status") != "running" and settled:
                break
            require(time.monotonic() < deadline, "Native accounting or diagnostic settlement did not converge within 90 seconds")
            time.sleep(1)
        attempts = trace.get("attempts", [])
        require(trace.get("success") is True and trace.get("status") == "success", "Enhanced request did not finish successfully")
        require(trace.get("attempts_count") == 2 and trace.get("failures_count") == 1 and len(attempts) == 2,
                "Expected exactly two attempts and one failure")
        require([item["channel_id"] for item in attempts] == self.created_channels, "Retry did not follow the two configured channels")
        require(attempts[0].get("upstream_status") == 503 and attempts[1].get("upstream_status") == 200,
                "Expected mock upstream statuses 503 then 200")
        require(trace.get("input_tokens") == 2 and trace.get("output_tokens") == 3 and trace.get("usage_source") == "upstream",
                "Enhanced token evidence does not match authoritative mock usage")
        bill = bills["items"][0]
        require(bill.get("model_name") == "a" and bill.get("prompt_tokens") == 2 and bill.get("completion_tokens") == 3 and bill.get("quota") == 5,
                "Native bill does not match one settlement at the entry model price")
        require(token_after["used_quota"] - token_before["used_quota"] == 5, "Token usage differs from the single native bill")
        self.receipt["mock_relay"] = {"observed_attempts": 2, "failed_attempts": 1, "native_bills": 1,
                                      "native_quota": 5, "input_tokens": 2, "output_tokens": 3,
                                      "user_and_token_debit": 5, "synthetic_provider_only": True}
        self.passed("mock 503 to 200 fallback, two attempts, one native bill and matching wallet/token debit")

    def cleanup(self):
        failures = []
        # Disable only the uniquely created fixture token/channels, even if
        # restoring a configuration encounters a concurrent publication.
        for channel_id in self.created_channels:
            try:
                self.client.api("POST", f"/api/channel/{channel_id}/status", {"status": 2})
                channels = self.client.api("GET", "/api/line-manager/channels")
                stored = next((channel for channel in channels if channel["id"] == channel_id), None)
                require(stored is not None and stored.get("status") == 2,
                        "Fixture channel disable did not persist in the authoritative database")
                self.receipt["cleanup"].append(f"fixture channel {channel_id} manually disabled")
            except Exception:
                failures.append(f"fixture channel {channel_id} disable failed")
        if self.token_id:
            try:
                self.client.api("PUT", "/api/token/?status_only=true", {"id": self.token_id, "status": 2})
                stored = self.client.api("GET", f"/api/token/{self.token_id}")
                require(stored.get("status") == 2, "Fixture token disable did not persist")
                self.receipt["cleanup"].append("fixture token disabled")
            except Exception:
                failures.append("fixture token disable failed")
        if self.original and self.current:
            try:
                latest = self.client.api("GET", "/api/line-manager/config")
                if latest["config"] != self.original["config"]:
                    require(latest["revision"] == self.current["revision"], "Concurrent configuration change; not overwritten")
                    self.current = self.client.publish(latest, self.original["config"], self.tag + " final restore")
                restored = self.client.api("GET", "/api/line-manager/config")
                require(restored["config"] == self.original["config"], "Configuration restore differs")
                self.receipt["cleanup"].append("original line configuration restored; audit versions retained")
            except Exception:
                failures.append("configuration restore requires review; concurrent edits were not overwritten")
        if self.changed_options:
            try:
                options = {item["key"]: item["value"] for item in self.client.api("GET", "/api/option/")}
                for key in self.changed_options:
                    if json.loads(options[key]) == json.loads(self.option_original[key]):
                        continue
                    require(json.loads(options[key]) == json.loads(self.option_expected[key]), "Concurrent pricing edit; not overwritten")
                    self.client.api("PUT", "/api/option/", {"key": key, "value": self.option_original[key]})
                verified = {item["key"]: item["value"] for item in self.client.api("GET", "/api/option/")}
                require(all(json.loads(verified[key]) == json.loads(self.option_original[key]) for key in self.changed_options), "Pricing restore differs")
                self.receipt["cleanup"].append("original native price settings restored")
            except Exception:
                failures.append("pricing restore requires review; concurrent edits were not overwritten")
        if failures:
            self.receipt["cleanup_failures"] = failures
            self.receipt["status"] = "failed"
        self.revoke_session()

    def revoke_session(self):
        if self.client.access_token:
            try:
                self.client.api("POST", "/api/user/auth/logout")
                self.receipt["cleanup"].append("native administrator smoke session revoked")
            except Exception:
                self.receipt.setdefault("cleanup_failures", []).append("administrator smoke session revocation failed")
                self.receipt["status"] = "failed"
        self.client.access_token = ""


class RestartVerification(SmokeRun):
    """GET-only persistence checks; native login/logout are the only POSTs.

    This branch deliberately never calls setup, configuration publication,
    relay requests, fixture creation, or SmokeRun.cleanup().
    """

    def __init__(self, args, credentials, result_path):
        super().__init__(args, credentials, result_path)
        baseline_path = outside_workspace(args.verify_receipt)
        require(baseline_path != result_path and baseline_path != outside_workspace(args.credential_file),
                "The prior receipt must be separate from credentials and the new receipt")
        baseline = json.loads(baseline_path.read_text(encoding="utf-8-sig"))
        require(isinstance(baseline, dict) and baseline.get("status") == "passed",
                "Restart verification requires a previously passed fixture receipt")
        require(baseline.get("base_url") == BASE_URL and baseline.get("version") == EXPECTED_VERSION,
                "Prior receipt endpoint or gateway version differs")
        request_id = baseline.get("request_id")
        require(isinstance(request_id, str) and 0 < len(request_id) <= 200,
                "Prior receipt has no valid request ID; mock relay must have been verified")
        expected = {"observed_attempts": 2, "failed_attempts": 1, "native_bills": 1,
                    "native_quota": 5, "input_tokens": 2, "output_tokens": 3}
        require(isinstance(baseline.get("mock_relay"), dict) and
                all(baseline["mock_relay"].get(key) == value for key, value in expected.items()),
                "Prior receipt does not contain a passed two-attempt mock settlement")
        channel_ids = baseline.get("fixture_channel_ids")
        require(isinstance(channel_ids, list) and len(channel_ids) == 2 and
                all(type(value) is int and value > 0 for value in channel_ids) and len(set(channel_ids)) == 2,
                "Prior receipt does not identify two unique fixture channels")
        require(type(baseline.get("fixture_token_id")) is int and baseline["fixture_token_id"] > 0,
                "Prior receipt has no valid fixture token ID")
        restore_name = baseline.get("restore_snapshot_file")
        require(isinstance(restore_name, str) and restore_name.endswith("-restore.json") and
                Path(restore_name).name == restore_name and "/" not in restore_name and "\\" not in restore_name,
                "Prior receipt must identify its adjacent restoration snapshot by filename")
        restore_path = outside_workspace(baseline_path.parent / restore_name)
        require(restore_path != result_path and restore_path != outside_workspace(args.credential_file),
                "Restoration snapshot must be separate from credentials and the new receipt")
        restore = json.loads(restore_path.read_text(encoding="utf-8-sig"))
        require(isinstance(restore, dict) and restore.get("tag") == baseline.get("tag") and
                isinstance(restore.get("config"), dict), "Restoration snapshot does not match the prior fixture receipt")
        self.baseline = baseline
        self.restore = restore
        self.receipt.update({"mode": "read_only_restart_verification", "source_receipt_file": baseline_path.name,
                             "source_tag": baseline["tag"], "request_id": request_id,
                             "fixture_channel_ids": channel_ids, "fixture_token_id": baseline["fixture_token_id"],
                             "fixture_writes_performed": False})

    def verify(self):
        status = self.client.api("GET", "/api/status", auth=False)
        require(status.get("version") == EXPECTED_VERSION, "Restarted gateway version differs from the passed receipt")
        self.receipt["version"] = status["version"]
        login = self.client.api("POST", "/api/user/login", {
            "username": self.credentials["username"], "password": self.credentials["password"],
        }, auth=False)
        require(isinstance(login, dict) and login.get("access_token") and login.get("user"),
                "Native login requires additional verification; no bypass attempted")
        require(login["user"].get("role", 0) >= 100, "Restart verification requires the existing native root account")
        self.client.access_token = login["access_token"]
        self.client.user_id = login["user"]["id"]
        self.passed("restarted gateway version and native administrator login")
        state = self.client.api("GET", "/api/line-manager/status")
        require(state.get("ready") and state.get("worker_running"), "Restarted line manager workers are not ready")
        diagnostics = self.client.api("GET", "/api/line-manager/diagnostics")
        require(diagnostics.get("database_available") is True and diagnostics.get("spool", {}).get("ready") is True,
                "Restarted database or diagnostic spool is not ready")
        config = self.client.api("GET", "/api/line-manager/config")
        require(config["config"] == self.restore["config"], "Restored line configuration did not survive restart")
        options = {item["key"]: item["value"] for item in self.client.api("GET", "/api/option/")}
        require(isinstance(self.restore.get("pricing_options"), dict) and
                all(json.loads(options[key]) == json.loads(value) for key, value in self.restore["pricing_options"].items()),
                "Restored native pricing settings did not survive restart")
        self.passed("database, workers, spool and restored configuration/prices survived restart")
        channels = {item["id"]: item for item in self.client.api("GET", "/api/line-manager/channels")}
        expected_name = FIXTURE_PREFIX + self.baseline["tag"]
        require(all(channel_id in channels and channels[channel_id].get("status") == 2 and
                    channels[channel_id].get("name", "").startswith(expected_name + " ")
                    for channel_id in self.baseline["fixture_channel_ids"]),
                "Fixture channels are missing or no longer manually disabled")
        token = self.client.api("GET", f"/api/token/{self.baseline['fixture_token_id']}")
        require(token.get("status") == 2 and token.get("name") == expected_name,
                "Fixture token is missing or no longer disabled")
        self.passed("fixture channels and token remained disabled after restart")
        trace_path = "/api/line-manager/traces/" + urllib.parse.quote(self.baseline["request_id"], safe="")
        trace = self.client.api("GET", trace_path)
        bills = self.client.api("GET", trace_path + "/billing")
        attempts = trace.get("attempts", [])
        require(trace.get("success") is True and trace.get("status") == "success" and
                trace.get("attempts_count") == 2 and trace.get("failures_count") == 1 and len(attempts) == 2,
                "Prior request's two attempts and one failure did not survive restart")
        require([item.get("channel_id") for item in attempts] == self.baseline["fixture_channel_ids"] and
                [item.get("upstream_status") for item in attempts] == [503, 200],
                "Persisted attempts differ from the original bad/good mock channels")
        require(trace.get("input_tokens") == 2 and trace.get("output_tokens") == 3 and trace.get("usage_source") == "upstream",
                "Persisted upstream token evidence differs")
        require(bills.get("status") == "linked" and len(bills.get("items", [])) == 1,
                "Prior request no longer has exactly one linked native bill")
        bill = bills["items"][0]
        require(bill.get("model_name") == "a" and bill.get("quota") == 5 and
                bill.get("prompt_tokens") == 2 and bill.get("completion_tokens") == 3 and token.get("used_quota") == 5,
                "Persisted native bill or token usage differs from the original single settlement")
        self.receipt["persisted_mock_relay"] = {"observed_attempts": 2, "failed_attempts": 1,
                                               "native_bills": 1, "native_quota": 5,
                                               "input_tokens": 2, "output_tokens": 3}
        self.passed("prior request, two attempts, 2/3 tokens and one native quota=5 bill survived restart")

    def cleanup(self):
        # Never invoke fixture cleanup in the read-only branch. This POST only
        # revokes the temporary native session opened for these GET checks.
        self.revoke_session()


def main():
    global EXPECTED_VERSION
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--expected-version", default=EXPECTED_VERSION, help="Exact release to verify; older receipts require their original version")
    parser.add_argument("--credential-file", required=True, help="External JSON with username/password/base_url")
    parser.add_argument("--result-file", required=True, help="New, external sanitized receipt path")
    parser.add_argument("--allow-isolated-fixture-write", action="store_true", help="Authorize native setup, fixture configuration, mock call and cleanup")
    parser.add_argument("--skip-mock-call", action="store_true", help="Only initialize, query and verify configuration CAS/rollback")
    parser.add_argument("--verify-receipt", help="Read-only restart verification of a passed external receipt; only native login/logout and GET requests")
    args = parser.parse_args()
    EXPECTED_VERSION = args.expected_version
    run = None
    try:
        require(args.allow_isolated_fixture_write or args.verify_receipt,
                "No actions performed: --allow-isolated-fixture-write or --verify-receipt is required")
        require(not (args.verify_receipt and (args.allow_isolated_fixture_write or args.skip_mock_call)),
                "Read-only receipt verification cannot be combined with fixture-write or skip-mock flags")
        credentials_path = outside_workspace(args.credential_file)
        result_path = outside_workspace(args.result_file)
        require(not result_path.exists(), "Receipt already exists; select a new output path")
        require(result_path != credentials_path, "Receipt must not overwrite credentials")
        credentials = json.loads(credentials_path.read_text(encoding="utf-8-sig"))
        require(credentials.get("base_url") == BASE_URL, "Credential endpoint must be exactly " + BASE_URL)
        require(isinstance(credentials.get("username"), str) and 1 <= len(credentials["username"].encode()) <= 12,
                "Administrator username must be 1..12 bytes")
        require(isinstance(credentials.get("password"), str) and len(credentials["password"]) >= 12,
                "Use a strong administrator password in the external credentials file")
        result_path.parent.mkdir(parents=True, exist_ok=True)
        run = RestartVerification(args, credentials, result_path) if args.verify_receipt else SmokeRun(args, credentials, result_path)
        write_private_json(result_path, run.receipt)
        try:
            if args.verify_receipt:
                run.verify()
            else:
                run.setup_and_login()
                run.readonly_and_isolation()
                run.config_round_trip()
                if not args.skip_mock_call:
                    run.mock_relay()
                else:
                    run.receipt["mock_relay"] = {"status": "not_run"}
            run.receipt["status"] = "passed"
        finally:
            run.cleanup()
    except SmokeFailure as error:
        if run:
            run.receipt["status"] = "failed"
            run.receipt["failure"] = str(error)
        print("FAIL " + str(error), file=sys.stderr)
    except KeyboardInterrupt:
        if run:
            run.receipt["status"] = "interrupted"
        print("Interrupted; inspect the external receipt and cleanup status", file=sys.stderr)
    except Exception as error:
        if run:
            run.receipt["status"] = "failed"
            run.receipt["failure"] = "Unexpected " + type(error).__name__ + "; sensitive details suppressed"
        print("FAIL unexpected error; sensitive details suppressed", file=sys.stderr)
    finally:
        if run:
            run.receipt["completed_at"] = datetime.datetime.now(datetime.timezone.utc).isoformat()
            write_private_json(run.result_path, run.receipt)
            print("Receipt: " + str(run.result_path), flush=True)
    return 0 if run and run.receipt["status"] == "passed" else 1


if __name__ == "__main__":
    sys.exit(main())
