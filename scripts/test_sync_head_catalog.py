import importlib.util
import json
from pathlib import Path
import tempfile
import unittest
from argparse import Namespace
import sys

sys.path.insert(0, str(Path(__file__).parent))
from node_release import metadata

spec = importlib.util.spec_from_file_location("sync", Path(__file__).with_name("sync_head_catalog.py"))
sync = importlib.util.module_from_spec(spec)
spec.loader.exec_module(sync)


class SyncCatalogTests(unittest.TestCase):
    def release(self, version="0.4.2", digest="a"):
        return sync.build_release(type("Args", (), {
            "version": version, "hash": "abcdef1", "digest": "sha256:" + digest * 64,
            "from_versions": "0.4.1,0.4.0", "min_head": "0.4.3",
            "published_at": "2026-12-24T00:00:00Z", "notes": "test release",
        })())

    def test_adds_standalone_node_release_to_head_catalog(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "node-stable.json"
            path.write_text(json.dumps({"schema": 1, "component": "node", "releases": []}))
            self.assertTrue(sync.sync(path, self.release()))
            catalog = json.loads(path.read_text())
            self.assertEqual(catalog["releases"][0]["image"], "docker.io/nodokaqwq/enb-node@sha256:" + "a" * 64)
            self.assertEqual(catalog["releases"][0]["from_versions"], ["0.4.1", "0.4.0"])

    def test_same_release_is_idempotent(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "node-stable.json"
            release = self.release()
            path.write_text(json.dumps({"schema": 1, "component": "node", "releases": [release]}))
            self.assertFalse(sync.sync(path, release))

    def test_rejects_replacement(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "node-stable.json"
            path.write_text(json.dumps({"schema": 1, "component": "node", "releases": [self.release()]}))
            with self.assertRaises(ValueError):
                sync.sync(path, dict(self.release(digest="b"), version="0.4.2"))

    def test_rejects_metadata_mutation_on_retry(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "node-stable.json"
            release = self.release()
            path.write_text(json.dumps({"schema": 1, "component": "node", "releases": [release]}))
            for field, value in (("min_head", "0.4.4"), ("notes", "changed"),
                                 ("from_versions", ["0.4.0"]), ("hash", "fffffff")):
                with self.subTest(field=field), self.assertRaises(ValueError):
                    sync.sync(path, dict(release, **{field: value}))

    def test_rejects_invalid_new_metadata(self):
        valid = self.release()
        args = dict(version=valid["version"], hash=valid["hash"], digest="sha256:" + "a" * 64,
                    from_versions="0.4.1", min_head="0.4.3", published_at=valid["published_at"], notes="test")
        for field, value in (("min_head", "0.4.2"), ("published_at", "2026-12-24T00:00:00"),
                             ("from_versions", "0.4.1\x00"), ("version", "4294967296.0.0"),
                             ("from_versions", "0.4.1,0.4.1")):
            with self.subTest(field=field), self.assertRaises(ValueError):
                sync.build_release(Namespace(**dict(args, **{field: value})))

    def test_tag_release_and_metadata_contract(self):
        release = dict(tag_name="node-v0.4.2", draft=False, prerelease=False,
                       published_at="2026-12-24T00:00:00Z",
                       body="from_versions: 0.4.1\nmin_head: 0.4.3\n")
        result = metadata("node-v0.4.2", release, "a" * 40)
        self.assertEqual(result["hash"], "a" * 40)
        self.assertEqual(result["version"], "0.4.2")
        self.assertNotIn("image", result)
        for tag, changed in (("0.4.2", {}), ("node-v0.4.2", {"draft": True}),
                             ("node-v0.4.2", {"prerelease": True}),
                             ("node-v0.4.2", {"tag_name": "node-v0.4.3"}),
                             ("node-v0.4.2", {"body": "min_head: 0.4.3\n"})):
            with self.subTest(tag=tag, changed=changed), self.assertRaises(ValueError):
                metadata(tag, dict(release, **changed), "a" * 40)

    def test_head_owned_validator_cursor_and_future_head_gate(self):
        # All fixture catalogs stay inside a temporary directory. No Head writes.
        validator_path = Path(__file__).resolve().parents[2] / "EasyNetworkBuilder/scripts/release.py"
        if not validator_path.exists():
            self.skipTest("Head checkout not available for interoperability test")
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "scripts").mkdir()
            (root / "releases").mkdir()
            (root / "scripts/release.py").write_text(validator_path.read_text())
            head = dict(self.release(), version="0.4.3", image="docker.io/nodokaqwq/enb@sha256:" + "b" * 64,
                        rollback="restore-data-v1")
            for field in ("line", "license", "installable", "source_tag", "min_head"):
                head.pop(field)
            node = dict(self.release("0.4.1"), source_tag="node-v0.4.1")
            for name, record in (("head", head), ("node", node)):
                (root / f"releases/{name}-stable.json").write_text(json.dumps(
                    {"schema": 1, "component": name, "releases": [record]}))
            (root / "releases/versions.json").write_text(json.dumps({"head": "0.4.4", "node": "0.4.2"}))
            self.assertEqual(sync.head_contract(root, self.release()), {"head": "0.4.4", "node": "0.4.3"})
            with self.assertRaises(ValueError):
                sync.head_contract(root, dict(self.release(), min_head="0.4.4"))
            self.assertEqual(json.loads((root / "releases/versions.json").read_text())["node"], "0.4.2")


if __name__ == "__main__":
    unittest.main()
