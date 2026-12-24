#!/usr/bin/env python3
"""Validate an existing GitHub release and its checked-out source tag."""
import argparse
import json
import os
from pathlib import Path
import subprocess

from sync_head_catalog import build_release, version_tuple


def metadata(tag, release, revision, overrides=None):
    overrides = overrides or {}
    if not tag.startswith("node-v"):
        raise ValueError("stable release tag must be node-vMAJOR.MINOR.PATCH")
    version = tag.removeprefix("node-v")
    version_tuple(version)
    if release.get("tag_name") != tag or release.get("draft") is not False or release.get("prerelease") is not False:
        raise ValueError("an existing published stable GitHub release is required")
    body = release.get("body") or ""
    markers = {}
    for line in body.splitlines():
        key, sep, value = line.partition(":")
        if sep and key.strip() in ("from_versions", "min_head"):
            if key.strip() in markers:
                raise ValueError("duplicate release metadata marker")
            markers[key.strip()] = value.strip()
    args = argparse.Namespace(version=version, hash=revision, digest="sha256:" + "0" * 64,
                              from_versions=overrides.get("from_versions") or markers.get("from_versions", ""),
                              min_head=overrides.get("min_head") or markers.get("min_head", ""),
                              published_at=release.get("published_at") or "", notes=body)
    record = build_release(args)
    record.pop("image")
    return record


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--tag", required=True)
    parser.add_argument("--release-json", type=Path, required=True)
    args = parser.parse_args()
    revision = subprocess.check_output(["git", "rev-parse", "HEAD"], text=True).strip()
    tagged = subprocess.check_output(["git", "rev-parse", f"refs/tags/{args.tag}^{{commit}}"], text=True).strip()
    if revision != tagged:
        raise ValueError("checkout does not match the release tag")
    record = metadata(args.tag, json.loads(args.release_json.read_text()), revision,
                      {key: os.environ.get("INPUT_" + key.upper(), "") for key in ("from_versions", "min_head")})
    Path("release.json").write_text(json.dumps(record, ensure_ascii=False) + "\n")
    with open(os.environ["GITHUB_ENV"], "a") as output:
        output.write(f"NODE_VERSION={record['version']}\nNODE_REVISION={revision}\n")


if __name__ == "__main__":
    main()
