#!/usr/bin/env python3
"""Apply verified release metadata to a Head checkout, or preflight it."""
import argparse
import json
from pathlib import Path
from sync_head_catalog import DIGEST, head_contract, sync


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--head-root", type=Path, required=True)
    parser.add_argument("--metadata", type=Path, default=Path("release.json"))
    parser.add_argument("--digest")
    args = parser.parse_args()
    if args.digest and not DIGEST.fullmatch(args.digest):
        raise ValueError("invalid image digest")
    release = json.loads(args.metadata.read_text())
    # A preflight placeholder is never written to disk or published.
    release["image"] = "docker.io/nodokaqwq/enb-node@" + (args.digest or "sha256:" + "0" * 64)
    if not args.digest:
        current = json.loads((args.head_root / "releases/node-stable.json").read_text())
        existing = next((r for r in current["releases"] if r["version"] == release["version"]), None)
        if existing:
            release["image"] = existing["image"]
    versions = head_contract(args.head_root, release)
    if not args.digest:
        print("Head contract valid; no files changed")
        return
    sync(args.head_root / "releases/node-stable.json", release)
    path = args.head_root / "releases/versions.json"
    if json.loads(path.read_text()) != versions:
        temporary = path.with_suffix(".json.tmp")
        temporary.write_text(json.dumps(versions, indent=2) + "\n")
        temporary.replace(path)


if __name__ == "__main__":
    main()
