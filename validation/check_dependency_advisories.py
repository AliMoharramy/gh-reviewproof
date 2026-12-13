#!/usr/bin/env python3
"""Credential-free, bounded, sanitized advisory evidence for validation packages."""

from __future__ import annotations

import argparse
import datetime as dt
import hashlib
import http.client
import importlib.metadata
import json
import platform
import re
import socket
import ssl
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from dataclasses import dataclass
from pathlib import Path
from typing import Any

EXPECTED_PINS = {
    "attrs": "26.1.0",
    "jsonschema": "4.26.0",
    "jsonschema-specifications": "2025.9.1",
    "referencing": "0.37.0",
    "rpds-py": "2026.6.3",
    "rfc3339-validator": "0.1.4",
    "rfc3987": "1.3.8",
    "six": "1.17.0",
    "typing-extensions": "4.15.0",
}
BOOTSTRAP_NAMES = {"pip", "setuptools", "wheel"}
OSV_URL = "https://api.osv.dev/v1/query"
GITHUB_URL = "https://api.github.com/advisories"
PYPI_ROOT = "https://pypi.org/pypi"
HTTP_TIMEOUT_SECONDS = 10
MAX_RESPONSE_BYTES = 2 * 1024 * 1024
MAX_PAGES = 5
MAX_HTTP_REQUESTS = 90
MAX_QUERY_SECONDS = 600
MAX_REPORTED_ADVISORIES = 25
SAFE_NAME = re.compile(r"[A-Za-z0-9][A-Za-z0-9._-]{0,127}\Z")
SAFE_VERSION = re.compile(r"[A-Za-z0-9][A-Za-z0-9.!+_-]{0,127}\Z")
SAFE_ID = re.compile(r"[A-Za-z0-9][A-Za-z0-9._:-]{0,127}\Z")
SAFE_RANGE = re.compile(r"[A-Za-z0-9][A-Za-z0-9.+*<>=!~^|,:;_()' \-]{0,255}\Z")
SAFE_MARKER = re.compile(r"[A-Za-z0-9 ._<>=!~^+'\"():,\[\]-]{0,300}\Z")
REVISION = re.compile(r"[0-9a-f]{40}\Z")
RFC3339_UTC = re.compile(r"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\.[0-9]+)?Z\Z")
SAFE_OSV_PAGE_TOKEN = re.compile(r"[A-Za-z0-9+/_-]+={0,2}\Z")


class DiagnosticError(Exception):
    """Expected, sanitized preflight or evidence failure."""


@dataclass
class HTTPResult:
    status: int | None
    content_type: str | None
    link: str | None
    body: bytes | None
    failure_class: str | None


@dataclass
class QueryBudget:
    deadline: float
    max_requests: int = MAX_HTTP_REQUESTS
    requests_used: int = 0

    def consume(self) -> str | None:
        if time.monotonic() >= self.deadline:
            return "GLOBAL_TIME_BUDGET_EXHAUSTED"
        if self.requests_used >= self.max_requests:
            return "REQUEST_BUDGET_EXHAUSTED"
        self.requests_used += 1
        return None


class NoRedirectHandler(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req: Any, fp: Any, code: int, msg: str,
                         headers: Any, newurl: str) -> None:
        return None


def normalize_name(value: str) -> str:
    if not isinstance(value, str) or not SAFE_NAME.fullmatch(value):
        raise ValueError("invalid_name")
    return re.sub(r"[-_.]+", "-", value).lower()


def valid_version(value: str) -> bool:
    return isinstance(value, str) and SAFE_VERSION.fullmatch(value) is not None


def safe_id(value: Any) -> str | None:
    return value if isinstance(value, str) and SAFE_ID.fullmatch(value) else None


def safe_range(value: Any) -> str | None:
    return value if isinstance(value, str) and SAFE_RANGE.fullmatch(value) else None


def safe_marker(value: Any) -> str | None:
    return value if isinstance(value, str) and SAFE_MARKER.fullmatch(value) else None


def utc_now() -> str:
    return dt.datetime.now(dt.timezone.utc).isoformat(timespec="seconds").replace("+00:00", "Z")


def read_and_validate_manifest(path: Path) -> tuple[list[dict[str, Any]], str]:
    try:
        raw = path.read_bytes()
    except OSError as exc:
        raise DiagnosticError("manifest_unavailable") from exc
    digest = hashlib.sha256(raw).hexdigest()
    try:
        text = raw.decode("utf-8")
    except UnicodeDecodeError as exc:
        raise DiagnosticError("manifest_encoding_invalid") from exc
    pins: dict[str, str] = {}
    for raw_line in text.splitlines():
        line = raw_line.strip()
        if not line or line.startswith("#"):
            continue
        match = re.fullmatch(
            r"([A-Za-z0-9][A-Za-z0-9._-]*)==([A-Za-z0-9][A-Za-z0-9.!+_-]{0,127})",
            line,
        )
        if match is None:
            raise DiagnosticError("manifest_line_not_exact_pin")
        name, version = match.groups()
        normalized = normalize_name(name)
        if normalized in pins:
            raise DiagnosticError("manifest_duplicate_pin")
        pins[normalized] = version
    if pins != EXPECTED_PINS:
        raise DiagnosticError("manifest_does_not_match_authorized_inventory")
    return ([{"name": name, "version": version, "marker": None}
             for name, version in sorted(pins.items())], digest)


def classify_failure(error: BaseException) -> str:
    if isinstance(error, urllib.error.HTTPError):
        if 300 <= error.code < 400:
            return "UNEXPECTED_REDIRECT"
        remaining = str(error.headers.get("X-RateLimit-Remaining", "")) if error.headers else ""
        if error.code == 429 or (error.code == 403 and remaining == "0"):
            return "RATE_LIMITED"
        return "HTTP_FAILURE"
    if isinstance(error, urllib.error.URLError):
        return classify_failure(error.reason) if isinstance(error.reason, BaseException) else "CONNECTION_FAILURE"
    if isinstance(error, (socket.timeout, TimeoutError)):
        return "CONNECTION_TIMEOUT"
    if isinstance(error, socket.gaierror):
        return "DNS_FAILURE"
    if isinstance(error, ssl.SSLError):
        return "TLS_FAILURE"
    if isinstance(error, (ConnectionError, http.client.HTTPException, OSError)):
        return "CONNECTION_FAILURE"
    return "CONNECTION_FAILURE"


def classify_status(status: int, headers: dict[str, str]) -> str | None:
    if status == 200:
        return None
    if 300 <= status < 400:
        return "UNEXPECTED_REDIRECT"
    if status == 429 or (status == 403 and headers.get("x-ratelimit-remaining") == "0"):
        return "RATE_LIMITED"
    return "HTTP_FAILURE"


def create_opener() -> Any:
    return urllib.request.build_opener(
        urllib.request.ProxyHandler({}),
        urllib.request.HTTPSHandler(context=ssl.create_default_context()),
        NoRedirectHandler(),
    )


def request_json(url: str, method: str = "GET", payload: dict[str, Any] | None = None,
                 opener: Any | None = None) -> HTTPResult:
    headers = {"Accept": "application/json", "User-Agent": "ReviewProof-advisory-diagnostic/1"}
    data = None
    if payload is not None:
        headers["Content-Type"] = "application/json"
        data = json.dumps(payload, separators=(",", ":"), sort_keys=True).encode("utf-8")
    request = urllib.request.Request(url, data=data, headers=headers, method=method)
    client = opener if opener is not None else create_opener()
    status = None
    content_type = link = None
    try:
        with client.open(request, timeout=HTTP_TIMEOUT_SECONDS) as response:
            status = int(response.status)
            response_headers = {str(k).lower(): str(v) for k, v in response.headers.items()}
            content_type = response_headers.get("content-type")
            link = response_headers.get("link")
            failure = classify_status(status, response_headers)
            if failure is not None:
                return HTTPResult(status, content_type, link, None, failure)
            body = response.read(MAX_RESPONSE_BYTES + 1)
            if len(body) > MAX_RESPONSE_BYTES:
                return HTTPResult(status, content_type, link, None, "RESPONSE_TOO_LARGE")
            return HTTPResult(status, content_type, link, body, None)
    except urllib.error.HTTPError as exc:
        response_headers = {str(k).lower(): str(v) for k, v in exc.headers.items()} if exc.headers else {}
        return HTTPResult(exc.code, response_headers.get("content-type"),
                          response_headers.get("link"), None, classify_failure(exc))
    except (urllib.error.URLError, socket.timeout, TimeoutError, ssl.SSLError,
            ConnectionError, http.client.HTTPException, OSError) as exc:
        return HTTPResult(status, content_type, link, None, classify_failure(exc))


