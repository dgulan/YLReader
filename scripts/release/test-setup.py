#!/usr/bin/env python3
"""Offline tests for the easy-deploy wrapper; no Docker daemon or installs."""
import base64
import importlib.util
import contextlib
import io
import json
import shutil
from types import SimpleNamespace
import ipaddress
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

sys.dont_write_bytecode = True
ROOT = Path(__file__).resolve().parents[2] / "release/v2/install/payload"
sys.path.insert(0, str(ROOT))
spec = importlib.util.spec_from_file_location("ylreader_setup", ROOT / "setup.py")
setup = importlib.util.module_from_spec(spec)
spec.loader.exec_module(setup)
import install_plan


class SetupTest(unittest.TestCase):
    def test_daemon_healthcheck_api_qualified(self):
        for version in ("1.44", "1.47", "2.0"):
            with self.subTest(version=version), patch.object(setup.preflight, "json_cmd", return_value=version) as cmd:
                setup.preflight.check_daemon_api(["docker"], {"PATH": "/usr/bin"})
                self.assertEqual(cmd.call_args.args[0], ["docker", "version", "--format", "{{json .Server.APIVersion}}"])

    def test_daemon_healthcheck_api_refuses_old_or_malformed(self):
        for version in ("1.43", "1.4", "1.44-beta", "", None, 1.44, "secret-fixture-not-a-version"):
            with self.subTest(version=version), patch.object(setup.preflight, "json_cmd", return_value=version):
                with self.assertRaisesRegex(SystemExit, r"REFUSE: Docker Engine API >= 1\.44") as exc:
                    setup.preflight.check_daemon_api(["docker"], {})
                self.assertNotIn("secret-fixture", str(exc.exception))
        with patch.object(setup.preflight, "json_cmd", side_effect=ValueError("private fixture")):
            with self.assertRaisesRegex(SystemExit, "Docker Engine API >= 1.44"):
                setup.preflight.check_daemon_api(["docker"], {})

    def test_compose_healthcheck_render_qualified(self):
        model = {"services": {role: {"healthcheck": {"interval": "15s", "start_interval": "2s",
                  "start_period": period, "timeout": timeout, "retries": retries}}
                 for role,period,timeout,retries in (("pg","30s","2s",4),("valkey","20s","2s",3),("app","30s","4s",3))}}
        setup.preflight.check_healthcheck_render(model)
        for role in ("pg","valkey","app"):
            for key in ("start_interval", "interval", "start_period", "timeout", "retries"):
                with self.subTest(role=role, key=key):
                    bad=json.loads(json.dumps(model))
                    del bad["services"][role]["healthcheck"][key]
                    with self.assertRaisesRegex(SystemExit, "Compose must support and preserve healthcheck.start_interval"):
                        setup.preflight.check_healthcheck_render(bad)
        for override in ({"interval":"2s"}, {"start_interval":"1s"}, {"disable":True}, {"retries":30}):
            bad=json.loads(json.dumps(model))
            bad["services"]["pg"]["healthcheck"].update(override)
            with self.assertRaisesRegex(SystemExit, "Compose must support and preserve healthcheck.start_interval"):
                setup.preflight.check_healthcheck_render(bad)

    def test_lan_candidate_filter(self):
        links = [
            {"flags": ["UP"], "link_type": "ether", "addr_info": [{"local": "192.168.10.2", "prefixlen": 24, "scope": "global"}]},
            {"flags": ["UP"], "link_type": "ether", "linkinfo": {"info_kind": "veth"}, "addr_info": [{"local": "10.1.2.3", "prefixlen": 24, "scope": "global"}]},
            {"flags": ["UP"], "link_type": "ether", "addr_info": [{"local": "172.17.0.1", "prefixlen": 16, "scope": "global"}]},
            {"flags": [], "link_type": "ether", "addr_info": [{"local": "192.168.2.2", "prefixlen": 24, "scope": "global"}]},
        ]
        self.assertEqual(setup.lan_candidates(links, [ipaddress.ip_network("172.17.0.0/16")]), ["192.168.10.2"])

    def test_network_selection_avoids_overlap(self):
        blocked = [ipaddress.ip_network("10.253.0.0/24")]
        one = setup.choose_subnet(blocked)
        two = setup.choose_subnet(blocked + [one])
        self.assertFalse(any(one.overlaps(n) for n in blocked))
        self.assertFalse(two.overlaps(one))

    def test_config_roundtrip_and_modes(self):
        for egress, public in [(None,None), ("10.253.2.0/24",None),
                               ("10.253.2.0/24",("https://8.8.8.8:24443","19443","/tmp/public-tls"))]:
            with self.subTest(egress=egress, public=public), tempfile.TemporaryDirectory() as tmp:
                values = setup.make_config(ROOT, "192.168.10.2", "18443", "https://192.168.10.2:18443", "/tmp/lan-tls", "10.253.1.0/24", egress, public)
                cfg = Path(tmp)/".env"
                setup.write_config(cfg, values)
                actual, access, sources, files = install_plan.read_config(ROOT, cfg)
                self.assertEqual(actual, values)
                self.assertEqual(actual["YLREADER_V2_PG_IP"],"10.253.1.10")
                self.assertEqual(actual["YLREADER_V2_VALKEY_IP"],"10.253.1.11")
                self.assertEqual(cfg.stat().st_mode & 0o777, 0o600)
                self.assertEqual(access, "dual" if public else "lan-only")
                self.assertEqual(sources, "enabled" if egress else "disabled")
                self.assertEqual(files, ["compose.yaml"] + (["compose.public.yaml"] if public else []) + (["compose.source-egress.yaml"] if egress else []))
                secrets = [v for k,v in values.items() if k.endswith("_PASSWORD") or k == "YLREADER_HEADER_KEY"]
                self.assertEqual(len(set(secrets)), 6)
                self.assertTrue(all(len(v)>=24 for v in secrets))
                seed = values["YLREADER_SEED_PASSWORD"]
                self.assertTrue(any(c.isupper() for c in seed) and any(c.islower() for c in seed) and any(c.isdigit() for c in seed))
                self.assertEqual(len(base64.b64decode(values["YLREADER_HEADER_KEY"],validate=True)),32)
                old = cfg.read_bytes()
                with self.assertRaises(FileExistsError):
                    setup.write_config(cfg, values)
                self.assertEqual(cfg.read_bytes(), old)

    def test_unsafe_lan_and_subnet_refused(self):
        args = (ROOT, "0.0.0.0", "18443", "https://0.0.0.0:18443", "/tmp/tls", "10.253.1.0/24", None, None)
        with self.assertRaises(ValueError):
            setup.make_config(*args)
        with self.assertRaises(ValueError):
            setup.make_config(ROOT, "192.168.1.2", "18443", "https://192.168.1.2:18443", "/tmp/tls", "10.253.1.0/24", "10.253.1.0/24", None)

        with self.assertRaisesRegex(ValueError,"private subnet"):
            setup.make_config(ROOT, "192.168.1.2", "18443", "https://192.168.1.2:18443", "/tmp/tls", "10.253.1.0/29", None, None)

    def test_confirmation_is_explicit(self):
        with patch("builtins.input",return_value=""):
            with self.assertRaises(ValueError):
                setup.confirm("boundary")
        with patch("builtins.input",return_value="YES"):
            setup.confirm("boundary")

    def test_existing_config_directory_refused(self):
        with tempfile.TemporaryDirectory() as tmp:
            p=Path(tmp)
            with self.assertRaises(ValueError):
                setup.check_new_directory(p,ROOT)
            setup.check_new_directory(p/"new",ROOT)
            (p/".git").mkdir()
            with self.assertRaisesRegex(ValueError,"outside the package and Git worktrees"):
                setup.check_new_directory(p/"new",ROOT)


    def test_wrapper_order_and_explicit_pull(self):
        # Fixture-only orchestration: no real Docker or sockets; actual config parser.
        for pull, digest_mode in (("no","direct"), ("yes","direct"), ("no","checksums"), ("no","prompt")):
            with self.subTest(pull=pull, digest_mode=digest_mode), tempfile.TemporaryDirectory() as tmp:
                base=Path(tmp); pkg=base/"package"; pkg.mkdir()
                shutil.copyfile(ROOT/"env.example",pkg/"env.example")
                (pkg/"IMAGE-IDENTITIES.json").write_text((ROOT.parent/"locks/image-identities.json").read_text())
                archive=base/"candidate.zip"; archive.write_bytes(b"fixture")
                config=base/"cfg"
                calls=[]
                def step(label, command, extra_env=None):
                    calls.append((label, command, extra_env))
                links=[{"flags":["UP"],"link_type":"ether","addr_info":[{"local":"192.168.10.2","prefixlen":24,"scope":"global"}]}]
                def reply(label,default=None):
                    if label.startswith("LAN TLS"):
                        return "existing"
                    if label.startswith("Existing absolute LAN"):
                        return "/tmp/existing-tls"
                    if label.startswith("Pull four fixed"):
                        return pull
                    if "SHA256" in label:
                        return "a"*64
                    return default
                buf=io.StringIO()
                argv=["setup.py","--archive",str(archive),"--config-dir",str(config)]
                if digest_mode=="direct":
                    argv += ["--sha256","a"*64]
                elif digest_mode=="checksums":
                    sums=base/"SHA256SUMS"
                    sums.write_text("a"*64+"  candidate.zip\n"+"b"*64+"  IMAGE-IDENTITIES.json\n")
                    argv += ["--checksums",str(sums)]
                with patch.object(setup,"ROOT",pkg), patch.object(sys,"argv",argv), patch.object(setup.preflight,"verify_archive") as v, patch.object(setup.preflight,"host_inputs",return_value=(links,[],[])), patch.object(setup,"ask",side_effect=reply), patch.object(setup,"confirm"), patch.object(setup,"run_step",side_effect=step), contextlib.redirect_stdout(buf):
                    setup.main()
                v.assert_called_once_with(pkg,archive,"a"*64)
                labels=[x[0] for x in calls]
                self.assertEqual(labels,["Check fresh project ownership","Verify generated configuration (no services)"]+([f"Pull fixed {i}" for i in ("app","worker","pg","valkey")] if pull=="yes" else [])+["Check loaded fixed image identities","Install using qualified fresh startup chain","Verify installed App configuration and service status"])
                self.assertIn("--check-loaded",calls[-3][1])
                for command in (calls[1][1],calls[-3][1]):
                    self.assertEqual(command[command.index("--sha256")+1],"a"*64)
                self.assertEqual(calls[-2][2],{"YLREADER_INSTALL_SHA256":"a"*64})
                values,_,_,_=install_plan.read_config(pkg,config/".env")
                for k,v in values.items():
                    if k.endswith("_PASSWORD") or k=="YLREADER_HEADER_KEY":
                        self.assertNotIn(v,buf.getvalue())
                self.assertEqual(values["YLREADER_V2_LAN_BIND_IP"],"192.168.10.2")

    def test_actual_bad_digest_stops_before_project_or_config(self):
        with tempfile.TemporaryDirectory() as tmp:
            base=Path(tmp); archive=base/"candidate.zip"; archive.write_bytes(b"bad")
            cfg=base/"private"
            argv=["setup.py","--archive",str(archive),"--sha256","0"*64,"--config-dir",str(cfg)]
            with patch.object(sys,"argv",argv), patch.object(setup,"run_step") as run:
                with self.assertRaisesRegex(SystemExit,"archive SHA256 mismatch"):
                    setup.main()
                run.assert_not_called()
            self.assertFalse(cfg.exists())

    def test_step_failure_does_not_echo_output(self):
        secret="SyntheticOnlySecret123"
        out=io.StringIO()
        with patch.object(setup.subprocess,"run",return_value=SimpleNamespace(returncode=1,stdout=secret.encode(),stderr=secret.encode())), contextlib.redirect_stdout(out), contextlib.redirect_stderr(out):
            with self.assertRaises(ValueError):
                setup.run_step("fixture step",["ignored"])
        self.assertNotIn(secret,out.getvalue())
        self.assertIn("exit 1",out.getvalue())

    def test_real_openssl_lan_ca_and_leaf(self):
        # Real OpenSSL, synthetic TLS only. GID assignment needs target administrator;
        # here mock just chown, verify the real certificate/key and file mode.
        with tempfile.TemporaryDirectory() as tmp:
            base=Path(tmp)
            with patch.object(setup.os,"chown"):
                setup.local_ca(base,"192.168.10.2")
            tls=base/"lan-tls"
            self.assertEqual({p.name for p in tls.iterdir()},{"ca.pem","fullchain.pem","key.pem"})
            self.assertEqual((base/"private-ca/ca.key").stat().st_mode&0o777,0o600)
            self.assertEqual((tls/"key.pem").stat().st_mode&0o777,0o640)
            for host in ("192.168.10.2","127.0.0.1"):
                result=subprocess.run(["/usr/bin/openssl","verify","-no-CAfile","-no-CApath","-no-CAstore","-CAfile",str(tls/"ca.pem"),"-purpose","sslserver","-verify_ip",host,str(tls/"fullchain.pem")],capture_output=True)
                self.assertEqual(result.returncode,0,result.stderr)
            bad=subprocess.run(["/usr/bin/openssl","verify","-CAfile",str(tls/"ca.pem"),"-verify_ip","192.168.10.3",str(tls/"fullchain.pem")],capture_output=True)
            self.assertNotEqual(bad.returncode,0)
            key=subprocess.check_output(["/usr/bin/openssl","pkey","-in",str(tls/"key.pem"),"-pubout"])
            cert=subprocess.check_output(["/usr/bin/openssl","x509","-in",str(tls/"fullchain.pem"),"-pubkey","-noout"])
            self.assertEqual(key,cert)


    def test_checksums_refuses_invalid_input_before_any_side_effect(self):
        with tempfile.TemporaryDirectory() as tmp:
            base=Path(tmp); pkg=base/"package"; pkg.mkdir()
            archive=base/"candidate.zip"; archive.write_bytes(b"fixture")
            internal=pkg/"SHA256SUMS"; internal.write_text("a"*64+"  candidate.zip\n")
            sums=base/"SHA256SUMS"
            link=base/"link"; link.symlink_to(sums)
            inside=base/"inside"; inside.symlink_to(pkg, target_is_directory=True)
            configs = [
                (internal,None), (inside/"SHA256SUMS",None), (link,None),
                (sums,"a"*64+"  other.zip\n"),
                (sums,"a"*64+"  candidate.zip\n"+"b"*64+"  candidate.zip\n"),
                (sums,"A"*64+"  candidate.zip\n"),
                (sums,"a"*64+" candidate.zip\n"),
                (sums,"a"*64+"  candidate.zip\nmalformed\n"),
                (sums,"a"*64+"  ../candidate.zip\n"),
                (base,None),
            ]
            for path, content in configs:
                with self.subTest(path=path,content=content):
                    sums.write_text(content if content is not None else "a"*64+"  candidate.zip\n")
                    cfg=base/"private"
                    argv=["setup.py","--archive",str(archive),"--checksums",str(path),"--config-dir",str(cfg)]
                    with patch.object(setup,"ROOT",pkg), patch.object(sys,"argv",argv), patch.object(setup.preflight,"verify_archive") as verify, patch.object(setup,"run_step") as run:
                        with self.assertRaises(setup.SetupError):
                            setup.main()
                        verify.assert_not_called()
                        run.assert_not_called()
                    self.assertFalse(cfg.exists())

    def test_mutually_exclusive_digest_options(self):
        with patch.object(sys,"argv",["setup.py","--archive","ignored.zip","--sha256","a"*64,"--checksums","SHA256SUMS"]), patch.object(setup,"run_step") as run, contextlib.redirect_stderr(io.StringIO()):
            with self.assertRaises(SystemExit) as result:
                setup.main()
            self.assertEqual(result.exception.code,2)
            run.assert_not_called()

    def test_safe_cli_refusal_and_generic_exception(self):
        secret="SyntheticOnlySecret123"
        for error,expected in [(setup.SetupError("operator confirmation not supplied"),"REFUSE: operator confirmation not supplied"),(ValueError(secret),None),(OSError(secret),None),(subprocess.SubprocessError(secret),None)]:
            with self.subTest(error=type(error)), patch.object(setup,"main",side_effect=error), contextlib.redirect_stderr(io.StringIO()) as out:
                self.assertEqual(setup.cli(),1)
                self.assertIn("Setup stopped; no automatic cleanup or retry.",out.getvalue())
                self.assertNotIn(secret,out.getvalue())
                if expected:
                    self.assertIn(expected,out.getvalue())
                else:
                    self.assertNotIn("REFUSE:",out.getvalue())

    def test_missing_digest_and_pull_confirmation_are_not_defaulted(self):
        with patch("builtins.input",return_value=""):
            with self.assertRaises(setup.SetupError):
                setup.ask("Trusted external ZIP SHA256")
            with self.assertRaises(setup.SetupError):
                setup.ask("Pull four fixed images (yes/no)")

if __name__ == "__main__":
    unittest.main(verbosity=2)
