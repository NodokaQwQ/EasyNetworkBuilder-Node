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
    return tuple(int(part) for part in value.split("."))


def parse_sources(value):
    sources = [item.strip() for item in value.split(",") if item.strip()]
    if not sources:
        raise ValueError("at least one explicit source version is required")
    for source in sources:
        if len(source) > 100:
            raise ValueError("source version is too long")
    if len(set(sources)) != len(sources):
        raise ValueError("duplicate source version")
    return sources


def build_release(args):
    version_tuple(args.version)
    if not HASH.fullmatch(args.hash):
        raise ValueError("invalid build hash")
    if not DIGEST.fullmatch(args.digest):
        raise ValueError("invalid image digest")
    version_tuple(args.min_head)
    sources = parse_sources(args.from_versions)
    datetime.fromisoformat(args.published_at.replace("Z", "+00:00"))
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
        if existing.get("hash") == release["hash"] and existing.get("image") == release["image"]:
            return False
        raise ValueError("Node version already exists with different release identity")
    target = version_tuple(release["version"])
    if any(version_tuple(existing["version"]) >= target for existing in catalog["releases"]):
        raise ValueError("Node versions must be strictly increasing")
    catalog["releases"].insert(0, release)
    temporary = path.with_suffix(path.suffix + ".tmp")
    temporary.write_text(json.dumps(catalog, ensure_ascii=False, indent=2) + "\n")
    temporary.replace(path)
    return True


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--catalog", type=Path, required=True)
    parser.add_argument("--version", required=True)
    parser.add_argument("--hash", required=True)
    parser.add_argument("--digest", required=True)
    parser.add_argument("--from-versions", required=True)
    parser.add_argument("--min-head", required=True)
    parser.add_argument("--published-at", required=True)
    parser.add_argument("--notes", required=True)
    args = parser.parse_args()
    changed = sync(args.catalog, build_release(args))
    print("updated" if changed else "already synchronized")


if __name__ == "__main__":
    main()