def decode_json(response: HTTPResult) -> tuple[Any | None, str | None]:
    if response.failure_class is not None:
        return None, response.failure_class
    if response.status != 200 or response.body is None:
        return None, "MALFORMED_RESPONSE"
    media_type = (response.content_type or "").split(";", 1)[0].strip().lower()
    if media_type != "application/json" and not media_type.endswith("+json"):
        return None, "MALFORMED_RESPONSE"
    try:
        return json.loads(response.body.decode("utf-8")), None
    except (UnicodeDecodeError, json.JSONDecodeError):
        return None, "MALFORMED_RESPONSE"



def valid_osv_withdrawn_timestamp(value: Any) -> bool:
    if not isinstance(value, str) or RFC3339_UTC.fullmatch(value) is None:
        return False
    try:
        dt.datetime.fromisoformat(value[:-1] + "+00:00")
    except ValueError:
        return False
    return True


def invalid_json_shape(response: HTTPResult) -> str:
    if response.body is None:
        return "missing_json_body"
    media_type = (response.content_type or "").split(";", 1)[0].strip().lower()
    if media_type != "application/json" and not media_type.endswith("+json"):
        return "invalid_content_type"
    return "invalid_json"


def parse_osv_page(data: Any) -> tuple[list[Any], str | None, str, str | None]:
    if not isinstance(data, dict):
        return [], None, "invalid_top_level_type", "MALFORMED_RESPONSE"
    if set(data).difference({"vulns", "next_page_token"}):
        return [], None, "unsupported_object_shape", "MALFORMED_RESPONSE"

    token: str | None = None
    if "next_page_token" in data:
        raw_token = data["next_page_token"]
        if (not isinstance(raw_token, str) or len(raw_token) > 2048 or
                SAFE_OSV_PAGE_TOKEN.fullmatch(raw_token) is None):
            return [], None, "invalid_pagination_token", "MALFORMED_RESPONSE"
        token = raw_token

    if "vulns" not in data:
        if token is not None:
            return [], token, "pagination_token_only", None
        if not data:
            return [], None, "empty_object", None
        return [], None, "unsupported_object_shape", "MALFORMED_RESPONSE"

    records = data["vulns"]
    if not isinstance(records, list):
        return [], None, "invalid_vulns_type", "MALFORMED_RESPONSE"
    if not valid_osv_records(records):
        return [], None, "invalid_advisory_records", "MALFORMED_RESPONSE"
    if not records:
        shape = "explicit_empty_vulns_list_with_pagination" if token is not None else "explicit_empty_vulns_list"
    else:
        shape = "nonempty_vulns_list_with_pagination" if token is not None else "nonempty_vulns_list"
    return records, token, shape, None


def base_query(package: str, version: str, source: str, source_url: str,
               query_identity: str) -> dict[str, Any]:
    return {
        "package": package, "version": version, "source": source,
        "source_url": source_url, "query_identity": query_identity,
        "assessment_timestamp_utc": utc_now(), "http_statuses": [],
        "response_validity": "not_received", "response_shapes": [], "result_count": 0,
        "pages_fetched": 0, "coverage": "unavailable",
        "failure_class": None, "disposition": "CHECK_UNAVAILABLE", "advisories": [],
    }


def append_http_status(result: dict[str, Any], status: int | None) -> None:
    result["http_statuses"].append(status)
    if status is not None:
        result["pages_fetched"] += 1


def set_failure(result: dict[str, Any], failure: str, invalid: bool = False) -> None:
    result["failure_class"] = failure
    if invalid:
        result["response_validity"] = "invalid"
    elif result["pages_fetched"] > 0 and result["response_validity"] == "valid":
        result["response_validity"] = "partial"


def pagination_decision(page_number: int, max_pages: int, next_key: str,
                        seen: set[str]) -> tuple[bool, str | None]:
    if next_key in seen or page_number >= max_pages:
        return False, "INCOMPLETE_PAGINATION"
    return True, None


def finish_query(result: dict[str, Any], advisories: list[dict[str, Any]],
                 active_count: int, unverified_count: int, withdrawn_count: int,
                 complete: bool) -> dict[str, Any]:
    result["result_count"] = result.pop("_raw_result_count", len(advisories))
    result["advisories_omitted_count"] = max(
        0, result["result_count"] - min(len(advisories), MAX_REPORTED_ADVISORIES)
    )
    result["advisories"] = advisories[:MAX_REPORTED_ADVISORIES]
    if complete:
        result["coverage"] = "complete"
    elif result["failure_class"] in {"INCOMPLETE_PAGINATION", "UNEXPECTED_PAGINATION_LINK"}:
        result["coverage"] = "incomplete_pagination"
    else:
        result["coverage"] = "unavailable"
    if active_count:
        result["disposition"] = "CONFIRMED_APPLICABLE"
    elif not complete:
        result["disposition"] = "CHECK_UNAVAILABLE"
    elif unverified_count:
        result["disposition"] = "INSUFFICIENT_EVIDENCE"
    elif result["result_count"] > 0 and withdrawn_count == result["result_count"]:
        result["disposition"] = "NOT_APPLICABLE_WITH_EVIDENCE"
    else:
        result["disposition"] = "NO_KNOWN_MATCH_IN_CHECKED_SOURCES"
    return result


def summarize_osv_record(record: Any, package: str) -> tuple[dict[str, Any], bool, bool]:
    identifier = safe_id(record.get("id")) if isinstance(record, dict) else None
    if not isinstance(record, dict):
        return {"identifier": None, "withdrawn_status": "unknown",
                "affected_ranges": [], "fixed_versions": []}, False, False
    if "withdrawn" not in record:
        withdrawn, withdrawn_status = False, "not_withdrawn"
    elif valid_osv_withdrawn_timestamp(record.get("withdrawn")):
        withdrawn, withdrawn_status = True, "withdrawn"
    else:
        withdrawn, withdrawn_status = False, "unknown"
    matching = []
    affected = record.get("affected")
    if isinstance(affected, list):
        for item in affected:
            pkg = item.get("package") if isinstance(item, dict) else None
            if not isinstance(pkg, dict):
                continue
            try:
                same_name = normalize_name(pkg.get("name")) == normalize_name(package)
            except ValueError:
                same_name = False
            if same_name and str(pkg.get("ecosystem", "")).casefold() == "pypi":
                matching.append(item)
    ranges: list[dict[str, Any]] = []
    fixed: set[str] = set()
    versions: set[str] = set()
    for item in matching:
        raw_ranges = item.get("ranges", [])
        if isinstance(raw_ranges, list):
            for raw_range in raw_ranges:
                if not isinstance(raw_range, dict):
                    continue
                events = []
                raw_events = raw_range.get("events", [])
                if isinstance(raw_events, list):
                    for event in raw_events:
                        if not isinstance(event, dict):
                            continue
                        for key in ("introduced", "fixed", "last_affected", "limit"):
                            value = safe_range(event.get(key))
                            if value:
                                events.append({"event": key, "version": value})
                                if key == "fixed":
                                    fixed.add(value)
                ranges.append({"type": safe_id(raw_range.get("type")), "events": events})
        raw_versions = item.get("versions", [])
        if isinstance(raw_versions, list):
            versions.update(value for value in (safe_range(v) for v in raw_versions[:50]) if value)
    raw_aliases = record.get("aliases", [])
    aliases = raw_aliases if isinstance(raw_aliases, list) else []
    summary = {
        "identifier": identifier,
        "aliases": sorted({v for v in (safe_id(x) for x in aliases) if v}),
        "withdrawn_status": withdrawn_status,
        "affected_ranges": ranges[:10],
        "affected_versions": sorted(versions)[:20],
        "fixed_versions": sorted(fixed)[:20],
    }
    verified = bool(matching) and identifier is not None
    return (summary, verified and not withdrawn and withdrawn_status == "not_withdrawn",
            verified and withdrawn)


