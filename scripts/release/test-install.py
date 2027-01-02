#!/usr/bin/env python3
"""Offline maintenance regression for the frozen local V2 install package."""
import argparse
import base64
import copy
import contextlib
import hashlib
import importlib.util
import io
import ipaddress
import json
import os
import pathlib
import runpy
import shutil
import stat
import subprocess
import sys
import tempfile
import unittest
from types import SimpleNamespace
from unittest.mock import patch
import zipfile

ZIP = "YLReader-v2.0.11-linux-amd64-install.zip"
DIGEST = None  # independently supplied candidate identity, not derived from the output under test
REFS = {"IMAGE-IDENTITIES.json", "RELEASE-NOTES.md", "SHA256SUMS", "ylreader-install.py", ZIP}
ROOT = pathlib.Path(__file__).resolve().parents[2]
HOST = "10.248.200.22"
PROJECT = "ylr-install-offline-test"


def execute(args, cwd, env=None):
    safe = {"PATH": "/usr/bin:/bin", "HOME": str(cwd), "LC_ALL": "C",
            "PYTHONDONTWRITEBYTECODE": "1", "COMPOSE_DISABLE_ENV_FILE": "1",
            "GIT_ALLOW_PROTOCOL": "file"}
    return subprocess.run(args, cwd=cwd, env=safe | (env or {}), timeout=30,
                          capture_output=True, text=True)


