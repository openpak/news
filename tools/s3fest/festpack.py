# SPDX-License-Identifier: AGPL-3.0-only
"""Stage an offline Splatoon 3 festival from operator-owned resources."""

import argparse
import hashlib
import itertools
import json
import re
import secrets
import shutil
import struct
import zlib
from datetime import datetime
from pathlib import Path

from compression import zstd
from cryptography.hazmat.primitives.ciphers import Cipher, algorithms, modes

TITLE = "0100c2500fc20000"
REGIONS = ("ap", "eu", "jp", "us")
ROLES = {
    "base": "notice_key",
    "bh": "start_key",
    "wa": "team_alpha_key",
    "wb": "team_bravo_key",
    "wc": "team_charlie_key",
}
RESULT = "result_winning_team_key"
LIMIT = 64 << 20
MASK = 0xFFFFFFFF


def check(ok, message):
    if not ok:
        raise ValueError(message)


def digest(data):
    return hashlib.sha256(data).hexdigest()


def read(path, limit=LIMIT):
    check(not path.is_symlink() and path.is_file(), "expected a regular file")
    with path.open("rb") as f:
        data = f.read(limit + 1)
    check(0 < len(data) <= limit, "empty or oversized input")
    return data


def filename_iv(name, alphabet):
    """Expand a logical archive name using the operator's client format table."""
    check(re.fullmatch(rb"[0-9a-f]{256}", alphabet), "invalid format table")
    seed = zlib.crc32(name.encode("ascii"))
    state = []
    for i in range(1, 5):
        seed = (1812433253 * (seed ^ (seed >> 30)) + i) & MASK
        state.append(seed)
    digits = bytearray()
    for _ in range(32):
        x, y, z, w = state
        t = x ^ ((x << 11) & MASK)
        out = w ^ (w >> 19) ^ t ^ (t >> 8)
        digits.append(alphabet[out >> 24])
        state = [y, z, w, out]
    return bytes.fromhex(digits.decode("ascii"))


def name_hash(name):
    value = 0
    for b in name:
        value = (value * 101 + b) & MASK
    return value


def align(buf, n):
    buf.extend(bytes(-len(buf) % n))


def contents(root):
    # Path.rglob suppresses directory read errors, which could silently omit assets.
    for path in root.iterdir():
        check(not path.is_symlink(), "symlink in tree")
        if path.is_dir():
            yield from contents(path)
        else:
            yield path


def archive(root):
    """Write a little-endian SARC containing named files sorted by SFAT hash."""
    check(root.is_dir() and not root.is_symlink(), "missing source folder")
    files = []
    for p in contents(root):
        name = p.relative_to(root).as_posix().encode()
        check(len(name) <= 1024 and len(files) < 0x3FFF, "archive exceeds limits")
        files.append((name_hash(name), name, p))
    check(
        files and len({h for h, _, _ in files}) == len(files),
        "empty archive or colliding path hashes",
    )
    nodes, names, data = bytearray(), bytearray(), bytearray()
    for h, name, p in sorted(files):
        offset = len(names) // 4
        names.extend(name + b"\0")
        align(names, 4)
        align(data, 0x100)
        start = len(data)
        check(start < LIMIT, "archive exceeds limits")
        data.extend(read(p, LIMIT - start))
        nodes.extend(struct.pack("<4I", h, 0x01000000 | offset, start, len(data)))
    header = bytearray(20)
    header.extend(struct.pack("<4sHHI", b"SFAT", 12, len(files), 101))
    header.extend(nodes)
    header.extend(struct.pack("<4sHH", b"SFNT", 8, 0))
    header.extend(names)
    align(header, 0x100)
    size = len(header) + len(data)
    check(size <= LIMIT, "archive exceeds limits")
    struct.pack_into(
        "<4sHHIIHH", header, 0, b"SARC", 20, 0xFEFF, size, len(header), 0x100, 0
    )
    return bytes(header + data)


def cipher(key, iv):
    check(
        isinstance(key, str) and re.fullmatch("[0-9a-f]{32}", key), "invalid key format"
    )
    return Cipher(algorithms.AES(bytes.fromhex(key)), modes.CBC(iv))


def seal(raw, key, iv):
    frame = zstd.compress(raw)
    enc = cipher(key, iv).encryptor()
    payload = enc.update(frame + bytes(-len(frame) % 16)) + enc.finalize()
    check(len(payload) + 4 <= 4 << 20, "BCAT file exceeds 4 MiB")
    return struct.pack("<I", len(frame)) + payload


