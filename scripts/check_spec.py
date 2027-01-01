#!/usr/bin/env python3
"""Validate spec/ consistency and generate docs/capabilities.md (ADR-12)."""
from __future__ import annotations

import json
import sys
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parent.parent
SPEC = ROOT / "spec"


def load(name):
    return yaml.safe_load((SPEC / name).read_text(encoding="utf-8"))


def main():
    errors = []
    schema = json.loads((SPEC / "config.schema.json").read_text(encoding="utf-8"))
    providers = load("providers.yaml")
    caps = load("capabilities.yaml")
    errspec = load("errors.yaml")
    cases = []
    for path in sorted((SPEC / "conformance").glob("*.yaml")):
        doc = yaml.safe_load(path.read_text(encoding="utf-8"))
        cases.extend(doc["cases"])

    cap_names = set(caps["capabilities"])
    provider_names = set(providers["providers"])
    profiles = caps["profiles"]
    code_names = set(errspec["codes"])

    if set(profiles) != provider_names:
        errors.append(f"providers vs profiles mismatch: {provider_names ^ set(profiles)}")
    for name, profile in profiles.items():
        missing = cap_names - set(profile)
        if missing:
            errors.append(f"profile {name} missing capabilities: {sorted(missing)}")
    for name, p in providers["providers"].items():
        if p["capability_profile"] not in profiles:
            errors.append(f"provider {name} references unknown profile {p['capability_profile']}")
    for name, e in errspec["codes"].items():
        if "retryable" not in e:
            errors.append(f"error code {name} missing retryable")

    ids = [c["id"] for c in cases]
    if len(ids) != 66 or len(set(ids)) != 66:
        errors.append(f"expected 66 unique conformance cases, got {len(ids)} / {len(set(ids))}")
    for c in cases:
        for cap in c.get("requires", []):
            if cap not in cap_names:
                errors.append(f"{c['id']} requires unknown capability {cap}")
        for field in ("id", "title", "core", "requires", "steps", "assert", "cleanup"):
            if field not in c:
                errors.append(f"{c['id']} missing field {field}")

    if schema["properties"]["version"]["const"] != 1:
        errors.append("schema version must be 1")
    allowed_providers = set(schema["$defs"]["store"]["properties"]["provider"]["enum"])
    if allowed_providers != provider_names:
        errors.append(f"schema providers mismatch: {allowed_providers ^ provider_names}")

    if errors:
        print("spec validation FAILED:", file=sys.stderr)
        for e in errors:
            print("  -", e, file=sys.stderr)
        return 1

    # ADR-12: generate capability matrix from spec/capabilities.yaml
    bool_caps = [c for c in caps["capabilities"] if c not in ("admin_lifecycle", "admin_cors")]
    lines = [
        "# 能力矩阵（由 spec/capabilities.yaml 自动生成，请勿手改）",
        "",
        "运行时能力 = `declared`（本表）∩ `probed`（OpenDAL 内核声明）。",
        "",
        "| provider | scheme | 状态 | " + " | ".join(bool_caps) + " | 最小分片 | 最大分片 |",
        "| --- | --- | --- | " + " | ".join("---" for _ in bool_caps) + " | --- | --- |",
    ]
    for name, p in providers["providers"].items():
        prof = profiles[name]
        row = [name, p["scheme"], p["status"]] + ["✅" if prof.get(c) else "—" for c in bool_caps]
        row += [str(prof.get("min_part", "-")), str(prof.get("max_part", "-"))]
        lines.append("| " + " | ".join(row) + " |")
    lines += [
        "",
        "## 契约用例统计",
        "",
        f"- 总用例数：{len(cases)}",
        f"- 核心用例（不允许跳过）：{sum(1 for c in cases if c['core'])}",
        f"- 能力门控用例：{sum(1 for c in cases if not c['core'])}",
        f"- 集成环境用例（env=integration）：{sum(1 for c in cases if c['env'] == 'integration')}",
        "",
    ]
    (ROOT / "docs" / "capabilities.md").write_text("\n".join(lines), encoding="utf-8")
    print(f"spec OK: {len(provider_names)} providers, {len(cap_names)} capabilities, {len(cases)} cases; docs/capabilities.md generated")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