def valid_osv_records(records: list[Any]) -> bool:
    for item in records:
        if (not isinstance(item, dict) or not isinstance(item.get("id"), str) or
                not isinstance(item.get("affected"), list) or
                ("withdrawn" in item and
                 not valid_osv_withdrawn_timestamp(item.get("withdrawn")))):
            return False
        for affected in item["affected"]:
            if (not isinstance(affected, dict) or not isinstance(affected.get("package"), dict) or
                    not isinstance(affected["package"].get("name"), str) or
                    not isinstance(affected["package"].get("ecosystem"), str)):
                return False
    return True


def build_osv_payload(package: str, version: str,
                      page_token: str | None = None) -> dict[str, Any]:
    payload: dict[str, Any] = {"package": {"name": package, "ecosystem": "PyPI"},
                               "version": version}
    if page_token is not None:
        payload["page_token"] = page_token
    return payload


def query_osv(package: str, version: str, budget: QueryBudget,
              opener: Any | None = None) -> dict[str, Any]:
    result = base_query(package, version, "OSV", OSV_URL,
                        f"POST /v1/query; package={package}; ecosystem=PyPI; version={version}")
    records: list[Any] = []
    token: str | None = None
    seen: set[str] = set()
    complete = invalid = False
    while True:
        failure = budget.consume()
        if failure:
            set_failure(result, failure)
            break
        response = request_json(OSV_URL, "POST", build_osv_payload(package, version, token), opener)
        append_http_status(result, response.status)
        if response.failure_class:
            result["response_shapes"].append("no_json_response")
            set_failure(result, response.failure_class)
            break
        data, failure = decode_json(response)
        if failure:
            result["response_shapes"].append(invalid_json_shape(response))
            set_failure(result, "MALFORMED_RESPONSE", invalid=True)
            invalid = True
            break
        page_records, token, shape, failure = parse_osv_page(data)
        result["response_shapes"].append(shape)
        if failure:
            set_failure(result, failure, invalid=True)
            invalid = True
            break
        result["response_validity"] = "valid"
        records.extend(page_records)
        result["_raw_result_count"] = len(records)
        if token is None:
            complete = True
            break
        follow, failure = pagination_decision(result["pages_fetched"], MAX_PAGES, token, seen)
        if not follow:
            set_failure(result, failure or "INCOMPLETE_PAGINATION")
            break
        seen.add(token)
    summaries: list[dict[str, Any]] = []
    active = unverified = withdrawn = 0
    if not invalid:
        for record in records:
            summary, is_active, is_withdrawn = summarize_osv_record(record, package)
            summaries.append(summary)
            active += int(is_active)
            withdrawn += int(is_withdrawn)
            unverified += int(not is_active and not is_withdrawn)
    return finish_query(result, summaries, active, unverified, withdrawn, complete)


def build_github_url(package: str, version: str, advisory_type: str) -> str:
    if advisory_type not in {"reviewed", "unreviewed"}:
        raise ValueError("invalid_advisory_type")
    query = urllib.parse.urlencode({"ecosystem": "pip", "affects": f"{package}@{version}",
                                   "type": advisory_type, "per_page": "30"})
    return f"{GITHUB_URL}?{query}"


def extract_next_link(link_header: str | None) -> str | None:
    if not link_header:
        return None
    matches = re.findall(
        r"<([^<>]+)>\s*;\s*[^,]*\brel\s*=\s*(?:\"next\"|next)(?=\s*(?:;|,|$))",
        link_header, re.IGNORECASE
    )
    if len(matches) > 1 or link_header.count("<") != link_header.count(">"):
        return "__invalid_pagination_link__"
    if re.search(r"\brel\s*=\s*\"?next", link_header, re.IGNORECASE) and not matches:
        return "__invalid_pagination_link__"
    return matches[0] if matches else None


def validate_github_next_url(url: str, package: str, version: str,
                             advisory_type: str) -> str | None:
    try:
        parts = urllib.parse.urlsplit(url)
        if (parts.scheme != "https" or parts.netloc.lower() != "api.github.com" or
                parts.path != "/advisories" or parts.fragment or parts.username or parts.password):
            return None
        pairs = urllib.parse.parse_qsl(parts.query, keep_blank_values=True)
    except ValueError:
        return None
    parsed: dict[str, list[str]] = {}
    for key, value in pairs:
        parsed.setdefault(key, []).append(value)
    if "affects" in parsed and "affects[]" in parsed:
        return None
    affects = parsed.get("affects", parsed.get("affects[]", []))
    if (parsed.get("ecosystem") != ["pip"] or affects != [f"{package}@{version}"] or
            parsed.get("type") != [advisory_type] or parsed.get("per_page") != ["30"]):
        return None
    allowed = {"ecosystem", "affects", "affects[]", "type", "per_page",
               "after", "before", "direction", "sort"}
    if any(key not in allowed for key in parsed):
        return None
    if any(len(values) != 1 for key, values in parsed.items()
           if key not in {"after", "before"}):
        return None
    if len(parsed.get("after", [])) > 1 or len(parsed.get("before", [])) > 1:
        return None
    if "after" in parsed and "before" in parsed:
        return None
    if any(not value or len(value) > 2048 for key in ("after", "before")
           for value in parsed.get(key, [])):
        return None
    return url


def summarize_github_record(record: Any, package: str,
                            expected_type: str) -> tuple[dict[str, Any], bool, bool]:
    if not isinstance(record, dict):
        return {"identifier": None, "advisory_type": expected_type,
                "withdrawn_status": "unknown", "affected_ranges": [],
                "fixed_versions": []}, False, False
    identifier = safe_id(record.get("ghsa_id"))
    raw_ids = record.get("identifiers", [])
    ids = raw_ids if isinstance(raw_ids, list) else []
    aliases = sorted({v for v in
                      (safe_id(x.get("value")) for x in ids if isinstance(x, dict))
                      if v and v != identifier})
    if "withdrawn_at" not in record:
        withdrawn, withdrawn_status = False, "not_reported"
    elif record.get("withdrawn_at") is None:
        withdrawn, withdrawn_status = False, "not_withdrawn"
    elif isinstance(record.get("withdrawn_at"), str):
        withdrawn, withdrawn_status = True, "withdrawn"
    else:
        withdrawn, withdrawn_status = False, "unknown"
    raw_vulns = record.get("vulnerabilities", [])
    vulns = raw_vulns if isinstance(raw_vulns, list) else []
    matching = []
    for item in vulns:
        pkg = item.get("package") if isinstance(item, dict) else None
        if not isinstance(pkg, dict):
            continue
        try:
            same_name = normalize_name(pkg.get("name")) == normalize_name(package)
        except ValueError:
            same_name = False
        if same_name and str(pkg.get("ecosystem", "")).casefold() == "pip":
            matching.append(item)
    ranges, fixed = set(), set()
    for item in matching:
        value = safe_range(item.get("vulnerable_version_range"))
        patched = safe_range(item.get("first_patched_version"))
        if value:
            ranges.add(value)
        if patched:
            fixed.add(patched)
    kind = record.get("type") if record.get("type") in {"reviewed", "unreviewed"} else "unknown"
    summary = {
        "identifier": identifier, "aliases": aliases, "advisory_type": kind,
        "withdrawn_status": withdrawn_status, "affected_ranges": sorted(ranges)[:10],
        "fixed_versions": sorted(fixed)[:20],
    }
    verified = bool(matching) and identifier is not None and kind == expected_type
    active = verified and not withdrawn and withdrawn_status == "not_withdrawn"
    return summary, active, withdrawn


