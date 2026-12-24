#!/usr/bin/env python3
"""Add one immutable Node release to the Head-owned catalog."""
import argparse
from datetime import datetime
import json
from pathlib import Path
import re

VERSION = re.compile(r"^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$")
DIGEST = re.compile(r"^sha256:[0-9a-f]{64}$")
HASH = re.compile(r"^[A-Za-z0-9._-]{7,100}$")


def version_tuple(value):
    if not isinstance(value, str) or not VERSION.fullmatch(value):
        raise ValueError("version must be numeric MAJOR.MINOR.PATCH")
    parts = tuple(int(part) for part in value.split("."))
    if max(parts) > 2**32 - 1:
        raise ValueError("version component too large")
    return parts


def parse_sources(value):
    sources = [item.strip() for item in value.split(",") if item.strip()]
    if not sources:
        raise ValueError("at least one explicit source version is required")
    for source in sources:
        if len(source) > 100 or any(c in source for c in "\r\n\x00"):
            raise ValueError("invalid source version")
    if len(set(sources)) != len(sources):
        raise ValueError("duplicate source version")
    return sources


def build_release(args):
    version_tuple(args.version)
    if not HASH.fullmatch(args.hash):
        raise ValueError("invalid build hash")
    if not DIGEST.fullmatch(args.digest):
        raise ValueError("invalid image digest")
    if version_tuple(args.min_head) < (0, 4, 3):
        raise ValueError("new standalone Node releases require min_head >= 0.4.3")
    sources = parse_sources(args.from_versions)
    published = datetime.fromisoformat(args.published_at.replace("Z", "+00:00"))
    if published.tzinfo is None or published.utcoffset() is None:
        raise ValueError("published_at must include a timezone")
    return {
        "version": args.version,
        "hash": args.hash,
        "image": "docker.io/nodokaqwq/enb-node@" + args.digest,
        "platform": "linux/amd64",
        "channel": "stable",
        "deprecated": False,
        "line": "gpl",
        "license": "GPL-3.0",
        "installable": True,
        "source_tag": "node-v" + args.version,
        "rollback": "restore-nodemgt-v1",
        "from_versions": sources,
        "min_head": args.min_head,
        "published_at": args.published_at,
        "notes": args.notes,
    }


def sync(path, release):
    catalog = json.loads(path.read_text())
    if catalog.get("schema") != 1 or catalog.get("component") != "node" or not isinstance(catalog.get("releases"), list):
        raise ValueError("invalid Head Node catalog")
    for existing in catalog["releases"]:
        if existing.get("version") != release["version"]:
            continue
        if existing == release:
            return False
        raise ValueError("Node version already exists with different release metadata")
    target = version_tuple(release["version"])
    if any(version_tuple(existing["version"]) >= target for existing in catalog["releases"]):
        raise ValueError("Node versions must be strictly increasing")
    catalog["releases"].insert(0, release)
    temporary = path.with_suffix(path.suffix + ".tmp")
    temporary.write_text(json.dumps(catalog, ensure_ascii=False, indent=2) + "\n")
    temporary.replace(path)
    return True


def head_contract(root, release):
    """Use the Head-owned validator; never maintain a second schema copy."""
    if version_tuple(release["min_head"]) < (0, 4, 3):
        raise ValueError("new standalone Node releases require min_head >= 0.4.3")
    import importlib.util
    spec = importlib.util.spec_from_file_location("head_release", root / "scripts/release.py")
    validator = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(validator)
    catalogs = {name: json.loads((root / "releases" / f"{name}-stable.json").read_text())
                for name in ("head", "node")}
    for name, catalog in catalogs.items():
        validator.validate(catalog, name)
    active_heads = [version_tuple(item["version"]) for item in catalogs["head"]["releases"]
                    if not item.get("prerelease") and not item.get("deprecated")]
    if not active_heads or version_tuple(release["min_head"]) > max(active_heads):
        raise ValueError("min_head must refer to an already published stable Head")
    candidate = json.loads(json.dumps(catalogs["node"]))
    existing = next((r for r in candidate["releases"] if r["version"] == release["version"]), None)
    if existing is not None and existing != release:
        raise ValueError("Node version already exists with different release metadata")
    if existing is None:
        if any(version_tuple(r["version"]) >= version_tuple(release["version"]) for r in candidate["releases"]):
            raise ValueError("Node versions must be strictly increasing")
        candidate["releases"].insert(0, release)
    validator.validate(candidate, "node")
    versions = json.loads((root / "releases/versions.json").read_text())
    next_node = version_tuple(release["version"])
    if version_tuple(versions["node"]) <= next_node:
        if next_node[2] == 2**32 - 1:
            raise ValueError("cannot advance Node patch cursor")
        versions["node"] = f"{next_node[0]}.{next_node[1]}.{next_node[2] + 1}"
    validator.validate_versions(versions, dict(catalogs, node=candidate))
    return versions


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--catalog", type=Path, required=True)
    parser.add_argument("--head-root", type=Path, required=True)
    parser.add_argument("--check", action="store_true", help="Validate without changing files")
    parser.add_argument("--version", required=True)
    parser.add_argument("--hash", required=True)
    parser.add_argument("--digest", required=True)
    parser.add_argument("--from-versions", required=True)
    parser.add_argument("--min-head", required=True)
    parser.add_argument("--published-at", required=True)
    parser.add_argument("--notes", required=True)
    args = parser.parse_args()
    if args.catalog.resolve() != (args.head_root / "releases/node-stable.json").resolve():
        raise ValueError("catalog must belong to the supplied Head checkout")
    release = build_release(args)
    versions = head_contract(args.head_root, release)
    if args.check:
        print("Head contract valid")
        return
    changed = sync(args.catalog, release)
    versions_path = args.head_root / "releases/versions.json"
    if json.loads(versions_path.read_text()) != versions:
        temporary = versions_path.with_suffix(".json.tmp")
        temporary.write_text(json.dumps(versions, indent=2) + "\n")
        temporary.replace(versions_path)
        changed = True
    print("updated" if changed else "already synchronized")


if __name__ == "__main__":
    main()
