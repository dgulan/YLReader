#!/usr/bin/env python3
"""Compose and verify the local-only YLReader V2 installer from a pinned Git tree."""
import argparse
import hashlib
import io
import os
import pathlib
import re
import stat
import subprocess
import sys
import zipfile

BASE = "d5a42d50a999fedd46e40972c1d820e9bc0448dd"
IDENTITIES_HASH = "a67a2ec5d26d0fe284c6b1b76eb9bef8a031a6782a9bb4b8e57f2e4c9a8cc71e"
ROOT = "release/v2/install"
IDENTITIES = "IMAGE-IDENTITIES.json"
NOTES = "RELEASE-NOTES.md"
LAUNCHER = "ylreader-install.py"
SUMS = "SHA256SUMS"
NAME = "YLReader-v2.0.4-linux-amd64-install.zip"
FIXED_DATE = (2026, 12, 30, 0, 0, 0)
PAYLOAD = frozenset("""
AUTHOR-RULE-MIGRATION.md INSTALL.md RELEASE-NOTES.md compose-chain.sh compose.compat.yaml compose.edge-compat.yaml compose.public.yaml
compose.source-egress-compat.yaml compose.source-egress.yaml compose.yaml env.example install-fresh.sh install_plan.py maintain.sh preflight.py setup.py ylreader-install.py upgrade.py
""".split())
SOURCES = {
    **{n: f"{ROOT}/payload/{n}" for n in PAYLOAD},
    IDENTITIES: f"{ROOT}/locks/image-identities.json",
    "LICENSE": "LICENSE",
    **{n: f"release/v2/{n}" for n in (
        "BACKUP-RECOVERY.md", "BOOKSHELF-COVER-CACHE.md", "bootstrap-postgres.sh")},
}
MODES = {n: 0o755 if n in {"install-fresh.sh", "maintain.sh"} else 0o644 for n in SOURCES}
MODES[SUMS] = 0o644
LOCK = f"{ROOT}/locks/payload-sha256.tsv"
EXTRA = {LOCK: "100644", f"{ROOT}/README.md": "100644"}
HEX = re.compile(r"[a-f0-9]{64}")
OID = re.compile(r"[a-f0-9]{40}")
FLAT = re.compile(r"[A-Za-z0-9][A-Za-z0-9_.-]*")
BLOB_LIMIT = 256 * 1024
ARCHIVE_LIMIT = 2 * 1024 * 1024


def require(ok, message):
    if not ok:
        raise ValueError(message)


def digest(data):
    return hashlib.sha256(data).hexdigest()


def git(repo, *args):
    env = {"PATH": "/usr/bin:/bin", "LC_ALL": "C", "GIT_NO_REPLACE_OBJECTS": "1",
           "GIT_OPTIONAL_LOCKS": "0", "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": "/dev/null",
           "GIT_TERMINAL_PROMPT": "0", "GIT_ALLOW_PROTOCOL": "file"}
    return subprocess.check_output(
        ["/usr/bin/git", "-C", str(repo), *args], env=env, stderr=subprocess.PIPE, timeout=30)


def tree_rows(repo, commit, *paths):
    rows = {}
    for row in git(repo, "ls-tree", "-rtz", commit, "--", *paths).split(b"\0"):
        if row:
            meta, name = row.split(b"\t", 1)
            mode, kind, oid = meta.decode("ascii").split()
            name = name.decode("utf-8")
            require(name not in rows, "duplicate Git tree path")
            rows[name] = (mode, kind, oid)
    return rows


def blob(repo, row, mode):
    require(row is not None and row[:2] == (mode, "blob"), "missing file or unexpected Git mode")
    oid = row[2]
    require(OID.fullmatch(oid), "non-canonical blob object")
    require(int(git(repo, "cat-file", "-s", oid)) <= BLOB_LIMIT, "blob exceeds package bound")
    return git(repo, "cat-file", "blob", oid)