def valid_github_records(records: list[Any], expected_type: str) -> bool:
    for item in records:
        if (not isinstance(item, dict) or not isinstance(item.get("ghsa_id"), str) or
                item.get("type") != expected_type or not isinstance(item.get("vulnerabilities"), list) or
                ("withdrawn_at" in item and item.get("withdrawn_at") is not None and
                 not isinstance(item.get("withdrawn_at"), str))):
            return False
        for vulnerability in item["vulnerabilities"]:
            pkg = vulnerability.get("package") if isinstance(vulnerability, dict) else None
            if (not isinstance(pkg, dict) or not isinstance(pkg.get("name"), str) or
                    not isinstance(pkg.get("ecosystem"), str)):
                return False
    return True


def query_github(package: str, version: str, advisory_type: str,
                 budget: QueryBudget, opener: Any | None = None) -> dict[str, Any]:
    result = base_query(package, version, f"GitHub Advisory Database ({advisory_type})",
                        GITHUB_URL,
                        f"GET /advisories; ecosystem=pip; affects={package}@{version}; type={advisory_type}")
    url = build_github_url(package, version, advisory_type)
    seen: set[str] = set()
    records: list[Any] = []
    complete = invalid = False
    while True:
        failure = budget.consume()
        if failure:
            set_failure(result, failure)
            break
        response = request_json(url, opener=opener)
        append_http_status(result, response.status)
        if response.failure_class:
            set_failure(result, response.failure_class)
            break
        data, failure = decode_json(response)
        if failure or not isinstance(data, list) or not valid_github_records(data, advisory_type):
            set_failure(result, failure or "MALFORMED_RESPONSE", invalid=True)
            invalid = True
            break
        result["response_validity"] = "valid"
        records.extend(data)
        result["_raw_result_count"] = len(records)
        next_url = extract_next_link(response.link)
        if next_url is None:
            complete = True
            break
        next_url = validate_github_next_url(next_url, package, version, advisory_type)
        if next_url is None:
            set_failure(result, "UNEXPECTED_PAGINATION_LINK")
            break
        follow, failure = pagination_decision(result["pages_fetched"], MAX_PAGES, next_url, seen)
        if not follow:
            set_failure(result, failure or "INCOMPLETE_PAGINATION")
            break
        seen.add(next_url)
        url = next_url
    summaries: list[dict[str, Any]] = []
    active = unverified = withdrawn = 0
    if not invalid:
        for record in records:
            summary, is_active, is_withdrawn = summarize_github_record(
                record, package, advisory_type)
            summaries.append(summary)
            active += int(is_active)
            withdrawn += int(is_withdrawn)
            unverified += int(not is_active and not is_withdrawn)
    return finish_query(result, summaries, active, unverified, withdrawn, complete)


def build_pypi_url(package: str, version: str) -> str:
    return f"{PYPI_ROOT}/{urllib.parse.quote(package, safe='')}/{urllib.parse.quote(version, safe='')}/json"


def summarize_pypi_record(record: Any, version: str) -> tuple[dict[str, Any], bool, bool]:
    if not isinstance(record, dict):
        return {"identifier": None, "aliases": [], "withdrawn_status": "unknown",
                "affected_ranges": [], "fixed_versions": []}, False, False
    identifier = safe_id(record.get("id"))
    raw_aliases = record.get("aliases", [])
    aliases = raw_aliases if isinstance(raw_aliases, list) else []
    safe_aliases = sorted({v for v in (safe_id(x) for x in aliases) if v})
    raw_fixed = record.get("fixed_in", [])
    fixed = raw_fixed if isinstance(raw_fixed, list) else []
    safe_fixed = sorted({v for v in (safe_range(x) for x in fixed) if v})
    if "withdrawn" not in record:
        withdrawn, withdrawn_status = False, "not_reported"
    elif record.get("withdrawn") is None:
        withdrawn, withdrawn_status = False, "not_withdrawn"
    elif isinstance(record.get("withdrawn"), str):
        withdrawn, withdrawn_status = True, "withdrawn"
    else:
        withdrawn, withdrawn_status = False, "unknown"
    summary = {"identifier": identifier, "aliases": safe_aliases,
               "withdrawn_status": withdrawn_status, "affected_ranges": [],
               "affected_versions": [version], "fixed_versions": safe_fixed[:20]}
    verified = identifier is not None and withdrawn_status != "unknown"
    return summary, verified and not withdrawn and withdrawn_status == "not_withdrawn", withdrawn


def query_pypi(package: str, version: str, budget: QueryBudget,
               opener: Any | None = None) -> dict[str, Any]:
    url = build_pypi_url(package, version)
    result = base_query(package, version, "PyPI", url, f"GET /pypi/{package}/{version}/json")
    failure = budget.consume()
    if failure:
        set_failure(result, failure)
        return finish_query(result, [], 0, 0, 0, False)
    response = request_json(url, opener=opener)
    append_http_status(result, response.status)
    if response.failure_class:
        set_failure(result, response.failure_class)
        return finish_query(result, [], 0, 0, 0, False)
    data, failure = decode_json(response)
    if failure or not isinstance(data, dict) or not isinstance(data.get("info"), dict):
        set_failure(result, failure or "MALFORMED_RESPONSE", invalid=True)
        return finish_query(result, [], 0, 0, 0, False)
    info = data["info"]
    try:
        same_name = normalize_name(info.get("name")) == normalize_name(package)
    except ValueError:
        same_name = False
    records = data.get("vulnerabilities")
    if (not same_name or info.get("version") != version or not isinstance(records, list) or
            any(not isinstance(item, dict) or not isinstance(item.get("id"), str) or
                ("withdrawn" in item and item.get("withdrawn") is not None and
                 not isinstance(item.get("withdrawn"), str)) or
                ("aliases" in item and not isinstance(item.get("aliases"), list)) or
                ("fixed_in" in item and not isinstance(item.get("fixed_in"), list))
                for item in records)):
        set_failure(result, "MALFORMED_RESPONSE", invalid=True)
        return finish_query(result, [], 0, 0, 0, False)
    result["response_validity"] = "valid"
    result["_raw_result_count"] = len(records)
    summaries, active, withdrawn, unverified = [], 0, 0, 0
    for record in records:
        summary, is_active, is_withdrawn = summarize_pypi_record(record, version)
        summaries.append(summary)
        active += int(is_active)
        withdrawn += int(is_withdrawn)
        unverified += int(not is_active and not is_withdrawn)
    return finish_query(result, summaries, active, unverified, withdrawn, True)


def run_pip_command(args: list[str], timeout: int = 30) -> tuple[int | None, bytes, int]:
    try:
        completed = subprocess.run([sys.executable, "-m", "pip", *args],
                                   stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                   timeout=timeout, check=False)
        return completed.returncode, completed.stdout, len(completed.stderr)
    except subprocess.TimeoutExpired as exc:
        output = exc.stdout if isinstance(exc.stdout, bytes) else b""
        return None, output, 0
    except OSError:
        return None, b"", 0


def installed_distributions() -> tuple[list[dict[str, Any]], dict[str, Any]]:
    try:
        pip_distribution_version = importlib.metadata.version("pip")
    except importlib.metadata.PackageNotFoundError:
        pip_distribution_version = None
    code, output, stderr_size = run_pip_command(["inspect", "--local", "--quiet"], timeout=45)
    status: dict[str, Any] = {"supported": False, "status": "unavailable",
                              "exit_code": code, "pip_distribution_version": pip_distribution_version}
    inspect_data: Any = None
    if code == 0 and len(output) <= 8 * 1024 * 1024:
        try:
            candidate = json.loads(output.decode("utf-8"))
            if isinstance(candidate, dict) and isinstance(candidate.get("installed"), list):
                inspect_data = candidate
                status.update({"supported": True, "status": "captured", "exit_code": 0,
                               "pip_inspect_version": safe_range(candidate.get("pip_version"))})
        except (UnicodeDecodeError, json.JSONDecodeError):
            status["status"] = "malformed"
    elif code == 0:
        status["status"] = "response_too_large"
    distributions = []
    if inspect_data is not None:
        for entry in inspect_data["installed"]:
            metadata = entry.get("metadata") if isinstance(entry, dict) else None
            if not isinstance(metadata, dict):
                continue
            name, version = metadata.get("name"), metadata.get("version")
            if not isinstance(name, str) or not valid_version(version):
                continue
            try:
                normalized = normalize_name(name)
            except ValueError:
                continue
            requires = metadata.get("requires_dist", [])
            distributions.append({"name": normalized, "version": version,
                                  "requested": entry.get("requested") is True,
                                  "requires_dist": [x for x in requires if isinstance(x, str)]
                                  if isinstance(requires, list) else []})
    else:
        for dist in importlib.metadata.distributions():
            try:
                name = normalize_name(dist.metadata.get("Name"))
            except (ValueError, TypeError):
                continue
            if valid_version(dist.version):
                distributions.append({"name": name, "version": dist.version,
                                      "requested": False, "requires_dist": list(dist.requires or [])})
        status["stderr_bytes_suppressed"] = stderr_size
    by_name = {item["name"]: item for item in distributions}
    return [by_name[name] for name in sorted(by_name)], status