def verify_pack(blob, raw, key, iv):
    check(4 < len(blob) <= 4 << 20, "invalid container length")
    (n,) = struct.unpack_from("<I", blob)
    check(n and len(blob) == 4 + ((n + 15) // 16) * 16, "bad declared length")
    dec = cipher(key, iv).decryptor()
    frame = dec.update(blob[4:]) + dec.finalize()
    check(not any(frame[n:]), "bad padding")
    reader = zstd.ZstdDecompressor(
        options={zstd.DecompressionParameter.window_log_max: 26}
    )
    plain = reader.decompress(frame[:n], max_length=len(raw) + 1)
    check(reader.eof and not reader.unused_data and plain == raw, "source mismatch")


def load_plan(path):
    plan = json.loads(read(path, 16384))
    phases = ("open", "start", "mid", "end", "close")
    check(
        isinstance(plan, dict)
        and set(plan) == {"id", "game_data", "teams", "regions", *phases},
        "unexpected schedule fields",
    )
    check(re.fullmatch(r"[A-Z]{4}-[0-9]{5}", plan["id"]), "bad festival ID")
    check(
        re.fullmatch(r"[a-z0-9][a-z0-9_-]{0,47}", plan["game_data"]), "bad resource ID"
    )
    check(
        isinstance(plan["regions"], list) and sorted(plan["regions"]) == list(REGIONS),
        "expected ap, eu, jp and us",
    )
    teams = plan["teams"]
    check(
        isinstance(teams, list)
        and len(teams) == 3
        and all(
            isinstance(t, str)
            and t.strip()
            and t == t.strip()
            and "/" not in t
            and t.isprintable()
            for t in teams
        )
        and len({t.casefold() for t in teams}) == 3,
        "expected three distinct teams",
    )
    times = []
    for field in phases:
        value = plan[field]
        check(
            re.fullmatch(r"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ", value),
            "use UTC timestamps",
        )
        times.append(datetime.fromisoformat(value))
    check(all(a < b for a, b in itertools.pairwise(times)), "bad phase order")
    return plan


def encode(obj):
    return (json.dumps(obj, sort_keys=True, indent=2) + "\n").encode()


def process(plan, src, alphabet, out, build):
    # Keep the entire private handoff outside the BCAT dataset root.
    private = out / "private"
    public = out / "datasets" / TITLE
    if build:
        private.mkdir(mode=0o700)
        keys = {field: secrets.token_hex(16) for field in (*ROLES.values(), RESULT)}
    else:
        secret = private / "npln.json"
        check(
            private.stat().st_mode & 0o077 == 0 and secret.stat().st_mode & 0o077 == 0,
            "private bundle permissions too broad",
        )
        keys = json.loads(read(secret, 32768))["keys"]
    check(
        set(keys) == {*ROLES.values(), RESULT}
        and all(
            isinstance(k, str) and re.fullmatch("[0-9a-f]{32}", k)
            for k in keys.values()
        )
        and len(set(keys.values())) == 6,
        "invalid or repeated key",
    )
    files = {}
    resource = plan["game_data"]
    for part, field in ROLES.items():
        raw = archive(src / part)
        name = resource + ("" if part == "base" else "_" + part) + ".pack.zs"
        iv = filename_iv(name, alphabet)
        filename = part + ".pack.zs.enc"
        blob = (
            seal(raw, keys[field], iv)
            if build
            else read(public / "files" / "ap-default" / filename, 4 << 20)
        )
        verify_pack(blob, raw, keys[field], iv)
        files[filename] = blob
    # OpenPak revision is a content identifier, not a key or an authentication tag.
    revision = hashlib.sha256(
        encode({k: digest(v) for k, v in files.items()})
    ).hexdigest()[:40]
    schedule = dict(plan, game_data_revision=revision)
    files["summary.yml"] = (
        f"FestID: {plan['id']}\nFestResourceID: {resource}\n"
        f"FestResourceRevision: {revision}\n"
    ).encode()
    records = []
    expected = {}
    for region in REGIONS:
        for name, data in sorted(files.items()):
            path = f"{region}-default/{name}"
            records.append({"path": path, "size": len(data), "sha256": digest(data)})
            expected[public / "files" / path] = data
    manifest = {
        "format": 1,
        "title_id": TITLE,
        "valid_from": plan["open"],
        "valid_until": plan["close"],
        "files": records,
    }
    expected[public / "manifest.json"] = encode(manifest)
    pakka = dict(schedule, game="s3")
    pakka["announce"] = pakka.pop("open")
    expected[out / "pakka.json"] = encode(pakka)
    expected[out / "schedule.json"] = encode(schedule)
    definition = encode(dict(schedule, keys=keys))
    expected[private / "npln.json"] = definition
    # The result key is separate from the five archives. Detect accidental
    # edits to it as well. This checksum is not a signature.
    expected[private / "npln.sha256"] = (digest(definition) + "\n").encode()
    if build:
        for path, data in expected.items():
            path.parent.mkdir(parents=True, exist_ok=True)
            with path.open("xb") as f:
                if path.parent == private:
                    path.chmod(0o600)
                f.write(data)
    for path, data in expected.items():
        if path.parent == private:
            check(
                path.stat().st_mode & 0o077 == 0, "private file permissions too broad"
            )
        check(read(path, len(data)) == data, "bundle differs from expected content")
    for path in contents(out):
        check(path in expected, "unexpected file in bundle")
    return revision


def run(action, plan_path, src, table, out):
    plan = load_plan(plan_path)
    check(src.is_dir() and not src.is_symlink(), "invalid source root")
    check(
        {p.name for p in src.iterdir()} == set(ROLES),
        "expected exactly five source folders",
    )
    alphabet = read(table, 256)
    if action == "build":
        check(not out.resolve().is_relative_to(src.resolve()), "output inside source")
        out.mkdir(mode=0o700)
        try:
            process(plan, src, alphabet, out, True)
            return process(plan, src, alphabet, out, False)
        except BaseException:
            shutil.rmtree(out)
            raise
    check(
        action == "verify" and out.is_dir() and not out.is_symlink(), "invalid bundle"
    )
    return process(plan, src, alphabet, out, False)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=["build", "verify"])
    for arg in ("plan", "source", "table", "output"):
        parser.add_argument(arg, type=Path)
    args = parser.parse_args()
    try:
        rev = run(args.action, args.plan, args.source, args.table, args.output)
    except (ValueError, TypeError, KeyError, OSError, zstd.ZstdError) as exc:
        # Never echo supplied JSON, a key or the failing plaintext.
        parser.exit(
            1,
            f"Festival {args.action} failed ({type(exc).__name__}). Check inputs and permissions.\n",
        )
    print(
        f"Offline verification passed for revision {rev}. Client acceptance unverified."
    )