class LauncherContract(unittest.TestCase):
    def setUp(self):
        self.temp=tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.base=pathlib.Path(self.temp.name)
        self.download=self.base/"downloads"; self.download.mkdir()
        self.target=self.base/"target"
        script=ROOT/"release/v2/install/payload/ylreader-install.py"
        spec=importlib.util.spec_from_file_location("launcher",script)
        self.launcher=importlib.util.module_from_spec(spec)
        with patch.object(sys,"dont_write_bytecode",True):
            spec.loader.exec_module(self.launcher)
        self.sides={"ylreader-install.py":script.read_bytes(),"IMAGE-IDENTITIES.json":b"fixture", "RELEASE-NOTES.md":b"notes"}
        for n,b in self.sides.items(): (self.download/n).write_bytes(b)
        self.files=self.sides|{"setup.py":b"synthetic setup", "upgrade.py":b"synthetic upgrade", "install-fresh.sh":b"script","maintain.sh":b"maintenance"}
        self.files.update({f"fixture-{n}.txt":b"synthetic" for n in range(16)})
        self.archive=self.download/ZIP
        self.args=SimpleNamespace(directory=self.download,archive=None,install_dir=self.target,
                                  project_name=PROJECT, config_dir=self.base/"config",mode="quick",upgrade=False)
        self.build()

    def build(self, extra=None, alter=None, bad_inner=False):
        files=self.files.copy()
        files["SHA256SUMS"]=b"".join((hashlib.sha256(b).hexdigest()+"  "+n+"\n").encode() for n,b in sorted(files.items()))
        if bad_inner: files["setup.py"]=b"tampered"
        with zipfile.ZipFile(self.archive,"w") as z:
            for n,b in files.items():
                i=zipfile.ZipInfo(n); i.create_system=3
                i.external_attr=(stat.S_IFREG | (0o755 if n in ("install-fresh.sh","maintain.sh") else 0o644))<<16
                if alter and n==alter[0]: i.external_attr=alter[1]<<16
                z.writestr(i,b)
            if extra:
                n,b,mode=extra
                i=zipfile.ZipInfo(n); i.create_system=3; i.external_attr=mode<<16
                z.writestr(i,b)
        self.outer()

    def outer(self):
        data=self.sides|{self.archive.name:self.archive.read_bytes()}
        (self.download/"SHA256SUMS").write_bytes(b"".join((hashlib.sha256(b).hexdigest()+"  "+n+"\n").encode() for n,b in sorted(data.items())))

    def invoke(self):
        return self.launcher.launch(self.args,self.download/"ylreader-install.py")

    def refused(self):
        with patch.object(self.launcher.subprocess,"run") as run:
            with self.assertRaises((ValueError,OSError,zipfile.BadZipFile)):
                self.invoke()
            run.assert_not_called()
        self.assertFalse(self.target.exists())


    def test_launcher_cli_dual_passthrough(self):
        argv=["ylreader-install.py","--from",str(self.download),"--install-dir",str(self.target),
              "--project-name",PROJECT,"--config-dir",str(self.base/"config"),"--mode","dual"]
        with patch.object(sys,"argv",argv), patch.object(self.launcher.subprocess,"run",return_value=SimpleNamespace(returncode=0)) as run:
            self.assertEqual(self.launcher.main(),0)
        self.assertEqual(run.call_args.args[0][-2:],["--mode","dual"])

    def test_launcher_valid_delegation_and_modes(self):
        with patch.object(self.launcher.subprocess,"run",return_value=SimpleNamespace(returncode=0)) as run:
            self.assertEqual(self.invoke(),0)
        run.assert_called_once_with([sys.executable,"-B",str(self.target/"setup.py"),"--archive",str(self.archive),
           "--checksums",str(self.download/"SHA256SUMS"),"--project-name",PROJECT,"--config-dir",str(self.base/"config"),"--mode","quick"],cwd=self.target)
        self.assertEqual((self.target/"install-fresh.sh").stat().st_mode&0o777,0o755)
        self.assertEqual((self.target/"setup.py").stat().st_mode&0o777,0o644)

    def test_upgrade_delegation_and_old_directory_refusal(self):
        self.args.upgrade=True
        self.args.mode=None
        with patch.object(self.launcher.subprocess,"run",return_value=SimpleNamespace(returncode=0)) as run:
            self.assertEqual(self.invoke(),0)
            self.assertEqual(run.call_args.args[0], [sys.executable,"-B",str(self.target/"upgrade.py"),
                "--archive",str(self.archive),"--checksums",str(self.download/"SHA256SUMS"),
                "--project-name",PROJECT,"--config-dir",str(self.base/"config")])
        (self.target/"upgrade.py").unlink()
        before=self.existing_snapshot()
        with patch.object(self.launcher.subprocess,"run") as run:
            with self.assertRaisesRegex(ValueError,"全新的 --install-dir"):
                self.invoke()
            run.assert_not_called()
        self.assertEqual(self.existing_snapshot(),before)

    def test_upgrade_mode_conflict(self):
        with patch.object(sys,"argv",["ylreader-install.py","--upgrade","--mode","quick"]), \
                patch.object(self.launcher.subprocess,"run") as run:
            with self.assertRaises(SystemExit) as e:
                self.launcher.main()
            self.assertEqual(e.exception.code,2)
            run.assert_not_called()

    def test_versioned_default_destination_and_explicit_override(self):
        self.args.install_dir=None
        self.args.upgrade=False
        self.assertEqual(self.launcher.install_destination(self.args,self.archive),pathlib.Path("/opt/ylreader-v2-install"))
        self.args.upgrade=True
        self.assertEqual(self.launcher.install_destination(self.args,self.download/"YLReader-v2.0.0-rc.15-linux-amd64-install.zip"),
                         pathlib.Path("/opt/ylreader-v2.0.0-rc.15-install"))
        for version in ("..","v2..0",".v2","v2."):
            with self.subTest(version=version),self.assertRaises(ValueError):
                self.launcher.install_destination(self.args,self.download/f"YLReader-{version}-linux-amd64-install.zip")
        self.args.install_dir=self.target
        self.assertEqual(self.launcher.install_destination(self.args,self.archive),self.target)

    def test_implicit_destination_is_resolved_only_after_outer_verification(self):
        self.args.upgrade=True;self.args.mode=None;self.args.install_dir=None
        (self.download/"SHA256SUMS").write_bytes(b"invalid")
        with patch.object(self.launcher,"install_destination") as choose:
            self.refused()
            choose.assert_not_called()
        self.build()
        with patch.object(self.launcher,"install_destination",return_value=self.target) as choose, \
                patch.object(self.launcher.subprocess,"run",return_value=SimpleNamespace(returncode=0)) as run:
            self.assertEqual(self.invoke(),0)
            self.assertEqual(choose.call_args.args[1],self.archive)
            self.assertEqual(run.call_args.args[0][2],str(self.target/"upgrade.py"))

    def test_upgrade_same_names_different_bytes_hint(self):
        self.args.upgrade=True;self.args.mode=None
        with patch.object(self.launcher.subprocess,"run",return_value=SimpleNamespace(returncode=0)):
            self.assertEqual(self.invoke(),0)
        (self.target/"setup.py").write_bytes(b"previous-version")
        before=self.existing_snapshot()
        with patch.object(self.launcher.subprocess,"run") as run:
            with self.assertRaisesRegex(ValueError,"全新的 --install-dir"):self.invoke()
            run.assert_not_called()
        self.assertEqual(self.existing_snapshot(),before)

    def test_launcher_missing_or_multiple_archives(self):
        other=self.download/"YLReader-v9-linux-amd64-install.zip"
        other.write_bytes(self.archive.read_bytes())
        self.refused()
        self.args.archive=self.archive
        with patch.object(self.launcher.subprocess,"run",return_value=SimpleNamespace(returncode=0)):
            self.assertEqual(self.invoke(),0)
        # Separate empty directory case; no target creation.
        self.target=self.base/"second"; self.args.install_dir=self.target; self.args.archive=None
        other.unlink(); self.archive.unlink()
        self.refused()

    def test_launcher_tamper_and_wrong_outer(self):
        for n in (ZIP,"ylreader-install.py","IMAGE-IDENTITIES.json","RELEASE-NOTES.md","SHA256SUMS"):
            with self.subTest(name=n):
                path=self.download/n; old=path.read_bytes(); path.write_bytes(old+b"x")
                self.refused(); path.write_bytes(old)
        self.build(bad_inner=True); self.refused()

    def test_launcher_unsafe_members(self):
        for n,b,mode in (("../escape",b"x",stat.S_IFREG|0o644),("setup.py",b"x",stat.S_IFREG|0o644),
                         ("SETUP.PY",b"x",stat.S_IFREG|0o644),("C:escape",b"x",stat.S_IFREG|0o644),
                         ("space name",b"x",stat.S_IFREG|0o644),("link",b"x",stat.S_IFLNK|0o777),
                         ("device",b"x",stat.S_IFCHR|0o644),("overlimit",b"x"*(2*1024*1024),stat.S_IFREG|0o644)):
            with self.subTest(name=n):
                self.build(extra=(n,b,mode)); self.refused()
        self.build(alter=("setup.py",stat.S_IFREG|0o777)); self.refused()

    def test_launcher_refuses_destinations(self):
        for dest in (self.download/"inside",self.base/"relative"/"missing",self.base/"existing",self.base/"link",self.base/"repo"/"new"):
            if dest.name=="existing": dest.mkdir()
            if dest.name=="link": dest.symlink_to(self.base/"missing")
            if dest.parent.name=="repo":
                dest.parent.mkdir(); (dest.parent/".git").mkdir()
            self.args.install_dir=dest
            with patch.object(self.launcher.subprocess,"run") as run:
                with self.assertRaises(ValueError): self.invoke()
                run.assert_not_called()
        self.args.install_dir=pathlib.Path("relative")
        with self.assertRaises(ValueError): self.invoke()

    def existing_snapshot(self):
        # Ignore atime (reading may update it), capture bytes/modes and inode/mtime.
        entries = [self.target, *sorted(self.target.iterdir())] if self.target.is_dir() else [self.target]
        snapshot = {}
        for path in entries:
            st = path.lstat()
            content = os.readlink(path) if path.is_symlink() else path.read_bytes() if stat.S_ISREG(st.st_mode) else None
            snapshot[path.name] = (st.st_ino, st.st_mode, st.st_mtime_ns, content)
        return snapshot

    def test_launcher_reuses_exact_private_extraction_without_writes(self):
        with patch.object(self.launcher.subprocess, "run", return_value=SimpleNamespace(returncode=0)) as run:
            self.assertEqual(self.invoke(), 0)
            first = self.existing_snapshot()
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                self.assertEqual(self.invoke(), 0)
            self.assertIn("检测到同版本已核验解包目录", out.getvalue())
            self.assertEqual(self.existing_snapshot(), first)
            self.assertEqual(run.call_count, 2)
            self.assertEqual(run.call_args_list[0], run.call_args_list[1])

    def test_launcher_refuses_every_existing_directory_drift_without_writes(self):
        for kind in ("extra", "missing", "changed-byte", "file-mode", "dir-mode", "symlink", "hardlink", "nonregular", "different-version"):
            with self.subTest(kind=kind):
                self.target = self.base / ("target-" + kind)
                self.args.install_dir = self.target
                self.build()
                with patch.object(self.launcher.subprocess, "run", return_value=SimpleNamespace(returncode=0)):
                    self.assertEqual(self.invoke(), 0)
                path = self.target / "setup.py"
                if kind == "extra": (self.target / "unrelated").write_bytes(b"keep")
                elif kind == "missing": path.unlink()
                elif kind == "changed-byte": path.write_bytes(b"Synthetic setup")
                elif kind == "file-mode": (self.target / "install-fresh.sh").chmod(0o644)
                elif kind == "dir-mode": self.target.chmod(0o755)
                elif kind == "symlink":
                    path.unlink(); path.symlink_to(self.download / "ylreader-install.py")
                elif kind == "hardlink":
                    other = self.base / "external-copy"; other.write_bytes(path.read_bytes()); other.chmod(0o644)
                    path.unlink(); os.link(other, path)
                elif kind == "nonregular": path.unlink(); path.mkdir()
                elif kind == "different-version":
                    old = self.files["setup.py"]; self.files["setup.py"] = b"another verified version"; self.build(); self.files["setup.py"] = old
                before = self.existing_snapshot()
                with patch.object(self.launcher.subprocess, "run") as run:
                    with self.assertRaises((ValueError, OSError)):
                        self.invoke()
                    run.assert_not_called()
                self.assertEqual(self.existing_snapshot(), before)
        self.target = self.base / "target-file"; self.args.install_dir = self.target
        self.target.write_bytes(b"unrelated file"); before = self.existing_snapshot()
        with patch.object(self.launcher.subprocess, "run") as run:
            with self.assertRaises((ValueError, OSError)): self.invoke()
            run.assert_not_called()
        self.assertEqual(self.existing_snapshot(), before)