def dependency_evidence(distributions: list[dict[str, Any]]) -> tuple[list[Any], list[Any], list[Any], dict[str, str], str, int]:
    installed = {item["name"] for item in distributions}
    edges: set[tuple[str, str, str, str | None]] = set()
    markers: set[tuple[str, str, bool, bool]] = set()
    unresolved: set[tuple[str, str, str | None, str]] = set()
    parse_issues = 0
    try:
        from pip._vendor.packaging.markers import default_environment
        from pip._vendor.packaging.requirements import Requirement
    except ImportError:
        return [], [], [], {}, "unavailable", 0
    env = default_environment()
    env["extra"] = ""
    for parent in distributions:
        if parent["name"] in BOOTSTRAP_NAMES:
            continue
        for raw in parent["requires_dist"]:
            if len(raw) > 1000:
                parse_issues += 1
                continue
            try:
                req = Requirement(raw)
                target = normalize_name(req.name)
                applies = req.marker.evaluate(env) if req.marker else True
            except Exception:
                parse_issues += 1
                continue
            marker = safe_marker(str(req.marker)) if req.marker else None
            specifier = safe_range(str(req.specifier)) or ""
            if req.marker:
                markers.add((parent["name"], marker or "omitted", applies, target in installed))
            if not applies:
                continue
            if target in installed:
                edges.add((parent["name"], target, specifier, marker))
            else:
                unresolved.add((parent["name"], target, marker, specifier))
    edge_list = [{"from": a, "to": b, "specifier": c or None, "marker": d}
                 for a, b, c, d in sorted(edges)]
    marker_list = [{"from": a, "expression": b, "applies": c, "target_installed": d}
                   for a, b, c, d in sorted(markers)]
    unresolved_list = [{"from": a, "dependency": b, "marker": c, "specifier": d or None}
                       for a, b, c, d in sorted(unresolved)]
    marker_context = {key: str(env.get(key, "")) for key in
                      ("python_version", "python_full_version", "sys_platform",
                       "platform_machine", "os_name", "implementation_name")}
    status = "complete" if parse_issues == 0 else "incomplete_metadata"
    return edge_list, marker_list, unresolved_list, marker_context, status, parse_issues


def pip_check_result() -> dict[str, Any]:
    code, output, stderr_size = run_pip_command(["check"], timeout=30)
    if code == 0:
        return {"status": "passed", "exit_code": 0}
    if code is None:
        return {"status": "unavailable_or_timed_out", "exit_code": None}
    lines = len([line for line in output.decode("utf-8", "replace").splitlines() if line.strip()])
    return {"status": "failed", "exit_code": code, "diagnostic_line_count": lines,
            "stderr_bytes_suppressed": stderr_size}


def build_inventory(requirements: list[dict[str, Any]], distributions: list[dict[str, Any]],
                    inspect_status: dict[str, Any], pip_check: dict[str, Any]) -> dict[str, Any]:
    installed = {item["name"]: item for item in distributions}
    expected = {item["name"]: item["version"] for item in requirements}
    edges, markers, unresolved, marker_context, graph_status, parse_issues = dependency_evidence(distributions)
    reachable = set(expected)
    changed = True
    while changed:
        changed = False
        for edge in edges:
            if edge["from"] in reachable and edge["to"] not in reachable:
                reachable.add(edge["to"])
                changed = True
    bootstrap = [{"name": x["name"], "version": x["version"]}
                 for x in distributions if x["name"] in BOOTSTRAP_NAMES]
    validation, warnings = [], set()
    for name, version in sorted(expected.items()):
        actual = installed.get(name)
        actual_version = actual["version"] if actual else None
        if actual is None:
            warnings.add("DIRECT_REQUIREMENT_NOT_INSTALLED")
        elif actual_version != version:
            warnings.add("DIRECT_REQUIREMENT_VERSION_DRIFT")
        elif inspect_status.get("supported") and not actual["requested"]:
            warnings.add("DIRECTNESS_NOT_CONFIRMED_BY_PIP_INSPECT")
        validation.append({"name": name, "expected_version": version,
                           "installed_version": actual_version, "role": "validation_direct"})
    for item in distributions:
        name = item["name"]
        if name in BOOTSTRAP_NAMES or name in expected:
            continue
        role = "validation_transitive" if name in reachable else "unexpected_validation_distribution"
        if role == "unexpected_validation_distribution":
            warnings.add("UNEXPECTED_UNREACHABLE_VALIDATION_DISTRIBUTION")
        if item["requested"]:
            role = "unexpected_requested_distribution"
            warnings.add("UNEXPECTED_REQUESTED_DISTRIBUTION")
        validation.append({"name": name, "installed_version": item["version"], "role": role})
    if parse_issues:
        warnings.add("DEPENDENCY_METADATA_PARSE_INCOMPLETE")
    if unresolved:
        warnings.add("ACTIVE_DEPENDENCY_NOT_INSTALLED")
    return {
        "direct_requirements": requirements,
        "installed_validation_distributions": sorted(validation, key=lambda x: x["name"]),
        "bootstrap_tooling": bootstrap,
        "dependency_edges": edges,
        "environment_marker_context": marker_context,
        "environment_marker_evidence": markers,
        "unresolved_active_requirements": unresolved,
        "dependency_graph_status": graph_status,
        "dependency_metadata_parse_issue_count": parse_issues,
        "pip_inspect": inspect_status,
        "pip_check": pip_check,
        "inventory_warnings": sorted(warnings),
    }


def unavailable_query(package: str, version: str, source: str, source_url: str,
                      identity: str, failure: str) -> dict[str, Any]:
    result = base_query(package, version, source, source_url, identity)
    set_failure(result, failure)
    return finish_query(result, [], 0, 0, 0, False)


def summarize_counts(queries: list[dict[str, Any]]) -> dict[str, int]:
    counts: dict[str, int] = {}
    for query in queries:
        disposition = query["disposition"]
        counts[disposition] = counts.get(disposition, 0) + 1
    return dict(sorted(counts.items()))


def query_plan(osv_only: bool) -> tuple[str, ...]:
    if osv_only:
        return ("osv",)
    return ("osv", "github_reviewed", "github_unreviewed", "pypi")