def verify_parent(repo, commit, tree, allow_release_merge=False):
    parents = git(repo, "rev-list", "--parents", "-n", "1", commit).decode().split()
    if not allow_release_merge:
        require(parents == [commit, BASE], "candidate does not have the exact frozen parent")
        return
    if parents == [commit, BASE]:
        return
    require(len(parents) == 3 and parents[0] == commit and parents[1] == BASE,
            "release commit does not merge a candidate onto the exact frozen parent")
    candidate = parents[2]
    require(OID.fullmatch(candidate), "non-canonical candidate parent")
    require(git(repo, "rev-list", "--parents", "-n", "1", candidate).decode().split() == [candidate, BASE],
            "merged candidate does not have the exact frozen parent")
    require(git(repo, "rev-parse", f"{candidate}^{{tree}}").decode().strip() == tree,
            "release merge tree differs from merged candidate tree")


def pinned_inputs(repo, commit, tree, allow_release_merge=False):
    require(OID.fullmatch(commit) and OID.fullmatch(tree), "full commit and tree IDs required")
    require(git(repo, "rev-parse", "--show-toplevel").decode().strip() == str(repo),
            "explicit Git checkout root required")
    require(git(repo, "rev-parse", "HEAD").decode().strip() == commit, "candidate commit mismatch")
    require(git(repo, "rev-parse", "HEAD^{tree}").decode().strip() == tree, "candidate tree mismatch")
    verify_parent(repo, commit, tree, allow_release_merge=allow_release_merge)
    status = ("status", "--porcelain=v1", "-z", "--untracked-files=all")
    require(not git(repo, *status), "dirty checkout")
    require(not git(repo, *status, "--ignored=matching", "--", ROOT), "ignored extra installation input")
    rows = tree_rows(repo, commit, ROOT, *[p for p in SOURCES.values() if not p.startswith(ROOT + "/")])
    dirs = {"release", "release/v2", ROOT, f"{ROOT}/payload", f"{ROOT}/locks"}
    require(set(rows) == set(SOURCES.values()) | set(EXTRA) | dirs,
            "installation input allowlist does not match tree")
    require(all(rows[n][:2] == ("040000", "tree") for n in dirs), "unexpected installation directory type")
    for n, mode in EXTRA.items():
        require(rows[n][:2] == (mode, "blob"), "unexpected installation metadata type")
    entries = {}
    for line in blob(repo, rows[LOCK], EXTRA[LOCK]).decode("ascii").splitlines():
        h, mode, n, path = line.split("\t")
        require(n in SOURCES and n not in entries and path == SOURCES[n], "duplicate/unknown lock name or wrong source")
        require(HEX.fullmatch(h) and mode == f"{MODES[n]:04o}", "invalid lock digest or mode")
        entries[n] = h
    require(set(entries) == set(SOURCES), "incomplete lock")
    expected = {}
    for n, path in sorted(SOURCES.items()):
        data = blob(repo, rows[path], "100755" if MODES[n] == 0o755 else "100644")
        require(digest(data) == entries[n], f"locked payload digest mismatch: {n}")
        expected[n] = data
    require(digest(expected[IDENTITIES]) == IDENTITIES_HASH, "frozen image identity mismatch")
    return expected | {SUMS: manifest(expected)}


def manifest(data):
    return "".join(f"{digest(data[n])}  {n}\n" for n in sorted(data)).encode("ascii")


def archive_bytes(files):
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, "w", compression=zipfile.ZIP_STORED, allowZip64=False) as z:
        for name, data in sorted(files.items()):
            item = zipfile.ZipInfo(name, FIXED_DATE)
            item.create_system = 3
            item.compress_type = zipfile.ZIP_STORED
            item.external_attr = (stat.S_IFREG | MODES[name]) << 16
            z.writestr(item, data)
    return buf.getvalue()