class InstallContract(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.temp = tempfile.TemporaryDirectory(prefix="ylr-install-offline-")
        cls.addClassCleanup(cls.temp.cleanup)
        cls.scratch = pathlib.Path(cls.temp.name)
        cls.out = cls.scratch / "assembled"
        cls.pkg = cls.scratch / "package"
        cls.pkg.mkdir()
        cls.cli = [sys.executable, str(ROOT / "scripts/release/package-install.py")]
        cls.pins = ["--repo", str(ROOT), "--commit", ARGS.commit, "--tree", ARGS.tree]
        if ARGS.release:
            cls.out = ARGS.frozen_dir
            cls.result = execute(cls.cli + ["verify-release", *cls.pins, "--output", str(cls.out)], cls.scratch)
        else:
            cls.result = execute(cls.cli + ["build", *cls.pins, "--output", str(cls.out)], cls.scratch)
        if cls.result.returncode:
            raise AssertionError(cls.result.stderr)
        print(cls.result.stdout.strip(), flush=True)
        cls.raw = (cls.out / ZIP).read_bytes()
        with zipfile.ZipFile(io.BytesIO(cls.raw)) as z:
            for member in z.infolist():
                assert pathlib.PurePosixPath(member.filename).name == member.filename
                assert stat.S_ISREG(member.external_attr >> 16)
                f = cls.pkg / member.filename
                f.write_bytes(z.read(member))
                f.chmod(stat.S_IMODE(member.external_attr >> 16))
        cls.preflight = cls.pkg / "preflight.py"
        cls.cfg = cls.scratch / "test.env"
        spec = importlib.util.spec_from_file_location("ylr_package_install", cls.cli[-1])
        cls.builder = importlib.util.module_from_spec(spec)
        with patch.object(sys, "dont_write_bytecode", True):
            spec.loader.exec_module(cls.builder)

    def fixture(self, **changes):
        ids = json.loads((self.pkg / "IMAGE-IDENTITIES.json").read_text())["images"]
        d = {"YLREADER_" + role.upper() + "_IMAGE": x["ref"] for role, x in ids.items()}
        d.update(YLREADER_V2_ORIGIN=f"https://{HOST}:18443", YLREADER_V2_HTTPS_PORT="18443",
                 YLREADER_V2_TLS_DIR=str(self.scratch / "unused-lan-tls"),
                 YLREADER_V2_SUBNET="10.248.201.0/24", YLREADER_V2_PG_IP="10.248.201.10",
                 YLREADER_V2_VALKEY_IP="10.248.201.11", YLREADER_V2_VALKEY_CACHE_IP="10.248.201.12",
                 YLREADER_SEED_USER="fixture",
                 YLREADER_V2_LAN_BIND_IP=HOST, YLREADER_V2_LAN_BOUNDARY="confirmed",
                 YLREADER_V2_EGRESS_SUBNET="10.248.202.0/24",
                 YLREADER_V2_PUBLIC_ORIGIN="https://192.0.0.9:18513",
                 YLREADER_V2_PUBLIC_HOST_PORT="19443",
                 YLREADER_V2_PUBLIC_TLS_DIR=str(self.scratch / "unused-public-tls"),
                 YLREADER_V2_PUBLIC_BOUNDARY="confirmed",
                 YLREADER_HEADER_KEY=base64.b64encode(bytes(32)).decode())
        for key in ("PG_BOOTSTRAP", "MIGRATOR", "APP", "VALKEY", "SEED"):
            d[f"YLREADER_{key}_PASSWORD"] = "OnlySyntheticFixtureAa9_" + key
        for k, v in changes.items():
            if v is None:
                del d[k]
            else:
                d[k] = v
        self.cfg.write_text("".join(f"{k}={v}\n" for k, v in d.items()))
        self.cfg.chmod(0o600)
        return d

    def preflight_args(self):
        return ["--env-file", str(self.cfg), "--archive", str(self.out / ZIP),
                "--sha256", DIGEST, "--project-name", PROJECT]

    def refuse(self, result, reason):
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(reason, result.stderr)
        print("EXPECTED_REFUSAL", next(s for s in result.stderr.splitlines() if reason in s), flush=True)

    def test_01_frozen_assembly_and_sidecars(self):
        self.assertEqual(len(self.raw), ARGS.expected_size)
        self.assertEqual(hashlib.sha256(self.raw).hexdigest(), DIGEST)
        self.assertEqual({p.name for p in self.out.iterdir()}, REFS)
        self.assertEqual({p.name for p in ARGS.frozen_dir.iterdir()}, REFS)
        for n in sorted(REFS):
            self.assertEqual((self.out / n).read_bytes(), (ARGS.frozen_dir / n).read_bytes(), n)
        verify_action = "verify-release" if ARGS.release else "verify"
        r = execute(self.cli + [verify_action, *self.pins, "--output", str(self.out)], self.scratch)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(r.stdout, self.result.stdout)
        print("BYTE_IDENTICAL", ",".join(sorted(REFS)), flush=True)

    def test_01b_exact_packaged_launcher(self):
        script=self.out/"ylreader-install.py"
        self.assertEqual(script.read_bytes(),(self.pkg/"ylreader-install.py").read_bytes())
        spec=importlib.util.spec_from_file_location("packaged_launcher",script)
        mod=importlib.util.module_from_spec(spec)
        with patch.object(sys,"dont_write_bytecode",True): spec.loader.exec_module(mod)
        target=self.scratch/"launcher-extraction"
        a=SimpleNamespace(directory=self.out,archive=None,install_dir=target,project_name=PROJECT,config_dir=None,mode="quick",upgrade=False)
        with patch.object(mod.subprocess,"run",return_value=SimpleNamespace(returncode=0)) as run:
            self.assertEqual(mod.launch(a,script),0)
        self.assertEqual(len(list(target.iterdir())),24)
        self.assertEqual({p.name:p.read_bytes() for p in target.iterdir()},{p.name:p.read_bytes() for p in self.pkg.iterdir()})
        run.assert_called_once()

    def test_01c_external_launcher_tamper(self):
        scratch_out = self.scratch / "tamper-check"
        shutil.copytree(self.out, scratch_out)
        path=scratch_out/"ylreader-install.py"
        path.write_bytes(path.read_bytes()+b"x")
        with self.assertRaisesRegex(ValueError,"external ylreader-install.py"):
            self.builder.check_output(scratch_out,self.builder.pinned_inputs(ROOT,ARGS.commit,ARGS.tree,allow_release_merge=ARGS.release))

    def test_02_candidate_identity_allowlist_and_payload_lock(self):
        b = self.builder
        commit, tree = ARGS.commit, ARGS.tree
        with self.assertRaisesRegex(ValueError, "candidate tree mismatch"):
            b.pinned_inputs(ROOT, commit, "0" * 40, allow_release_merge=ARGS.release)
        original = b.tree_rows
        with patch.object(b, "tree_rows", side_effect=lambda *a: original(*a) |
                         {"release/v2/install/payload/unexpected.txt": ("100644", "blob", "0" * 40)}):
            with self.assertRaisesRegex(ValueError, "input allowlist"):
                b.pinned_inputs(ROOT, commit, tree, allow_release_merge=ARGS.release)
        rows = original(ROOT, commit, "release/v2/install")
        target = rows["release/v2/install/payload/INSTALL.md"]
        blob = b.blob
        with patch.object(b, "blob", side_effect=lambda repo, row, mode:
                          b"unexpected bytes" if row == target else blob(repo, row, mode)):
            with self.assertRaisesRegex(ValueError, "locked payload digest mismatch: INSTALL.md"):
                b.pinned_inputs(ROOT, commit, tree, allow_release_merge=ARGS.release)

    def test_03_archive_mode_guard(self):
        modified = io.BytesIO()
        with zipfile.ZipFile(io.BytesIO(self.raw)) as src, zipfile.ZipFile(modified, "w") as dst:
            for i in src.infolist():
                entry = copy.copy(i)
                if i.filename == "bootstrap-postgres.sh":
                    entry.external_attr = (stat.S_IFREG | 0o600) << 16
                dst.writestr(entry, src.read(i))
        b = self.builder
        with self.assertRaisesRegex(ValueError, "wrong permissions"):
            b.check_archive(modified.getvalue(), b.pinned_inputs(ROOT, ARGS.commit, ARGS.tree, allow_release_merge=ARGS.release))

    def test_04_origin_suffix_refusals(self):
        for origin in ("https://fixture.123:18443", "https://fixture.0x12:18443"):
            with self.subTest(origin=origin):
                self.fixture(YLREADER_V2_ORIGIN=origin)
                self.refuse(execute([sys.executable, str(self.preflight), *self.preflight_args()], self.pkg),
                            "LAN Origin must use the selected IPv4 or a canonical DNS name")

    def test_05_independent_public_and_disabled_config(self):
        for edit in ({"YLREADER_V2_PUBLIC_TLS_DIR": None},
                     {"YLREADER_V2_SOURCE_MODE": "disabled"},
                     {"YLREADER_V2_ACCESS_MODE": "lan-only"}):
            with self.subTest(edit=edit):
                self.fixture(**edit)
                self.refuse(execute([sys.executable, str(self.pkg / "install_plan.py"), str(self.cfg)], self.pkg),
                            "missing required or conflicting settings")

    def test_06_real_compose_default_and_explicit_lan_disabled(self):
        for disabled in (False, True):
            with self.subTest(disabled=disabled):
                edit = {}
                if disabled:
                    edit = {k: None for k in self.fixture() if k.startswith("YLREADER_V2_PUBLIC_")}
                    edit.update(YLREADER_V2_ACCESS_MODE="lan-only", YLREADER_V2_SOURCE_MODE="disabled",
                                YLREADER_V2_EGRESS_SUBNET=None)
                self.fixture(**edit)
                plan = execute([sys.executable, str(self.pkg / "install_plan.py"), str(self.cfg)], self.pkg)
                self.assertEqual(plan.returncode, 0, plan.stderr)
                want = ["compose.yaml"] if disabled else [
                    "compose.yaml", "compose.public.yaml", "compose.source-egress.yaml"]
                self.assertEqual(plan.stdout.splitlines(), want)
                args = [item for f in want for item in ("-f", str(self.pkg / f))]
                r = execute(["/usr/bin/docker", "--host", f"unix://{self.scratch}/nonexistent.sock",
                             "compose", "--project-name", PROJECT, "--env-file", str(self.cfg),
                             *args, "config", "--format", "json"], self.pkg)
                self.assertEqual(r.returncode, 0, r.stderr)
                doc = json.loads(r.stdout)
                app = doc["services"]["app"]
                self.assertEqual(app["stop_grace_period"],"1m5s")
                pr = {k: (v or {}).get("gw_priority", 0) for k, v in app["networks"].items()}
                self.assertEqual(pr, {"private": 0, "loopback_edge": 0} if disabled else
                                 {"private": -1, "loopback_edge": 0, "source_egress": 100})
                ports = {(p["host_ip"], int(p["published"]), p["target"]) for p in app["ports"]}
                expected = {("127.0.0.1", 18443, 8443), (HOST, 18443, 8443)}
                if not disabled:
                    expected.add((HOST, 19443, 9443))
                self.assertEqual(ports, expected)
                self.assertTrue(doc["networks"]["private"]["internal"])
                self.assertTrue(all(not s.get("ports") for n, s in doc["services"].items() if n != "app"))
                self.assertTrue(all(doc["services"][w]["network_mode"] == "none" for w in ("worker1", "worker2")))
                self.assertEqual({n for n, s in doc["services"].items()
                                  if "source_egress" in s.get("networks", {})}, set() if disabled else {"app"})
                print("REAL_COMPOSE_RENDER", want, pr, flush=True)

    def test_07_ip_details_and_project_subnet_collision(self):
        self.fixture()
        with patch.object(sys, "argv", [str(self.preflight), *self.preflight_args()]), \
                patch.object(sys, "path", [str(self.pkg), *sys.path]), \
                patch.object(sys, "dont_write_bytecode", True):
            obj = runpy.run_path(str(self.preflight), run_name="ylr_test_without_main")
        fake_docker = ["fixture-docker"]
        one = SimpleNamespace(stdout="", returncode=0)
        inputs = obj["host_inputs"]
        g = inputs.__globals__
        with patch.object(g["subprocess"], "run", return_value=one), \
                patch.dict(g, {"json_cmd": lambda cmd, *_: cmd}):
            links, routes, nets = inputs(fake_docker, {})
        self.assertEqual(links, ["/usr/sbin/ip", "-j", "-4", "-details", "address", "show"])
        self.assertEqual(routes, ["/usr/sbin/ip", "-j", "-4", "route", "show", "table", "all"])
        self.assertEqual(nets, [])
        facts = [{"flags": ["UP"], "link_type": "ether",
                  "addr_info": [{"local": HOST, "prefixlen": 24, "scope": "global"}]}]
        clash = [{"dst": "10.248.201.0/24"}]
        host = obj["check_host"]
        with patch.dict(host.__globals__, {"host_inputs": lambda *_: (facts, clash, []),
                                           "direct_routing_guard": lambda: None,
                                           "socket": SimpleNamespace(socket=lambda: self.fail("bind after conflict"))}):
            with self.assertRaisesRegex(SystemExit, "project subnet conflicts"):
                host(ipaddress.ip_address(HOST), 18443, ipaddress.ip_network("10.248.201.0/24"),
                     None, fake_docker, {}, None, HOST)

    def test_08_real_shell_entrypoints_refuse_synthetic_docker_conflicts(self):
        self.fixture()
        shell = self.scratch / "docker-fixture.bash"
        shell.write_text('''source() {
  builtin source "$@" || return
  [[ "$1" == ./compose-chain.sh ]] || return 91
  d() {
    case "$*" in
      'container ls -q -a --filter label=com.docker.compose.project=ylr-install-offline-test') echo fixture-owned;;
      'container inspect --format '*) echo /fixture/not-the-installed-chain/compose.yaml;;
      *) echo "UNEXPECTED DOCKER ACTION" >&2; exit 91;;
    esac
  }
  c() {
    if [[ "$*" == 'ps --all --quiet app' ]]; then printf '%064d\\n' 1
    else echo "UNEXPECTED COMPOSE ACTION" >&2; exit 91; fi
  }
}
''')
        for file, final, reason in (
            ("install-fresh.sh", str(self.out / ZIP), "Project already owns container resources"),
            ("maintain.sh", "status", "Refusing to alter the installed Compose chain"),
        ):
            result = execute(["/bin/bash", str(self.pkg / file), PROJECT, str(self.cfg), final], self.pkg,
                             {"BASH_ENV": str(shell), "YLREADER_INSTALL_SHA256": DIGEST})
            self.refuse(result, reason)
            self.assertNotIn("UNEXPECTED", result.stderr)

    def test_audit_p2_6_seed_character_classes(self):
        for seed in ("x"*32,"A"*32,"1"*32,"Aa"*16):
            with self.subTest(seed_class=seed[:2]):
                self.fixture(YLREADER_SEED_PASSWORD=seed)
                r=execute([sys.executable,str(self.preflight),*self.preflight_args()],self.pkg)
                self.refuse(r,"SEED_PASSWORD character classes")

    def test_09_generated_configuration_full_static_preflight(self):
        # Real archive bytes, config parser and Docker Compose rendering. Only
        # physical host/TLS checks are mocked: no host binding or daemon operation.
        with patch.object(sys, "path", [str(self.pkg), *sys.path]), patch.object(sys, "dont_write_bytecode", True):
            spec = importlib.util.spec_from_file_location("installed_setup", self.pkg/"setup.py")
            wizard = importlib.util.module_from_spec(spec)
            spec.loader.exec_module(wizard)
            for egress, public in ((None,None),("10.248.202.0/24",None),
                                   (None,("https://192.0.0.9:18513","19443",str(self.scratch/"public-tls"))),
                                   ("10.248.202.0/24",("https://192.0.0.9:18513","19443",str(self.scratch/"public-tls")))):
                with self.subTest(egress=egress,dual=bool(public)):
                    cfg = self.scratch / ("generated-"+str(egress is not None)+"-"+str(public is not None)+".env")
                    values = wizard.make_config(self.pkg,HOST,"18443",f"https://{HOST}:18443",str(self.scratch/"lan-tls"),"10.248.201.0/24",egress,public)
                    wizard.write_config(cfg,values)
                    pre = wizard.preflight
                    with patch.object(pre,"a",SimpleNamespace(project_name=PROJECT,sha256=DIGEST,archive=self.out/ZIP,env_file=cfg,check_loaded=False),create=True), patch.object(pre,"check_tls"), patch.object(pre,"check_host"):
                        pre.config()
                    print("GENERATED_CONFIG_STATIC_PREFLIGHT",bool(egress),bool(public),flush=True)


if __name__ == "__main__":
    p = argparse.ArgumentParser(allow_abbrev=False, description=__doc__)
    p.add_argument("--commit", required=True, help="externally reviewed full candidate commit")
    p.add_argument("--tree", required=True, help="externally reviewed full candidate tree")
    p.add_argument("--frozen-dir", required=True, type=pathlib.Path,
                   help="private directory with the reviewed candidate ZIP and four sidecars")
    p.add_argument("--expected-sha256", required=True)
    p.add_argument("--expected-size", required=True, type=int)
    p.add_argument("--release", action="store_true",
                   help="verify an official two-parent release merge commit via verify-release")
    ARGS = p.parse_args()
    DIGEST = ARGS.expected_sha256
    if len(DIGEST)!=64 or any(c not in "0123456789abcdef" for c in DIGEST) or ARGS.expected_size<=0:
        p.error("independent candidate SHA256 and size required")
    if not ARGS.frozen_dir.is_absolute() or not ARGS.frozen_dir.is_dir():
        p.error("--frozen-dir must be an existing absolute directory")
    unittest.main(argv=[sys.argv[0], "-v"])