def run_diagnostic(requirements_path: Path, source_revision: str,
                   osv_only: bool = False) -> dict[str, Any]:
    if REVISION.fullmatch(source_revision) is None:
        raise DiagnosticError("source_revision_invalid")
    requirements, manifest_sha = read_and_validate_manifest(requirements_path)
    distributions, inspect_status = installed_distributions()
    if not distributions:
        raise DiagnosticError("installed_distribution_inventory_unavailable")
    inventory = build_inventory(requirements, distributions, inspect_status, pip_check_result())
    expected_versions = {item["name"]: item["version"] for item in requirements}
    installed_versions = {
        item["name"]: item.get("installed_version")
        for item in inventory["installed_validation_distributions"]
        if item.get("role") == "validation_direct"
    }
    if installed_versions != expected_versions:
        raise DiagnosticError("installed_validation_versions_mismatch")

    packages = [{"name": item["name"], "version": item["version"]} for item in requirements]
    budget = QueryBudget(time.monotonic() + MAX_QUERY_SECONDS)
    queries = []
    for coordinate in packages:
        name, version = coordinate["name"], coordinate["version"]
        try:
            normalize_name(name)
        except ValueError:
            for source in query_plan(osv_only):
                if source == "osv":
                    queries.append(unavailable_query(name, version, "OSV", OSV_URL,
                                                     "invalid coordinate", "INVALID_COORDINATE"))
                elif source == "github_reviewed":
                    queries.append(unavailable_query(name, version, "GitHub Advisory Database (reviewed)",
                                                     GITHUB_URL, "invalid coordinate", "INVALID_COORDINATE"))
                elif source == "github_unreviewed":
                    queries.append(unavailable_query(name, version, "GitHub Advisory Database (unreviewed)",
                                                     GITHUB_URL, "invalid coordinate", "INVALID_COORDINATE"))
                else:
                    queries.append(unavailable_query(name, version, "PyPI", PYPI_ROOT,
                                                     "invalid coordinate", "INVALID_COORDINATE"))
            continue
        for source in query_plan(osv_only):
            if source == "osv":
                queries.append(query_osv(name, version, budget))
            elif source == "github_reviewed":
                queries.append(query_github(name, version, "reviewed", budget))
            elif source == "github_unreviewed":
                queries.append(query_github(name, version, "unreviewed", budget))
            else:
                queries.append(query_pypi(name, version, budget))

    coverage_limitations = [
        "Checked-source results do not cover unknown vulnerabilities or every advisory database.",
        "No result establishes package-index compromise, artifact integrity, exploitability, or repository-specific runtime applicability.",
    ]
    if osv_only:
        coverage_limitations.append(
            "This recovery execution queried OSV only; GitHub Advisory Database and PyPI were not queried."
        )
    else:
        coverage_limitations.append(
            "PyPI release metadata is source-specific and is not a substitute for OSV or GitHub Advisory Database coverage."
        )
    return {
        "assessment": {
            "repository": "github.com/AliMoharramy/gh-reviewproof",
            "source_revision": source_revision,
            "assessment_timestamp_utc": utc_now(),
            "advisory_query_scope": "osv_only" if osv_only else "all_configured_sources",
            "runner_os": platform.system(),
            "runner_architecture": platform.machine(),
            "python_implementation": platform.python_implementation(),
            "python_version": platform.python_version(),
            "requirements_manifest": requirements_path.as_posix(),
            "requirements_manifest_sha256": manifest_sha,
            "http_timeout_seconds": HTTP_TIMEOUT_SECONDS,
            "max_response_bytes": MAX_RESPONSE_BYTES,
            "max_pages_per_query": MAX_PAGES,
            "max_http_requests": MAX_HTTP_REQUESTS,
            "query_time_budget_seconds": MAX_QUERY_SECONDS,
            "http_requests_used": budget.requests_used,
        },
        "dependency_inventory": inventory,
        "queries": queries,
        "query_disposition_counts": summarize_counts(queries),
        "coverage_limitations": coverage_limitations,
        "private_reporting": "Unconfirmed; no sensitive repository-specific applicability analysis was emitted.",
        "artifact_integrity": "Separate owner-controlled scope tracked by issue #55; not assessed.",
    }