def check_archive(raw, files):
    require(len(raw) <= ARCHIVE_LIMIT, "archive exceeds package bound")
    with zipfile.ZipFile(io.BytesIO(raw)) as z:
        members = z.infolist()
        seen = set()
        for i in members:
            name = i.orig_filename
            require(FLAT.fullmatch(name) and name == i.filename and not name.endswith(".")
                    and name not in (".", ".."), "unsafe ZIP path")
            norm = name.casefold()
            require(norm not in seen, "duplicate or normalization-conflict ZIP name")
            seen.add(norm)
            require(name in files, "unknown ZIP member")
            require(i.create_system == 3 and (i.external_attr >> 16) == (stat.S_IFREG | MODES[name]),
                    "nonregular ZIP member or wrong permissions")
            require(i.file_size == len(files[name]) and i.compress_type == zipfile.ZIP_STORED
                    and i.date_time == FIXED_DATE and not i.extra and not i.comment and i.flag_bits == 0,
                    "ZIP metadata, size or encryption mismatch")
        require([i.filename for i in members] == sorted(files), "missing or out-of-order ZIP members")
        require(z.testzip() is None, "ZIP CRC invalid")
        for n, data in files.items():
            require(z.read(n) == data, f"member bytes or internal checksum mismatch: {n}")
    require(raw == archive_bytes(files), "non-canonical ZIP encoding or trailing bytes")


def read_regular(path):
    with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), "rb") as f:
        st = os.fstat(f.fileno())
        require(stat.S_ISREG(st.st_mode) and st.st_size <= ARCHIVE_LIMIT, "unexpected output type or length")
        result = f.read(ARCHIVE_LIMIT + 1)
        require(len(result) == st.st_size, "output length changed")
        return result


def check_output(out, files):
    require(out.is_dir() and not out.is_symlink() and out == out.resolve(), "output must be a real directory")
    require({p.name for p in out.iterdir()} == {NAME, IDENTITIES, NOTES, LAUNCHER, SUMS}, "output members mismatch")
    raw = read_regular(out / NAME)
    check_archive(raw, files)
    outer = {NAME: raw, IDENTITIES: files[IDENTITIES], NOTES: files[NOTES], LAUNCHER: files[LAUNCHER]}
    for n in (IDENTITIES, NOTES, LAUNCHER):
        require(read_regular(out / n) == outer[n], f"external {n} does not equal archive")
    require(read_regular(out / SUMS) == manifest(outer), "invalid external digest manifest")
    return raw


def main():
    p = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    p.add_argument("action", choices=("build", "verify", "verify-release"))
    p.add_argument("--repo", required=True, type=pathlib.Path)
    p.add_argument("--commit", required=True)
    p.add_argument("--tree", required=True)
    p.add_argument("--output", required=True, type=pathlib.Path)
    a = p.parse_args()
    repo = a.repo.resolve(strict=True)
    out = a.output.absolute()
    files = pinned_inputs(repo, a.commit, a.tree, allow_release_merge=(a.action == "verify-release"))
    require(out.parent == out.parent.resolve(strict=True) and not out.is_relative_to(repo),
            "output must be outside the tracked checkout in a real parent directory")
    if a.action == "build":
        raw = archive_bytes(files)
        check_archive(raw, files)
        bundle = {NAME: raw, IDENTITIES: files[IDENTITIES], NOTES: files[NOTES], LAUNCHER: files[LAUNCHER]}
        out.mkdir(mode=0o700)
        for n, data in (bundle | {SUMS: manifest(bundle)}).items():
            with (out / n).open("xb") as f:
                f.write(data)
    raw = check_output(out, files)
    print(f"{NAME}\t{len(raw)}\t{digest(raw)}\t{len(files)} members")


if __name__ == "__main__":
    os.umask(0o077)
    try:
        main()
    except (OSError, ValueError, zipfile.BadZipFile, subprocess.SubprocessError) as exc:
        print(f"REFUSE: {exc}", file=sys.stderr)
        sys.exit(1)
