import importlib.util
import json
from pathlib import Path
import tempfile
import unittest

spec = importlib.util.spec_from_file_location("sync", Path(__file__).with_name("sync_head_catalog.py"))
sync = importlib.util.module_from_spec(spec)
spec.loader.exec_module(sync)


class SyncCatalogTests(unittest.TestCase):
    def release(self, version="0.4.2", digest="a"):
        return sync.build_release(type("Args", (), {
            "version": version, "hash": "abcdef1", "digest": "sha256:" + digest * 64,
            "from_versions": "0.4.1,0.4.0", "min_head": "0.4.2",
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


if __name__ == "__main__":
    unittest.main()