def _self_test() -> None:
    assert normalize_name("JsonSchema_Specifications") == "jsonschema-specifications"
    payload = build_osv_payload("attrs", "26.1.0")
    assert payload == {"package": {"name": "attrs", "ecosystem": "PyPI"}, "version": "26.1.0"}
    params = urllib.parse.parse_qs(urllib.parse.urlsplit(
        build_github_url("attrs", "26.1.0", "unreviewed")).query)
    assert params == {"ecosystem": ["pip"], "affects": ["attrs@26.1.0"],
                      "type": ["unreviewed"], "per_page": ["30"]}
    assert build_pypi_url("attrs", "26.1.0") == "https://pypi.org/pypi/attrs/26.1.0/json"
    fake_osv = {
        "id": "OSV-TEST-1", "aliases": ["GHSA-test-1234-5678"],
        "affected": [{"package": {"name": "attrs", "ecosystem": "PyPI"},
                      "ranges": [{"type": "ECOSYSTEM", "events": [
                          {"introduced": "1.0"}, {"fixed": "26.1.1"}]}]}],
        "details": "SYNTHETIC_PRIVATE_DETAIL_SENTINEL",
    }
    summary, active, withdrawn = summarize_osv_record(fake_osv, "attrs")
    assert active and not withdrawn and summary["fixed_versions"] == ["26.1.1"]
    assert "SYNTHETIC_PRIVATE_DETAIL_SENTINEL" not in json.dumps(summary)
    pypi_record = {"id": "PYSEC-TEST-1", "aliases": ["CVE-2099-0001"],
                   "fixed_in": ["2.0"], "withdrawn": "2099-01-01T00:00:00Z",
                   "details": "SYNTHETIC_PRIVATE_DETAIL_SENTINEL"}
    pypi_summary, pypi_active, pypi_withdrawn = summarize_pypi_record(pypi_record, "2.0")
    assert not pypi_active and pypi_withdrawn and pypi_summary["withdrawn_status"] == "withdrawn"
    assert "SYNTHETIC_PRIVATE_DETAIL_SENTINEL" not in json.dumps(pypi_summary)
    gh_record = {
        "ghsa_id": "GHSA-test-1234-5678", "type": "reviewed", "withdrawn_at": None,
        "identifiers": [{"type": "CVE", "value": "CVE-2099-0002"}],
        "vulnerabilities": [{"package": {"ecosystem": "pip", "name": "attrs"},
                             "vulnerable_version_range": "< 2.0",
                             "first_patched_version": "2.0"}],
        "summary": "SYNTHETIC_PRIVATE_DETAIL_SENTINEL",
    }
    gh_summary, gh_active, gh_withdrawn = summarize_github_record(gh_record, "attrs", "reviewed")
    assert gh_active and not gh_withdrawn and gh_summary["fixed_versions"] == ["2.0"]
    assert "SYNTHETIC_PRIVATE_DETAIL_SENTINEL" not in json.dumps(gh_summary)
    link = '<https://api.github.com/advisories?ecosystem=pip&affects=attrs%4026.1.0&type=reviewed&per_page=30&after=cursor>; rel="next"'
    next_url = extract_next_link(link)
    assert validate_github_next_url(next_url, "attrs", "26.1.0", "reviewed") == next_url
    assert validate_github_next_url("https://evil.example/advisories?ecosystem=pip", "attrs",
                                    "26.1.0", "reviewed") is None
    assert extract_next_link('<https://api.github.com/advisories>; rel="next') == "__invalid_pagination_link__"
    assert pagination_decision(1, 5, "token-a", set()) == (True, None)
    assert pagination_decision(5, 5, "token-a", set()) == (False, "INCOMPLETE_PAGINATION")
    assert pagination_decision(2, 5, "token-a", {"token-a"}) == (False, "INCOMPLETE_PAGINATION")
    assert QueryBudget(time.monotonic() - 1).consume() == "GLOBAL_TIME_BUDGET_EXHAUSTED"
    assert classify_failure(urllib.error.URLError(socket.gaierror("synthetic"))) == "DNS_FAILURE"
    assert classify_failure(socket.timeout("synthetic")) == "CONNECTION_TIMEOUT"
    assert classify_failure(urllib.error.HTTPError(OSV_URL, 429, "synthetic", {}, None)) == "RATE_LIMITED"
    assert classify_failure(urllib.error.HTTPError(OSV_URL, 302, "synthetic", {}, None)) == "UNEXPECTED_REDIRECT"
    assert decode_json(HTTPResult(200, "application/json", None, b"{bad", None))[1] == "MALFORMED_RESPONSE"

    class FakeResponse:
        def __init__(self, body: bytes = b"{}", headers: dict[str, str] | None = None,
                     status: int = 200) -> None:
            self.status = status
            self.headers = headers or {"Content-Type": "application/json"}
            self.body = body
        def read(self, size: int) -> bytes:
            return self.body[:size]
        def __enter__(self) -> "FakeResponse":
            return self
        def __exit__(self, *args: Any) -> None:
            return None

    class FakeOpener:
        def __init__(self, responses: list[Any] | None = None) -> None:
            self.timeout_seen: float | None = None
            self.request_seen: Any = None
            self.requests: list[Any] = []
            self.responses = list(responses or [])
        def open(self, request: Any, timeout: float) -> FakeResponse:
            self.timeout_seen, self.request_seen = timeout, request
            self.requests.append(request)
            if self.responses:
                response = self.responses.pop(0)
                if isinstance(response, BaseException):
                    raise response
                return response
            return FakeResponse()

    def json_response(value: Any, headers: dict[str, str] | None = None) -> FakeResponse:
        response_headers = {"Content-Type": "application/json"}
        if headers:
            response_headers.update(headers)
        return FakeResponse(json.dumps(value).encode("utf-8"), response_headers)

    def query_osv_synthetic(responses: list[Any],
                            budget: QueryBudget | None = None) -> tuple[dict[str, Any], FakeOpener]:
        fake_opener = FakeOpener(responses)
        result = query_osv("attrs", "26.1.0",
                           budget or QueryBudget(time.monotonic() + 30), fake_opener)
        return result, fake_opener

    def assert_unavailable(result: dict[str, Any]) -> None:
        assert result["disposition"] == "CHECK_UNAVAILABLE"
        assert result["disposition"] != "NO_KNOWN_MATCH_IN_CHECKED_SOURCES"

    assert query_plan(True) == ("osv",)
    assert query_plan(False) == ("osv", "github_reviewed", "github_unreviewed", "pypi")

    empty_object, empty_object_opener = query_osv_synthetic([json_response({})])
    assert empty_object["response_shapes"] == ["empty_object"]
    assert empty_object["coverage"] == "complete" and empty_object["result_count"] == 0
    assert empty_object["disposition"] == "NO_KNOWN_MATCH_IN_CHECKED_SOURCES"
    assert len(empty_object_opener.requests) == 1

    explicit_empty, _ = query_osv_synthetic([json_response({"vulns": []})])
    assert explicit_empty["response_shapes"] == ["explicit_empty_vulns_list"]
    assert explicit_empty["coverage"] == "complete"
    assert explicit_empty["disposition"] == "NO_KNOWN_MATCH_IN_CHECKED_SOURCES"

    token_then_empty, token_then_empty_opener = query_osv_synthetic([
        json_response({"next_page_token": "synthetic-token"}),
        json_response({}),
    ])
    assert token_then_empty["response_shapes"] == ["pagination_token_only", "empty_object"]
    assert token_then_empty["coverage"] == "complete" and token_then_empty["result_count"] == 0
    assert token_then_empty["disposition"] == "NO_KNOWN_MATCH_IN_CHECKED_SOURCES"
    assert len(token_then_empty_opener.requests) == 2
    assert json.loads(token_then_empty_opener.requests[1].data.decode("utf-8"))["page_token"] == "synthetic-token"

    token_then_advisory, token_then_advisory_opener = query_osv_synthetic([
        json_response({"next_page_token": "synthetic-token"}),
        json_response({"vulns": [fake_osv]}),
    ])
    assert token_then_advisory["response_shapes"] == ["pagination_token_only", "nonempty_vulns_list"]
    assert token_then_advisory["coverage"] == "complete" and token_then_advisory["result_count"] == 1
    assert token_then_advisory["disposition"] == "CONFIRMED_APPLICABLE"
    assert len(token_then_advisory_opener.requests) == 2

    explicit_empty_with_token, _ = query_osv_synthetic([
        json_response({"vulns": [], "next_page_token": "synthetic-token"}),
        json_response({"vulns": []}),
    ])
    assert explicit_empty_with_token["response_shapes"] == [
        "explicit_empty_vulns_list_with_pagination", "explicit_empty_vulns_list"
    ]
    assert explicit_empty_with_token["coverage"] == "complete"

    invalid_json, _ = query_osv_synthetic([FakeResponse(b"{")])
    assert invalid_json["response_shapes"] == ["invalid_json"]
    assert invalid_json["failure_class"] == "MALFORMED_RESPONSE"
    assert_unavailable(invalid_json)

    invalid_top_level, _ = query_osv_synthetic([json_response([])])
    assert invalid_top_level["response_shapes"] == ["invalid_top_level_type"]
    assert invalid_top_level["failure_class"] == "MALFORMED_RESPONSE"
    assert_unavailable(invalid_top_level)

    unsupported_object, _ = query_osv_synthetic([json_response({"unexpected": "synthetic"})])
    assert unsupported_object["response_shapes"] == ["unsupported_object_shape"]
    assert_unavailable(unsupported_object)

    invalid_vulns, _ = query_osv_synthetic([json_response({"vulns": {}})])
    assert invalid_vulns["response_shapes"] == ["invalid_vulns_type"]
    assert invalid_vulns["failure_class"] == "MALFORMED_RESPONSE"
    assert_unavailable(invalid_vulns)

    invalid_record, _ = query_osv_synthetic([json_response({"vulns": ["not-an-advisory"]})])
    assert invalid_record["response_shapes"] == ["invalid_advisory_records"]
    assert invalid_record["failure_class"] == "MALFORMED_RESPONSE"
    assert_unavailable(invalid_record)

    for bad_token in (None, "", "bad token", "bad!", "x" * 2049, 7, []):
        invalid_token, _ = query_osv_synthetic([json_response({"next_page_token": bad_token})])
        assert invalid_token["response_shapes"] == ["invalid_pagination_token"]
        assert invalid_token["failure_class"] == "MALFORMED_RESPONSE"
        assert_unavailable(invalid_token)

    repeated_token, repeated_token_opener = query_osv_synthetic([
        json_response({"next_page_token": "same-token"}),
        json_response({"next_page_token": "same-token"}),
    ])
    assert repeated_token["coverage"] == "incomplete_pagination"
    assert repeated_token["failure_class"] == "INCOMPLETE_PAGINATION"
    assert_unavailable(repeated_token)
    assert len(repeated_token_opener.requests) == 2

    page_limited_osv, page_limited_osv_opener = query_osv_synthetic([
        json_response({"next_page_token": f"page-{n}"})
        for n in range(MAX_PAGES)
    ])
    assert page_limited_osv["coverage"] == "incomplete_pagination"
    assert page_limited_osv["failure_class"] == "INCOMPLETE_PAGINATION"
    assert_unavailable(page_limited_osv)
    assert len(page_limited_osv_opener.requests) == MAX_PAGES

    matching_without_withdrawn = dict(fake_osv)
    summary, active, withdrawn = summarize_osv_record(matching_without_withdrawn, "attrs")
    assert active and not withdrawn and summary["withdrawn_status"] == "not_withdrawn"
    valid_timestamp = dict(fake_osv)
    valid_timestamp["withdrawn"] = "2024-02-29T23:59:59.125Z"
    assert valid_osv_records([valid_timestamp])
    withdrawn_summary, withdrawn_active, withdrawn_flag = summarize_osv_record(valid_timestamp, "attrs")
    assert not withdrawn_active and withdrawn_flag
    assert withdrawn_summary["withdrawn_status"] == "withdrawn"

    for bad_withdrawn in (None, 7, [], "", "not-a-timestamp", "2024-02-30T00:00:00Z",
                          "2024-01-01T00:00:00+00:00"):
        bad_record = dict(fake_osv)
        bad_record["withdrawn"] = bad_withdrawn
        assert not valid_osv_records([bad_record])
        bad_result, _ = query_osv_synthetic([json_response({"vulns": [bad_record]})])
        assert bad_result["response_shapes"] == ["invalid_advisory_records"]
        assert bad_result["failure_class"] == "MALFORMED_RESPONSE"
        assert_unavailable(bad_result)

    withdrawn_result, _ = query_osv_synthetic([
        json_response({"vulns": [valid_timestamp]})
    ])
    assert withdrawn_result["disposition"] == "NOT_APPLICABLE_WITH_EVIDENCE"
    assert withdrawn_result["coverage"] == "complete"

    unrelated_record = {
        "id": "OSV-TEST-OTHER",
        "affected": [{"package": {"name": "other-package", "ecosystem": "PyPI"}}],
    }
    unrelated_result, _ = query_osv_synthetic([
        json_response({"vulns": [unrelated_record]})
    ])
    assert unrelated_result["disposition"] == "INSUFFICIENT_EVIDENCE"
    assert unrelated_result["disposition"] != "NO_KNOWN_MATCH_IN_CHECKED_SOURCES"
    unrelated_withdrawn = dict(unrelated_record)
    unrelated_withdrawn["withdrawn"] = "2024-02-29T23:59:59Z"
    unrelated_withdrawn_result, _ = query_osv_synthetic([
        json_response({"vulns": [unrelated_withdrawn]})
    ])
    assert unrelated_withdrawn_result["disposition"] == "INSUFFICIENT_EVIDENCE"
    assert unrelated_withdrawn_result["advisories"][0]["withdrawn_status"] == "withdrawn"

    boundary_cases = [
        ([urllib.error.HTTPError(OSV_URL, 503, "synthetic", {}, None)], "HTTP_FAILURE"),
        ([urllib.error.URLError(socket.gaierror("synthetic"))], "DNS_FAILURE"),
        ([socket.timeout("synthetic")], "CONNECTION_TIMEOUT"),
        ([urllib.error.HTTPError(OSV_URL, 302, "synthetic", {}, None)], "UNEXPECTED_REDIRECT"),
    ]
    for responses, expected_failure in boundary_cases:
        failure_result, failure_opener = query_osv_synthetic(responses)
        assert failure_result["failure_class"] == expected_failure
        assert_unavailable(failure_result)
        assert len(failure_opener.requests) == 1

    invalid_content_type, _ = query_osv_synthetic([
        FakeResponse(b"{}", {"Content-Type": "text/plain"})
    ])
    assert invalid_content_type["response_shapes"] == ["invalid_content_type"]
    assert_unavailable(invalid_content_type)

    oversized, oversized_opener = query_osv_synthetic([
        FakeResponse(b"x" * (MAX_RESPONSE_BYTES + 1))
    ])
    assert oversized["failure_class"] == "RESPONSE_TOO_LARGE"
    assert_unavailable(oversized)
    assert len(oversized_opener.requests) == 1

    expired_budget, expired_budget_opener = query_osv_synthetic(
        [], QueryBudget(time.monotonic() - 1)
    )
    assert expired_budget["failure_class"] == "GLOBAL_TIME_BUDGET_EXHAUSTED"
    assert_unavailable(expired_budget)
    assert len(expired_budget_opener.requests) == 0

    opener = FakeOpener()
    response = request_json(OSV_URL, "POST", payload, opener)
    assert response.status == 200 and opener.timeout_seen == HTTP_TIMEOUT_SECONDS
    assert opener.request_seen.get_header("Authorization") is None

    osv_paged = FakeOpener([
        json_response({"vulns": [fake_osv], "next_page_token": "synthetic-page"}),
        json_response({"vulns": []}),
    ])
    osv_result = query_osv("attrs", "26.1.0", QueryBudget(time.monotonic() + 30), osv_paged)
    assert osv_result["coverage"] == "complete" and osv_result["result_count"] == 1
    assert osv_result["disposition"] == "CONFIRMED_APPLICABLE" and len(osv_paged.requests) == 2
    first_body = json.loads(osv_paged.requests[0].data.decode("utf-8"))
    second_body = json.loads(osv_paged.requests[1].data.decode("utf-8"))
    assert first_body["version"] == "26.1.0" and "page_token" not in first_body
    assert second_body["page_token"] == "synthetic-page"
    assert "SYNTHETIC_PRIVATE_DETAIL_SENTINEL" not in json.dumps(osv_result)

    gh_link = '<https://api.github.com/advisories?ecosystem=pip&affects=attrs%4026.1.0&type=reviewed&per_page=30&after=cursor>; rel="next"'
    gh_paged = FakeOpener([
        json_response([gh_record], {"Link": gh_link}),
        json_response([]),
    ])
    gh_result = query_github("attrs", "26.1.0", "reviewed",
                             QueryBudget(time.monotonic() + 30), gh_paged)
    assert gh_result["coverage"] == "complete" and gh_result["result_count"] == 1
    assert gh_result["disposition"] == "CONFIRMED_APPLICABLE" and len(gh_paged.requests) == 2

    pypi_body = {"info": {"name": "attrs", "version": "26.1.0"},
                 "vulnerabilities": [{"id": "PYSEC-TEST-2", "aliases": [],
                                      "fixed_in": ["26.1.1"], "withdrawn": None}]}
    pypi_opener = FakeOpener([json_response(pypi_body)])
    pypi_result = query_pypi("attrs", "26.1.0", QueryBudget(time.monotonic() + 30), pypi_opener)
    assert pypi_result["coverage"] == "complete" and pypi_result["result_count"] == 1
    assert pypi_result["disposition"] == "CONFIRMED_APPLICABLE"
    assert pypi_result["advisories"][0]["affected_versions"] == ["26.1.0"]

    page_limited = FakeOpener([
        json_response({"vulns": [], "next_page_token": f"page-{n}"})
        for n in range(MAX_PAGES)
    ])
    limited_result = query_osv("attrs", "26.1.0", QueryBudget(time.monotonic() + 30), page_limited)
    assert limited_result["coverage"] == "incomplete_pagination"
    assert limited_result["failure_class"] == "INCOMPLETE_PAGINATION"
    assert len(page_limited.requests) == MAX_PAGES

    timeout_opener = FakeOpener([socket.timeout("synthetic")])
    timeout_result = request_json(OSV_URL, "POST", payload, timeout_opener)
    assert timeout_result.failure_class == "CONNECTION_TIMEOUT"
    assert len(timeout_opener.requests) == 1
    large_opener = FakeOpener([FakeResponse(b"x" * (MAX_RESPONSE_BYTES + 1))])
    assert request_json(OSV_URL, opener=large_opener).failure_class == "RESPONSE_TOO_LARGE"

    output = json.dumps({"osv": summary, "pypi": pypi_summary, "github": gh_summary})
    assert "SYNTHETIC_PRIVATE_DETAIL_SENTINEL" not in output


