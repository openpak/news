# SPDX-License-Identifier: AGPL-3.0-only
import json
import struct
import tempfile
import unittest
from pathlib import Path

import festpack as pack


class PackTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.out = self.root / "stage"
        self.src = self.root / "src"
        self.table = self.root / "table"
        self.table.write_bytes(b"0123456789abcdef" * 16)
        self.plan = Path(__file__).with_name("example.json")
        for part in pack.ROLES:
            folder = self.src / part / "nested"
            folder.mkdir(parents=True)
            (folder / "a").write_bytes(part.encode())
            (folder / "b").write_bytes(b"second")
        self.args = (self.plan, self.src, self.table, self.out)
        self.revision = pack.run("build", *self.args)
        self.public = self.out / "datasets" / pack.TITLE
        self.secret = self.out / "private/npln.json"

    def test_iv_and_archive(self):
        self.assertEqual(
            pack.filename_iv("opak-test.pack.zs", self.table.read_bytes()).hex(),
            "dd9f65f036b9b9295a58de18fb37f81a",
        )
        data = pack.archive(self.src / "base")
        self.assertEqual(data[:4], b"SARC")
        size, start = struct.unpack_from("<II", data, 8)
        self.assertEqual(size, len(data))
        self.assertEqual(data[20:24], b"SFAT")
        self.assertEqual(data[64:68], b"SFNT")
        for i, expected in enumerate([b"base", b"second"]):
            _, attr, lo, hi = struct.unpack_from("<4I", data, 32 + 16 * i)
            self.assertEqual(
                data[72 + 4 * (attr & 0xFFFFFF) :].split(b"\0")[0],
                (b"nested/a", b"nested/b")[i],
            )
            self.assertEqual(data[start + lo : start + hi], expected)

    def test_handoff(self):
        self.assertEqual(pack.run("verify", *self.args), self.revision)
        manifest = json.loads((self.public / "manifest.json").read_bytes())
        self.assertEqual(len(manifest["files"]), 24)
        keys = json.loads(self.secret.read_bytes())["keys"]
        self.assertEqual(len(set(keys.values())), 6)
        for f in self.out.rglob("*"):
            if f.is_file() and f != self.secret:
                for key in keys.values():
                    self.assertNotIn(key.encode(), f.read_bytes())
        self.assertEqual(self.secret.stat().st_mode & 0o777, 0o600)
        plan = json.loads((self.out / "pakka.json").read_bytes())
        self.assertEqual(plan.pop("game"), "s3")
        plan["open"] = plan.pop("announce")
        self.assertEqual(plan, json.loads((self.out / "schedule.json").read_bytes()))

    def test_mutations(self):
        for file in (
            "ap-default/base.pack.zs.enc",
            "eu-default/wb.pack.zs.enc",
            "us-default/summary.yml",
        ):
            p = self.public / "files" / file
            data = p.read_bytes()
            for offset in (0, -1):
                bad = bytearray(data)
                bad[offset] ^= 1
                p.write_bytes(bad)
                with self.assertRaises((ValueError, pack.zstd.ZstdError)):
                    pack.run("verify", *self.args)
            p.write_bytes(data)
        obj = json.loads(self.secret.read_bytes())
        obj["keys"]["notice_key"] = "0" * 32
        self.secret.write_bytes(pack.encode(obj))
        with self.assertRaises((ValueError, pack.zstd.ZstdError)):
            pack.run("verify", *self.args)

    def test_fail_closed(self):
        with self.assertRaises(FileExistsError):
            pack.run("build", *self.args)
        self.secret.chmod(0o644)
        with self.assertRaises(ValueError):
            pack.run("verify", *self.args)
        self.secret.chmod(0o600)
        (self.public / "extra").write_bytes(b"unexpected")
        with self.assertRaises(ValueError):
            pack.run("verify", *self.args)
        other = self.root / "other"
        (self.src / "wc" / "bad").symlink_to(self.table)
        with self.assertRaises(ValueError):
            pack.run("build", *self.args[:-1], other)
        self.assertFalse(other.exists())

    def test_bad_schedule(self):
        for field, value in (
            ("id", "../bad"),
            ("open", "2031-01-01T00:00:00Z"),
            ("teams", ["a", "A", "b"]),
            ("keys", {}),
            ("regions", ["ap"]),
        ):
            plan = json.loads(self.plan.read_bytes())
            plan[field] = value
            p = self.root / "bad.json"
            p.write_bytes(pack.encode(plan))
            with self.assertRaises(ValueError):
                pack.load_plan(p)

    def test_result_key_and_source_drift(self):
        original = self.secret.read_bytes()
        obj = json.loads(original)
        obj["keys"][pack.RESULT] = "0" * 32
        self.secret.write_bytes(pack.encode(obj))
        with self.assertRaises(ValueError):
            pack.run("verify", *self.args)
        self.secret.write_bytes(original)
        (self.src / "bh/nested/b").write_bytes(b"edited")
        with self.assertRaises(ValueError):
            pack.run("verify", *self.args)