def main() -> int:
    parser = argparse.ArgumentParser(description="Run a sanitized exact-version advisory diagnostic.")
    parser.add_argument("--self-test", action="store_true")
    parser.add_argument("--verify-manifest", action="store_true")
    execution = parser.add_mutually_exclusive_group()
    execution.add_argument("--run", action="store_true")
    execution.add_argument("--run-osv-only", action="store_true")
    parser.add_argument("--requirements", default="validation/requirements-ci.txt")
    parser.add_argument("--source-revision", default="")
    args = parser.parse_args()
    try:
        if args.self_test:
            _self_test()
            print(json.dumps({
                "static_synthetic_checks": "passed",
                "osv_response_shape_regressions": "passed",
                "osv_withdrawn_field_regressions": "passed",
                "osv_fail_closed_regressions": "passed",
            }, sort_keys=True))
            return 0
        if args.verify_manifest:
            pins, digest = read_and_validate_manifest(Path(args.requirements))
            print(json.dumps({"manifest_sha256": digest, "verified_direct_pin_count": len(pins)},
                             sort_keys=True))
            return 0
        if args.run:
            print(json.dumps(run_diagnostic(Path(args.requirements), args.source_revision),
                             indent=2, sort_keys=True, ensure_ascii=True))
            return 0
        if args.run_osv_only:
            print(json.dumps(run_diagnostic(Path(args.requirements), args.source_revision,
                                            osv_only=True),
                             indent=2, sort_keys=True, ensure_ascii=True))
            return 0
        print(json.dumps({"error": "select_self_test_manifest_check_or_run"}, sort_keys=True))
        return 2
    except DiagnosticError as exc:
        allowed = {"manifest_unavailable", "manifest_encoding_invalid",
                   "manifest_line_not_exact_pin", "manifest_duplicate_pin",
                   "manifest_does_not_match_authorized_inventory",
                   "source_revision_invalid", "installed_distribution_inventory_unavailable",
                   "installed_validation_versions_mismatch"}
        code = str(exc) if str(exc) in allowed else "diagnostic_preflight_failed"
        print(json.dumps({"error": code}, sort_keys=True))
        return 2
    except Exception:
        print(json.dumps({"error": "diagnostic_internal_failure"}, sort_keys=True))
        return 2


if __name__ == "__main__":
    raise SystemExit(main())
