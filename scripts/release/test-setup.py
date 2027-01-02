#!/usr/bin/env python3
"""Offline tests for the easy-deploy wrapper; no Docker daemon or installs."""
import base64
import errno
import importlib.util
import contextlib
import io
import json
import hashlib
import re
import shutil
import stat
from types import SimpleNamespace
import ipaddress
from pathlib import Path
import subprocess
import socket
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


ORIGINAL_INSPECT=setup.preflight.inspect_loaded_roles
ORIGINAL_CHECK=setup.preflight.check_daemon_api
ORIGINAL_COMPOSE=setup.preflight.check_compose_version

def image_reply(test,cmd,ids,version,bad=None):
    role=next(r for r,v in ids.items() if v["ref"]==cmd[-1])
    platform=tuple(map(int,version.split("."))) >= (1,49)
    expected=["image","inspect"]+(["--platform","linux/amd64"] if platform else [])+[ids[role]["ref"]]
    if not platform and "--platform" in cmd:
        return SimpleNamespace(returncode=1,stdout=b"")
    test.assertEqual(cmd[-len(expected):],expected)
    im=ids[role]
    entry={"Os":"linux","Architecture":"amd64","RootFS":{"Layers":im["diff_ids"]},"RepoDigests":[im["ref"]],"Id":im["config_digest"]}
    if bad and role=="app":
        key,value=bad
        entry[key]=value
    return SimpleNamespace(returncode=0,stdout=json.dumps([entry]).encode())

class SetupTest(unittest.TestCase):
    def test_synology_postgres_init_hook(self):
        hook = ROOT.parents[3] / "deploy/synology/bootstrap-postgres.sh"
        self.assertEqual(hook.read_bytes(), (ROOT.parents[1] / "bootstrap-postgres.sh").read_bytes())
        for shell in ("sh", "bash"):
            subprocess.run([shell, "-n", hook], check=True)
            for secret, ok in (("a"*24, True), ("b"*23, False), ("!"*24, False)):
                with self.subTest(shell=shell, valid=ok):
                    # PostgreSQL sources non-executable hooks. Stub psql, never contact a database.
                    result = subprocess.run([shell, "-c", 'psql() { cat; }; . "$1"', shell, hook],
                        env={"YLREADER_MIGRATOR_PASSWORD":"m"*24, "YLREADER_APP_PASSWORD":secret,
                             "POSTGRES_USER":"fixture", "POSTGRES_DB":"ylreader_v2"},
                        capture_output=True, text=True)
                    self.assertEqual(result.returncode, 0 if ok else 1, result.stderr)
                    self.assertEqual("CREATE ROLE ylreader_app" in result.stdout, ok)

    def test_r2_ops04_missing_requires_exact_ref_and_exit_one(self):
        ref="fixture.invalid/app@sha256:"+"a"*64
        for template in ("Error: No such image: {}", "Error response from daemon: No such image: {}",
                         "Error response from daemon: image {} not found"):
            for status,reported in ((1,ref.replace(".","x")), (1,ref+"-extra"), (2,ref), (125,ref), (-9,ref)):
                reply=SimpleNamespace(returncode=status,stdout=b"[]",stderr=template.format(reported).encode())
                with self.subTest(status=status,stderr=reply.stderr), patch.object(setup.preflight.subprocess,"run",return_value=reply):
                    with self.assertRaises(SystemExit): setup.preflight.inspect_image(["docker"],{},ref,(1,57))

    def test_r2_ops05_short_lan_name_rejected_before_resolving_or_writing(self):
        with patch.object(setup.preflight,"resolve_lan") as resolve:
            code,_,values,out=self.run_eu3_fixture("advanced",["lan-only","","n","existing","/tmp/lan-tls","https://myserver:18443","y"],
                                                   tls_check=lambda *_:None,unused_answers=("y",))
        self.assertEqual(code,1,out)
        self.assertIsNone(values)
        resolve.assert_not_called()

    def test_batch7_y016_inspect_matrix(self):
        ids=json.loads((ROOT.parent/"locks/image-identities.json").read_text())["images"]
        for version in ("1.44","1.48","1.49","1.57"):
            for bad in (None,("Architecture","arm64"),("Os","windows"),("RepoDigests",["wrong"]),("RepoDigests",ids["app"]["ref"]),("RootFS",{"Layers":[]}),("Id","wrong")):
                with self.subTest(api=version,bad=bad), patch.object(setup.preflight,"json_cmd",return_value=version), patch.object(setup.preflight.subprocess,"run",side_effect=lambda cmd,**kw:image_reply(self,cmd,ids,version,bad)):
                    if bad:
                        with self.assertRaises(SystemExit): setup.preflight.inspect_loaded_roles(["docker"],{},ids)
                    else:
                        self.assertEqual(set(setup.preflight.inspect_loaded_roles(["docker"],{},ids)),set(ids))
    def test_audit_p2_3_advanced_exhausted_pool(self):
        with patch.object(setup,"choose_subnet",side_effect=setup.SetupError("exhausted")):
            code,_,values,out=self.run_eu3_fixture("advanced",["lan-only","","y","10.90.1.0/24","10.90.2.0/24","generate","y"])
        self.assertEqual(code,0,out)
        self.assertEqual(values["YLREADER_V2_SUBNET"],"10.90.1.0/24")
        self.assertEqual(values["YLREADER_V2_EGRESS_SUBNET"],"10.90.2.0/24")

    def test_audit_p2_4_existing_lan_resolve_before_write(self):
        with patch.object(setup.preflight,"resolve_lan",side_effect=SystemExit("REFUSE: mismatch")) as resolve:
            code,_,values,out=self.run_eu3_fixture("advanced",["lan-only","","n","existing","/tmp/lan-tls","https://example.invalid:18443","y"],tls_check=lambda *_:None,unused_answers=("y",))
        self.assertEqual(code,1,out)
        self.assertIsNone(values)
        resolve.assert_called_once()

    def test_audit_p2_5_image_read_errors_refuse(self):
        ids=json.loads((ROOT.parent/"locks/image-identities.json").read_text())["images"]
        for error in (subprocess.TimeoutExpired("inspect",30),OSError("unavailable")):
            with self.subTest(error=type(error)),patch.object(setup.preflight.subprocess,"run",side_effect=error):
                with self.assertRaises(SystemExit):setup.preflight.inspect_loaded_roles(["docker"],{},ids,(1,57))
        for reply in (SimpleNamespace(returncode=1,stdout=b"",stderr=b"permission denied"),SimpleNamespace(returncode=0,stdout=b"bad")):
            with self.subTest(reply=reply),patch.object(setup.preflight.subprocess,"run",return_value=reply):
                with self.assertRaises(SystemExit):setup.preflight.inspect_loaded_roles(["docker"],{},ids,(1,57))
        for stdout,stderr in (
            (b"",b"Error response from daemon: No such image: fixture"),
            (b"[]\n",b"Error response from daemon: No such image: fixture\n"),
            (b"[]\n",b"Error: No such image: fixture\n"),
            (b"[]\n",b"Error response from daemon: image fixture not found\n"),
        ):
            def missing(cmd,**kwargs):
                return SimpleNamespace(returncode=1,stdout=stdout,stderr=stderr.replace(b"fixture",cmd[-1].encode()))
            with self.subTest(stdout=stdout,stderr=stderr),patch.object(setup.preflight.subprocess,"run",side_effect=missing):
                self.assertEqual(setup.preflight.inspect_loaded_roles(["docker"],{},ids,(1,57)),[])
        # Real Docker Engine strips docker.io/library/ and docker.io/ from familiar names in No such image stderr.
        def missing_familiar(cmd,**kwargs):
            ref=cmd[-1]
            if ref.startswith("docker.io/library/"): reported=ref.removeprefix("docker.io/library/")
            elif ref.startswith("docker.io/"): reported=ref.removeprefix("docker.io/")
            else: reported=ref
            return SimpleNamespace(returncode=1,stdout=b"[]\n",stderr=f"Error response from daemon: No such image: {reported}\n".encode())
        with patch.object(setup.preflight.subprocess,"run",side_effect=missing_familiar):
            self.assertEqual(setup.preflight.inspect_loaded_roles(["docker"],{},ids,(1,57)),[])
        # Classic graphdriver daemons on API >= 1.49 may reject --platform on inspect; fall back to unflagged inspect.
        calls=[]
        def classic_platform_fallback(cmd,**kwargs):
            calls.append(cmd)
            if "--platform" in cmd:
                return SimpleNamespace(returncode=1,stdout=b"[]\n",stderr=b"Error response from daemon: --platform is only supported when using the containerd image store\n")
            return missing_familiar(cmd,**kwargs)
        with patch.object(setup.preflight.subprocess,"run",side_effect=classic_platform_fallback):
            self.assertEqual(setup.preflight.inspect_loaded_roles(["docker"],{},ids,(1,57)),[])
        self.assertEqual(len(calls),8)
        self.assertTrue(all("--platform" not in c for c in calls[1::2]))
        for stdout,stderr in (
            (b"unexpected",b"Error: No such image: fixture\n"),
            (b"unexpected",b"Error response from daemon: No such image: fixture\n"),
            (b"[]\n",b"Error: No such image: fixture\npermission denied\n"),
            (b"[]\n",b"Error response from daemon: image fixture not found\npermission denied\n"),
        ):
            with self.subTest(stdout=stdout,stderr=stderr),patch.object(setup.preflight.subprocess,"run",return_value=SimpleNamespace(returncode=1,stdout=stdout,stderr=stderr)):
                with self.assertRaisesRegex(SystemExit,"Docker image inspection unavailable"):
                    setup.preflight.inspect_loaded_roles(["docker"],{},ids,(1,57))

    def test_audit_p2_6_manual_seed_categories(self):
        with tempfile.TemporaryDirectory() as tmp:
            p=Path(tmp)/".env"
            values=setup.make_config(ROOT,"192.168.1.24","18443","https://192.168.1.24:18443","/tmp/tls","10.253.1.0/24","10.253.2.0/24",None)
            values["YLREADER_SEED_PASSWORD"]="A"*32
            setup.write_config(p,values)
            args=SimpleNamespace(project_name="fixture",archive=Path(tmp)/"fixture.zip",sha256="a"*64,env_file=p,check_loaded=False)
            with patch.object(setup.preflight,"a",args,create=True),patch.object(setup.preflight,"verify_archive"),patch.object(setup.preflight,"exact_origin",side_effect=SystemExit("later guard reached")):
                with self.assertRaisesRegex(SystemExit,"SEED_PASSWORD character classes"):
                    setup.preflight.config()

    def test_audit_p2_7_hardlink_config(self):
        with tempfile.TemporaryDirectory() as tmp:
            p=Path(tmp)/".env"
            values=setup.make_config(ROOT,"192.168.1.24","18443","https://192.168.1.24:18443","/tmp/tls","10.253.1.0/24","10.253.2.0/24",None)
            setup.write_config(p,values)
            (p.parent/"alias").hardlink_to(p)
            with self.assertRaises(ValueError):setup.read_config(ROOT,p)

    def test_batch7_y016_setup_matrix(self):
        for version in ("1.44","1.48","1.49","1.57"):
            with self.subTest(api=version):
                source="disabled" if version=="1.44" else "enabled"
                code,_,values,out=self.run_eu3_fixture("quick",["y"],api_version=version,source_mode=source)
                self.assertEqual(code,0,out)
                self.assertEqual(values["YLREADER_V2_SOURCE_MODE"],source)
                self.assertEqual("YLREADER_V2_EGRESS_SUBNET" in values,source=="enabled")
                self.assertIn("Docker Engine API "+("≥ 1.44" if source=="disabled" else "≥ 1.48"),out)
                self.assertIn("本地已就绪 4/4",out)
                print("SETUP_MATRIX_PASS",version,source)
    def test_batch7_y016_setup_refuses_low_api(self):
        for version,source in (("1.42","disabled"),("1.42","enabled")):
            with self.subTest(api=version,source=source):
                code,_,values,out=self.run_eu3_fixture("quick",[],api_version=version,source_mode=source)
                self.assertEqual(code,1,out)
                self.assertIsNone(values)
                self.assertIn("Docker Engine 版本过低",out)
                print("SETUP_MATRIX_REFUSE",version,source)
    def test_disabled_egress_still_needs_start_interval(self):
        for api in ("1.44","1.48"):
            for version, mode in [((2,20,1),"compat"), ((2,20,2),"modern")]:
                with self.subTest(api=api, compose=version):
                    code,_,values,out=self.run_eu3_fixture("quick",["y"],api_version=api,
                        compose_version=version,source_mode="disabled")
                    self.assertEqual(code,0,out)
                    self.assertEqual(values.get("YLREADER_V2_COMPAT_MODE","modern"),mode)

    def test_synology_gui_maintenance_contract(self):
        gui = ROOT.parents[3] / "deploy/synology"
        doc = (gui / "README.md").read_text()
        self.assertNotIn("清理并重新构建", doc)
        for instruction in ("禁止使用", "备份", "up -d", "username-acl-enable", "--instance="):
            self.assertIn(instruction, doc)
        config = json.loads(subprocess.check_output(["docker","compose","--env-file",str(gui/".env.example"),
            "-f",str(gui/"docker-compose.yml"),"config","--format","json"]))
        services = config["services"]
        self.assertEqual(services["migrate"]["environment"]["YLREADER_V2_FRESH_USERNAME_ACL"],"1")
        self.assertNotIn("YLREADER_V2_FRESH_USERNAME_ACL",services["app"]["environment"])
        self.assertEqual(services["app"]["depends_on"]["migrate"]["condition"],"service_completed_successfully")

    def test_synology_sa6400_compat_mode_setup(self):
        for version,source in (("1.43","enabled"),("1.43","disabled"),("1.47","enabled")):
            with self.subTest(api=version,source=source):
                code,_,values,out=self.run_eu3_fixture("quick",["y"],api_version=version,source_mode=source)
                self.assertEqual(code,0,out)
                self.assertEqual(values["YLREADER_V2_COMPAT_MODE"],"compat")
                self.assertEqual(values["YLREADER_V2_SOURCE_MODE"],source)
                self.assertIn("兼容模式",out)
    def test_synology_compose_version_and_text_ip_fallback(self):
        for ver,ok in (("v2.20.1-6047-g6817716",True),("2.20.0",True),("2.19.9",False),("1.29.2",False)):
            with patch.object(setup.preflight.subprocess,"run",return_value=SimpleNamespace(returncode=0,stdout=(ver+"\n").encode())):
                if ok:
                    setup.preflight.check_compose_version(["docker"],{},True,compat=True)
                else:
                    with self.assertRaisesRegex(SystemExit,"Docker Compose >= 2.20.0"):
                        setup.preflight.check_compose_version(["docker"],{},True,compat=True)
        link_text=(
            "1: lo: <LOOPBACK,UP,LOWER_UP> mtu 65536 qdisc noqueue state UNKNOWN mode DEFAULT group default\\    link/loopback 00:00:00:00:00:00 brd 00:00:00:00:00:00\n"
            "2: ovs_eth0: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500 qdisc noqueue state UP mode DEFAULT group default\\    link/ether aa:bb:cc:dd:ee:ff brd ff:ff:ff:ff:ff:ff openvswitch\n"
        )
        addr_text=(
            "1: lo    inet 127.0.0.1/8 scope host lo\n"
            "2: ovs_eth0    inet 192.168.1.50/24 brd 192.168.1.255 scope global ovs_eth0\n"
        )
        route_text="default via 192.168.1.1 dev ovs_eth0\n192.168.1.0/24 dev ovs_eth0 proto kernel scope link src 192.168.1.50\n"
        links=setup.preflight._parse_text_links(link_text,addr_text)
        routes=setup.preflight._parse_text_routes(route_text)
        self.assertEqual(setup.lan_candidates(links,[]),["192.168.1.50"])
        self.assertIn({"dst":"192.168.1.0/24"},routes)
    def test_batch7_y041_pull_retry(self):
        code,_,_,_=self.run_eu3_fixture("quick",["y"],missing=("app","worker"),fail_pull=True)
        self.assertEqual(code,1)
    def test_batch7_y043_public_bind(self):
        code,_,_,out=self.run_eu3_fixture("dual",["https://8.8.8.8:8510","","","y"],loopback_only=True)
        self.assertEqual(code,0,out)
        with socket.socket() as held:
            held.bind(("127.0.0.1",0)); port=held.getsockname()[1]
            self.assertFalse(setup.preflight.check_port_available("127.0.0.2",port))
            self.assertTrue(setup.preflight.check_bind_port_available("127.0.0.2",port))
            with socket.socket() as lan:
                lan.bind(("127.0.0.2",port))
                self.assertFalse(setup.preflight.check_bind_port_available("127.0.0.2",port))
    def test_batch7_y042_compose_grace(self):
        repo=ROOT.parents[3]
        with tempfile.TemporaryDirectory() as tmp:
            cfg=Path(tmp)/"fixture.env"
            # Reuse CI's parser-only fixture, no daemon, no credentials.
            fixture=(repo/"scripts/release/ci-v2.sh").read_text().split("<<'FIXTURE'\n",1)[1].split("\nFIXTURE",1)[0]
            cfg.write_text(fixture+"\nYLREADER_V2_LAN_BIND_IP=192.168.10.2\n")
            for file in (repo/"compose.v2.yaml", ROOT/"compose.yaml"):
                with self.subTest(file=file.name):
                    result=subprocess.run(["/usr/bin/docker","--host","unix:///nonexistent-ylr.sock","compose","--env-file",str(cfg),"-f",str(file),"config","--format","json"],env=setup.env(),capture_output=True,text=True)
                    self.assertEqual(result.returncode,0,result.stderr)
                    self.assertEqual(json.loads(result.stdout)["services"]["app"].get("stop_grace_period"),"1m5s")


    def test_eu3_ask_defaults_and_bounded_required(self):
        with patch("builtins.input",return_value="") as prompt:
            self.assertEqual(setup.ask("端口","18443"),"18443")
            self.assertIn("[默认：18443]",prompt.call_args.args[0])
        for replies, expected in ((["","  ","value"],"value"), ([""]*3,None), ([EOFError()],None)):
            with self.subTest(replies=replies), patch("builtins.input",side_effect=replies) as prompt, contextlib.redirect_stdout(io.StringIO()):
                if expected:
                    self.assertEqual(setup.ask("required"),expected)
                else:
                    with self.assertRaisesRegex(setup.SetupError,"缺少必填输入"):
                        setup.ask("required")
                self.assertEqual(prompt.call_count,len(replies))

    def test_eu3_public_origin_reprompts(self):
        for replies, expected in ((["","192.168.1.1","https://8.8.8.8:8510"],"https://8.8.8.8:8510"),
                                  (["https://192.168.1.1","https://224.1.2.3","https://8.8.8.8/path"],None),
                                  (["https://[::1]","http://8.8.8.8","https://8.8.8.8:0"],None),
                                  ([EOFError()],None)):
            with self.subTest(replies=replies), patch("builtins.input",side_effect=replies) as prompt, contextlib.redirect_stdout(io.StringIO()):
                if expected:
                    self.assertEqual(setup.ask_public_origin(), expected)
                else:
                    with self.assertRaisesRegex(setup.SetupError,"公网访问地址格式无效"):
                        setup.ask_public_origin()
                self.assertEqual(prompt.call_count,len(replies))

    def run_eu3_fixture(self, mode, replies, *, busy=(), tls_check=None, real_certs=False, api_version=None, compose_version=None, missing=(), fail_pull=False, loopback_only=False, source_mode="enabled", unused_answers=()):
        with tempfile.TemporaryDirectory() as tmp, contextlib.ExitStack() as stack:
            base=Path(tmp); pkg=base/"pkg"; pkg.mkdir()
            shutil.copyfile(ROOT/"env.example",pkg/"env.example")
            shutil.copyfile(ROOT.parent/"locks/image-identities.json",pkg/"IMAGE-IDENTITIES.json")
            archive=base/"fixture.zip"; archive.write_bytes(b"fixture"); cfg=base/"cfg"
            (base/"empty-tls").mkdir()
            argv=["setup.py","--archive",str(archive),"--sha256","a"*64,"--config-dir",str(cfg),"--source-mode",source_mode]
            if mode: argv += ["--mode",mode]
            links=[{"flags":["UP"],"link_type":"ether","addr_info":[{"local":"192.168.10.2","prefixlen":24,"scope":"global"}]}]
            for name,value in {"ROOT":pkg}.items(): stack.enter_context(patch.object(setup,name,value))
            stack.enter_context(patch.object(sys,"argv",argv))
            for name,value in {"verify_archive":None,"host_inputs":(links,[{"dst":"10.253.0.0/24"}],[]),
                               "check_daemon_api":(1,57),"check_compose_version":None,"direct_routing_guard":None,
                               "inspect_loaded_roles":["app","worker","pg","valkey"]}.items():
                stack.enter_context(patch.object(setup.preflight,name,return_value=value))
            stack.enter_context(patch.object(setup.preflight,"check_port_available",side_effect=lambda lan,port: port not in busy and not (loopback_only and port==19443)))
            stack.enter_context(patch.object(setup.preflight,"check_bind_port_available",side_effect=lambda lan,port: port not in busy,create=True))
            if compose_version:
                stack.enter_context(patch.object(setup.preflight,"check_compose_version",side_effect=ORIGINAL_COMPOSE))
                stack.enter_context(patch.object(setup.preflight,"compose_version",return_value=compose_version))
            if api_version:
                stack.enter_context(patch.object(setup.preflight,"check_daemon_api",side_effect=ORIGINAL_CHECK))
                # Real image-role inspection, with a fake daemon that rejects unsupported flags.
                original_inspect=ORIGINAL_INSPECT
                stack.enter_context(patch.object(setup.preflight,"inspect_loaded_roles",side_effect=original_inspect))
                version_probe=stack.enter_context(patch.object(setup.preflight,"json_cmd",return_value=api_version))
                ids=json.loads((pkg/"IMAGE-IDENTITIES.json").read_text())["images"]
                stack.enter_context(patch.object(setup.preflight.subprocess,"run",side_effect=lambda cmd,**kw: image_reply(self,cmd,ids,api_version)))
            elif missing:
                stack.enter_context(patch.object(setup.preflight,"inspect_loaded_roles",return_value=[r for r in ("app","worker","pg","valkey") if r not in missing]))
            if tls_check is not None:
                stack.enter_context(patch.object(setup.preflight,"check_tls",side_effect=tls_check))
            stack.enter_context(patch.object(setup.os,"geteuid",return_value=0))
            stack.enter_context(patch.object(setup.os,"chown"))
            if not real_certs:
                stack.enter_context(patch.object(setup,"local_ca"))
                stack.enter_context(patch.object(setup,"public_ca"))
            # Real OpenSSL optionally runs for generated certificates; every other subprocess is mocked.
            original=setup.run_step; calls=[]
            def step(label, command, extra_env=None, stream=False):
                calls.append(label)
                if label.startswith("拉取固定镜像"):
                    if fail_pull and label.endswith("worker"):
                        raise setup.SetupError("synthetic pull failure")
                    if fail_pull:
                        self.assertFalse(cfg.exists(),"pull must precede config creation")
                if real_certs and command[0]=="/usr/bin/openssl":
                    return original(label,command,extra_env,stream)
            stack.enter_context(patch.object(setup,"run_step",side_effect=step))
            prompts=[]; answers=iter(replies)
            def reply(label):
                self.assertFalse(cfg.exists(),"configuration must not exist before final confirmation")
                prompts.append(label)
                answer=next(answers)
                return str(answer).replace("{base}",str(base))
            stack.enter_context(patch("builtins.input",side_effect=reply))
            out=io.StringIO(); stack.enter_context(contextlib.redirect_stdout(out)); stack.enter_context(contextlib.redirect_stderr(out))
            code=setup.cli()
            if api_version:
                self.assertGreaterEqual(version_probe.call_count,1)
                self.assertEqual(version_probe.call_args.args[0],setup.DOCKER+["version","--format","{{json .Server.APIVersion}}"])
            self.assertEqual(list(answers),list(unused_answers),"unexpected unused answers")
            values=None
            if cfg.exists() and (cfg/".env").exists():
                values,_,_,_=install_plan.read_config(pkg,cfg/".env")
                for key,val in values.items():
                    if key.endswith("_PASSWORD") or key=="YLREADER_HEADER_KEY":
                        self.assertNotIn(val,out.getvalue())
            if code:
                self.assertFalse(cfg.exists(),"early refusal must not leave partial config")
                self.assertEqual(calls,["核对新项目资源归属"]+(["拉取固定镜像 app","拉取固定镜像 worker"] if fail_pull else []))
                if fail_pull:
                    setup.check_new_directory(cfg,pkg)
            if real_certs and code==0:
                self.assertTrue((cfg/"lan-tls/ca.pem").is_file())
                self.assertTrue((cfg/"public-tls/ca.pem").is_file())
                self.assertNotEqual((cfg/"lan-tls/ca.pem").read_bytes(),(cfg/"public-tls/ca.pem").read_bytes())
                self.assertIn(str(cfg/"lan-tls/ca.pem"),out.getvalue())
                self.assertIn(str(cfg/"public-tls/ca.pem"),out.getvalue())
            return code,prompts,values,out.getvalue()

    def test_eu3_dual_quick_menu_defaults(self):
        code,prompts,values,out=self.run_eu3_fixture(None,["2","https://8.8.8.8:8510","","","yes"],real_certs=True)
        self.assertEqual(code,0,out)
        self.assertEqual(len(prompts),5)
        self.assertIn("[默认：1]",prompts[0]); self.assertIn("公网访问地址",prompts[1])
        self.assertIn("[默认：19443]",prompts[2]); self.assertIn("[默认：generate]",prompts[3])
        self.assertEqual(values["YLREADER_V2_SUBNET"],"10.253.1.0/24")
        self.assertEqual(values["YLREADER_V2_EGRESS_SUBNET"],"10.253.2.0/24")
        self.assertEqual(values["YLREADER_V2_PUBLIC_HOST_PORT"],"19443")

    def test_eu3_advanced_auto_or_custom_subnets(self):
        for answers, net, egress in ((["","","","","y"],"10.253.1.0/24","10.253.2.0/24"),
                                     (["","","y","10.250.50.0/24","10.250.51.0/24","","y"],"10.250.50.0/24","10.250.51.0/24")):
            with self.subTest(answers=answers):
                code,prompts,values,out=self.run_eu3_fixture("advanced",answers)
                self.assertEqual(code,0,out)
                self.assertEqual(values["YLREADER_V2_SUBNET"],net)
                self.assertEqual(values["YLREADER_V2_EGRESS_SUBNET"],egress)
                self.assertEqual(any("私网子网" in item for item in prompts),answers[2]=="y")

    def test_eu3_existing_tls_refused_before_confirm(self):
        for path in ("{base}/missing-tls","{base}/empty-tls"):
            for mode,answers,label in (
                ("advanced",["","","","existing",path,""],"已有局域网 TLS"),
                ("dual",["https://8.8.8.8:8510","","existing",path],"已有公网 TLS")):
                with self.subTest(mode=mode,path=path):
                    code,prompts,_,out=self.run_eu3_fixture(mode,answers)
                    self.assertEqual(code,1); self.assertIn(label,out)
                    self.assertNotIn("确认执行",str(prompts))

    def test_eu3_public_port_conflict_or_busy_before_cert(self):
        for port,busy in (("18443",()),("19443",(19443,))):
            code,prompts,_,out=self.run_eu3_fixture("dual",["https://8.8.8.8:8510",port],busy=busy)
            self.assertEqual(code,1); self.assertIn("端口",out)
            self.assertEqual(len(prompts),2)

    def test_ed2_version_matrix(self):
        for require, version, ok in ((True,"1.44",False),(True,"1.47",False),
                                     (True,"1.48",True),(False,"1.44",True),(False,"1.43",False)):
            with self.subTest(api=version, enabled=require), patch.object(setup.preflight,"json_cmd",return_value=version):
                if ok:
                    setup.preflight.check_daemon_api(["docker"],{},require_gw_priority=require)
                else:
                    with self.assertRaises(SystemExit):
                        setup.preflight.check_daemon_api(["docker"],{},require_gw_priority=require)
        for version,ok in (("2.32.9",False),("2.33.0",False),("v2.33.1",True),("5.8.1",True),("2.33.1-desktop.1",True),("2.33",False),("junk",False)):
            with self.subTest(compose=version), patch.object(setup.preflight.subprocess,"run",return_value=SimpleNamespace(returncode=0,stdout=version.encode(),stderr=b"")):
                if ok:
                    setup.preflight.check_compose_version(["docker"],{},True)
                else:
                    with self.assertRaises(SystemExit):
                        setup.preflight.check_compose_version(["docker"],{},True)

    def test_ed2_quick_lan_discovery(self):
        with patch("builtins.input",side_effect=AssertionError("single LAN must not prompt")):
            self.assertEqual(setup.choose_lan(["192.168.1.2"]),"192.168.1.2")
        with patch("builtins.input",return_value="2"):
            self.assertEqual(setup.choose_lan(["192.168.1.2","192.168.2.2"]),"192.168.2.2")
        with self.assertRaises(setup.SetupError):
            setup.choose_lan([])

    def test_ed2_port_choice(self):
        with patch.object(setup.preflight,"check_port_available",return_value=True,create=True), patch("builtins.input",side_effect=AssertionError("free default must not prompt")):
            self.assertEqual(setup.quick_port("192.168.1.2"),"18443")
        with patch.object(setup.preflight,"check_port_available",side_effect=lambda lan,port: port==18444,create=True), patch("builtins.input",return_value="18444"):
            self.assertEqual(setup.quick_port("192.168.1.2"),"18444")

    def test_ed2_quick_confirmation_and_missing_only(self):
        for answer in ("","n","任意","y","Y","yes","YES"):
            with self.subTest(answer=answer), tempfile.TemporaryDirectory() as tmp:
                base=Path(tmp); pkg=base/"package"; pkg.mkdir()
                shutil.copyfile(ROOT/"env.example",pkg/"env.example")
                identities=json.loads((ROOT.parent/"locks/image-identities.json").read_text())
                (pkg/"IMAGE-IDENTITIES.json").write_text(json.dumps(identities))
                archive=base/"fixture.zip"; archive.write_bytes(b"fixture")
                cfg=base/"cfg"; output=io.StringIO()
                links=[{"flags":["UP"],"link_type":"ether","addr_info":[{"local":"192.168.10.2","prefixlen":24,"scope":"global"}]}]
                argv=["setup.py","--mode","quick","--archive",str(archive),"--sha256","a"*64,"--config-dir",str(cfg)]
                with patch.object(sys,"argv",argv), patch.object(setup,"ROOT",pkg), patch.object(setup.preflight,"verify_archive"), patch.object(setup.preflight,"host_inputs",return_value=(links,[{"dst":"10.253.0.0/24"}],[])), patch.object(setup.preflight,"check_daemon_api",return_value=(1,57)), patch.object(setup.preflight,"check_compose_version"), patch.object(setup.preflight,"direct_routing_guard"), patch.object(setup.preflight,"check_port_available",return_value=True), patch.object(setup.preflight,"check_bind_port_available",return_value=True), patch.object(setup.preflight,"inspect_loaded_roles",return_value=["app","pg","valkey"]), patch.object(setup.os,"geteuid",return_value=0), patch.object(setup,"local_ca") as ca, patch.object(setup,"run_step") as run, patch("builtins.input",return_value=answer) as ask, contextlib.redirect_stdout(output), contextlib.redirect_stderr(output):
                    status=setup.cli()
                self.assertEqual(ask.call_count, 3 if answer in ("","任意") else 1)
                if answer.lower() not in ("y","yes"):
                    self.assertEqual(status,1)
                    self.assertFalse(cfg.exists())
                    ca.assert_not_called()
                    self.assertEqual(run.call_count,1)  # read-only ownership guard only
                else:
                    self.assertEqual(status,0,output.getvalue())
                    ca.assert_called_once()
                    values,access,source,_=install_plan.read_config(pkg,cfg/".env")
                    self.assertEqual((access,source),("lan-only","enabled"))
                    self.assertEqual(values["YLREADER_V2_SUBNET"],"10.253.1.0/24")
                    self.assertEqual(values["YLREADER_V2_EGRESS_SUBNET"],"10.253.2.0/24")
                    self.assertIn("容器自动隔离网段，已避开宿主机局域网",output.getvalue())
                    self.assertEqual([c.kwargs.get("stream",False) for c in run.call_args_list],[c.args[0].startswith("拉取固定镜像") for c in run.call_args_list])
                    pulls=[c.args[1] for c in run.call_args_list if c.args[0].startswith("拉取固定镜像")]
                    self.assertEqual(pulls,[setup.DOCKER+["pull","--platform","linux/amd64",identities["images"]["worker"]["ref"]]])
                    self.assertIn("安装完成",output.getvalue())
                    self.assertIn("本地已就绪 3/4",output.getvalue())
                    self.assertIn("ca.pem",output.getvalue())
                    for k,v in values.items():
                        if k.endswith("_PASSWORD") or k=="YLREADER_HEADER_KEY":
                            self.assertNotIn(v,output.getvalue())

    def test_ed2_digest_inspection_not_tag(self):
        ids=json.loads((ROOT.parent/"locks/image-identities.json").read_text())["images"]
        def fake(cmd,**kw):
            role=next(r for r,v in ids.items() if v["ref"]==cmd[-1])
            self.assertEqual(cmd[-3:-1],["--platform","linux/amd64"])
            im=ids[role]
            result={"Os":"linux","Architecture":"amd64","RootFS":{"Layers":im["diff_ids"]},
                    "RepoDigests":[im["ref"] if role!="worker" else "ghcr.io/dgulan/ylreader-worker:latest"],"Id":im["config_digest"]}
            return SimpleNamespace(returncode=0,stdout=json.dumps([result]).encode())
        with patch.object(setup.preflight,"json_cmd",return_value="1.57"), patch.object(setup.preflight.subprocess,"run",side_effect=fake):
            with self.assertRaisesRegex(SystemExit,"repository digest mismatch"):
                setup.preflight.inspect_loaded_roles(["docker"],{},ids)

    def test_ed2_project_conflict_stops_before_inventory(self):
        with tempfile.TemporaryDirectory() as tmp:
            base=Path(tmp); archive=base/"fixture.zip"; archive.write_bytes(b"fixture")
            cfg=base/"cfg"
            argv=["setup.py","--mode","quick","--archive",str(archive),"--sha256","a"*64,"--config-dir",str(cfg)]
            with patch.object(sys,"argv",argv), patch.object(setup.preflight,"verify_archive"), patch.object(setup,"run_step",side_effect=setup.SetupError("fixture conflict")), patch.object(setup.preflight,"host_inputs") as inventory, patch("builtins.input") as ask, contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
                self.assertEqual(setup.cli(),1)
                inventory.assert_not_called(); ask.assert_not_called()
            self.assertFalse(cfg.exists())

    def test_ed2_advanced_dual_disabled(self):
        with tempfile.TemporaryDirectory() as tmp:
            base=Path(tmp); pkg=base/"pkg"; pkg.mkdir()
            shutil.copyfile(ROOT/"env.example",pkg/"env.example")
            shutil.copyfile(ROOT.parent/"locks/image-identities.json",pkg/"IMAGE-IDENTITIES.json")
            archive=base/"fixture.zip"; archive.write_bytes(b"fixture"); cfg=base/"cfg"
            argv=["setup.py","--mode","advanced","--source-mode","disabled","--archive",str(archive),"--sha256","a"*64,"--config-dir",str(cfg)]
            links=[{"flags":["UP"],"link_type":"ether","addr_info":[{"local":"192.168.10.2","prefixlen":24,"scope":"global"}]}]
            # access, port, auto subnet choice, TLS choice/dir/origin, public origin/port/TLS choice/dir, final confirmation
            replies=["dual","","","existing","/tmp/lan-tls","","https://8.8.8.8:24443","","existing","/tmp/public-tls","YES"]
            with patch.object(sys,"argv",argv), patch.object(setup,"ROOT",pkg), patch.object(setup.preflight,"verify_archive"), patch.object(setup.preflight,"host_inputs",return_value=(links,[],[])), patch.object(setup.preflight,"check_daemon_api",return_value=(1,57)) as api, patch.object(setup.preflight,"check_compose_version") as compose, patch.object(setup.preflight,"direct_routing_guard"), patch.object(setup.preflight,"check_port_available",return_value=True), patch.object(setup.preflight,"check_bind_port_available",return_value=True), patch.object(setup.preflight,"inspect_loaded_roles",return_value=["app","worker","pg","valkey"]), patch.object(setup.preflight,"check_tls"), patch.object(setup,"run_step") as run, patch("builtins.input",side_effect=replies), contextlib.redirect_stdout(io.StringIO()):
                setup.main()
            self.assertFalse(api.call_args.args[-1]); self.assertFalse(compose.call_args.args[-1])
            values,access,source,_=install_plan.read_config(pkg,cfg/".env")
            self.assertEqual((access,source),("dual","disabled"))
            self.assertNotIn("YLREADER_V2_EGRESS_SUBNET",values)
            self.assertEqual(values["YLREADER_V2_PUBLIC_ORIGIN"],"https://8.8.8.8:24443")
            self.assertFalse(any(c.args[0].startswith("拉取") for c in run.call_args_list))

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
                 for role,period,timeout,retries in (("pg","30s","2s",4),("valkey","20s","2s",3),("valkey-cache","20s","2s",3),("app","30s","4s",3))}}
        setup.preflight.check_healthcheck_render(model)
        for role in ("pg","valkey","valkey-cache","app"):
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
                self.assertEqual(actual["YLREADER_V2_VALKEY_CACHE_IP"],"10.253.1.12")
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

        with self.assertRaisesRegex(ValueError,"私网子网"):
            setup.make_config(ROOT, "192.168.1.2", "18443", "https://192.168.1.2:18443", "/tmp/tls", "10.253.1.0/29", None, None)

    def test_confirmation_is_explicit(self):
        for replies, accepted, calls in ((["","invalid","Y"],True,3), (["","n"],False,2),
                ([""]*3,False,3), ([EOFError()],False,1), (["YES"],True,1)):
            with self.subTest(replies=replies), patch("builtins.input",side_effect=replies) as prompt, contextlib.redirect_stdout(io.StringIO()):
                if accepted:
                    setup.confirm("boundary")
                else:
                    with self.assertRaisesRegex(setup.SetupError,"未确认，安装已取消"):
                        setup.confirm("boundary")
                self.assertEqual(prompt.call_count,calls)

    def test_pull_progress_only_for_public_fixed_pull(self):
        ref=json.loads((ROOT.parent/"locks/image-identities.json").read_text())["images"]["app"]["ref"]
        cmd=setup.DOCKER+["pull","--platform","linux/amd64",ref]
        with patch.object(setup.subprocess,"run",return_value=SimpleNamespace(returncode=0)) as run, contextlib.redirect_stdout(io.StringIO()):
            setup.run_step("拉取",cmd,stream=True)
            self.assertFalse(run.call_args.kwargs.get("capture_output",False))
            self.assertEqual(run.call_args.kwargs.get("stdin"),subprocess.DEVNULL)
            setup.run_step("核验",["ignored"])
            self.assertTrue(run.call_args.kwargs["capture_output"])

    def test_real_openssl_public_ca(self):
        with tempfile.TemporaryDirectory() as tmp:
            base=Path(tmp)
            with patch.object(setup.os,"chown") as chown:
                setup.local_ca(base,"192.168.10.2")
                setup.public_ca(base,"8.8.8.8")
            tls=base/"public-tls"; ca=base/"public-private-ca"
            self.assertEqual(ca.stat().st_mode&0o777,0o700)
            self.assertEqual((ca/"ca.key").stat().st_mode&0o777,0o600)
            self.assertEqual(tls.stat().st_mode&0o777,0o750)
            self.assertEqual({p.name for p in tls.iterdir()},{"ca.pem","fullchain.pem","key.pem"})
            for item in tls.iterdir():
                self.assertEqual(item.stat().st_mode&0o777,0o640)
                chown.assert_any_call(item,-1,10001)
            chown.assert_any_call(tls,-1,10001)
            self.assertNotEqual((tls/"ca.pem").read_bytes(),(base/"lan-tls/ca.pem").read_bytes())
            for ip,status in (("8.8.8.8",0),("8.8.4.4",1),("127.0.0.1",1)):
                result=subprocess.run(["/usr/bin/openssl","verify","-no-CAfile","-no-CApath","-no-CAstore","-CAfile",str(tls/"ca.pem"),"-purpose","sslserver","-verify_ip",ip,str(tls/"fullchain.pem")],capture_output=True)
                self.assertEqual(result.returncode==0,status==0,result.stderr)
            days=subprocess.check_output(["/usr/bin/openssl","x509","-in",str(tls/"fullchain.pem"),"-noout","-dates"],text=True).splitlines()
            import datetime
            start,end=[datetime.datetime.strptime(x.split("=",1)[1],"%b %d %H:%M:%S %Y %Z") for x in days]
            self.assertEqual((end-start).days,397)
            key=subprocess.check_output(["/usr/bin/openssl","pkey","-in",str(tls/"key.pem"),"-pubout"])
            cert=subprocess.check_output(["/usr/bin/openssl","x509","-in",str(tls/"fullchain.pem"),"-pubkey","-noout"])
            self.assertEqual(key,cert)

    def test_advanced_dual_generate_and_cancel(self):
        for answer in ("n","y"):
            with self.subTest(answer=answer), tempfile.TemporaryDirectory() as tmp:
                base=Path(tmp); pkg=base/"pkg"; pkg.mkdir()
                shutil.copyfile(ROOT/"env.example",pkg/"env.example")
                shutil.copyfile(ROOT.parent/"locks/image-identities.json",pkg/"IMAGE-IDENTITIES.json")
                archive=base/"fixture.zip"; archive.write_bytes(b"fixture"); cfg=base/"cfg"
                argv=["setup.py","--mode","advanced","--archive",str(archive),"--sha256","a"*64,"--config-dir",str(cfg)]
                links=[{"flags":["UP"],"link_type":"ether","addr_info":[{"local":"192.168.10.2","prefixlen":24,"scope":"global"}]}]
                replies=["dual","","","generate","https://8.8.8.8:24443","","generate",answer]
                out=io.StringIO()
                with patch.object(sys,"argv",argv), patch.object(setup,"ROOT",pkg), patch.object(setup.preflight,"verify_archive"), patch.object(setup.preflight,"host_inputs",return_value=(links,[],[])), patch.object(setup.preflight,"check_daemon_api",return_value=(1,57)) as api, patch.object(setup.preflight,"check_compose_version"), patch.object(setup.preflight,"direct_routing_guard"), patch.object(setup.preflight,"check_port_available",return_value=True), patch.object(setup.preflight,"check_bind_port_available",return_value=True), patch.object(setup.preflight,"inspect_loaded_roles",return_value=["app","worker","pg","valkey"]), patch.object(setup.os,"geteuid",return_value=0), patch.object(setup,"local_ca") as lan_ca, patch.object(setup,"public_ca",create=True) as pub_ca, patch.object(setup,"run_step") as run, patch("builtins.input",side_effect=replies) as prompt, contextlib.redirect_stdout(out), contextlib.redirect_stderr(out):
                    code=setup.cli()
                self.assertNotIn("外部书源（enabled / disabled）",str(prompt.call_args_list))
                self.assertTrue(api.call_args.args[-1])
                if answer=="n":
                    self.assertEqual(code,1)
                    self.assertFalse(cfg.exists()); lan_ca.assert_not_called(); pub_ca.assert_not_called()
                    self.assertEqual(run.call_count,1)
                else:
                    self.assertEqual(code,0,out.getvalue()); lan_ca.assert_called_once_with(cfg,"192.168.10.2")
                    pub_ca.assert_called_once_with(cfg,"8.8.8.8")
                    values,access,source,_=install_plan.read_config(pkg,cfg/".env")
                    self.assertEqual((access,source),("dual","enabled"))
                    self.assertEqual(values["YLREADER_V2_PUBLIC_TLS_DIR"],str(cfg/"public-tls"))
                    self.assertIn(str(cfg/"public-tls/ca.pem"),out.getvalue())
                    self.assertIn("容器自动隔离网段",out.getvalue())
                    for k,v in values.items():
                        if k.endswith("_PASSWORD") or k=="YLREADER_HEADER_KEY":
                            self.assertNotIn(v,out.getvalue())

    def test_existing_config_directory_refused(self):
        with tempfile.TemporaryDirectory() as tmp:
            p=Path(tmp)
            with self.assertRaises(ValueError):
                setup.check_new_directory(p,ROOT)
            setup.check_new_directory(p/"new",ROOT)
            (p/".git").mkdir()
            with self.assertRaisesRegex(ValueError,"Git 工作树之外"):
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
                def step(label, command, extra_env=None, stream=False):
                    calls.append((label, command, extra_env, stream))
                links=[{"flags":["UP"],"link_type":"ether","addr_info":[{"local":"192.168.10.2","prefixlen":24,"scope":"global"}]}]
                def reply(label,default=None):
                    if label.startswith("局域网 TLS"):
                        return "existing"
                    if label.startswith("已有局域网 TLS"):
                        return "/tmp/existing-tls"
                    if "SHA256" in label:
                        return "a"*64
                    return default
                buf=io.StringIO()
                argv=["setup.py","--mode","advanced","--archive",str(archive),"--config-dir",str(config)]
                if digest_mode=="direct":
                    argv += ["--sha256","a"*64]
                elif digest_mode=="checksums":
                    sums=base/"SHA256SUMS"
                    sums.write_text("a"*64+"  candidate.zip\n"+"b"*64+"  IMAGE-IDENTITIES.json\n")
                    argv += ["--checksums",str(sums)]
                with patch.object(setup,"ROOT",pkg), patch.object(sys,"argv",argv), patch.object(setup.preflight,"verify_archive") as v, patch.object(setup.preflight,"host_inputs",return_value=(links,[],[])), patch.object(setup.preflight,"check_daemon_api",return_value=(1,57)), patch.object(setup.preflight,"check_compose_version"), patch.object(setup.preflight,"direct_routing_guard"), patch.object(setup.preflight,"check_port_available",return_value=True), patch.object(setup.preflight,"check_bind_port_available",return_value=True), patch.object(setup.preflight,"inspect_loaded_roles",return_value=[] if pull=="yes" else ["app","worker","pg","valkey"]), patch.object(setup.preflight,"check_tls"), patch.object(setup,"ask",side_effect=reply), patch.object(setup,"confirm"), patch.object(setup,"run_step",side_effect=step), contextlib.redirect_stdout(buf):
                    setup.main()
                v.assert_called_once_with(pkg,archive,"a"*64)
                labels=[x[0] for x in calls]
                self.assertEqual(labels,["核对新项目资源归属"]+([f"拉取固定镜像 {i}" for i in ("app","worker","pg","valkey")] if pull=="yes" else [])+["核验生成的配置（不启动服务）","核验四只固定镜像","执行正式全新安装链","核验服务状态"])
                self.assertEqual([x[3] for x in calls],[x[0].startswith("拉取固定镜像") for x in calls])
                self.assertIn("--check-loaded",calls[-3][1])
                for command in (calls[-4][1],calls[-3][1]):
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
                with self.assertRaisesRegex(setup.SetupError,"安装包校验失败"):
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
        self.assertIn("退出码 1",out.getvalue())
        self.assertNotIn("http-proxy.conf",out.getvalue())

    def test_public_pull_failure_adds_safe_proxy_hint_only(self):
        ref = json.loads((ROOT.parent/"locks/image-identities.json").read_text())["images"]["app"]["ref"]
        cmd = setup.DOCKER + ["pull", "--platform", "linux/amd64", ref]
        with contextlib.redirect_stdout(out := io.StringIO()), contextlib.redirect_stderr(out), patch.object(setup.subprocess, "run", return_value=SimpleNamespace(returncode=1, stdout=b"SyntheticOnlySecret123", stderr=b"SyntheticOnlySecret123")) as run:
            with self.assertRaises(setup.SetupError): setup.run_step("拉取固定镜像 app", cmd, stream=True)
        self.assertIn("退出码 1", out.getvalue())
        self.assertIn("http-proxy.conf", out.getvalue())
        self.assertIn("安全续跑已校验目录", out.getvalue())
        self.assertNotIn("SyntheticOnlySecret123", out.getvalue())
        self.assertFalse(run.call_args.kwargs["capture_output"])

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
        for error,expected in [(setup.SetupError("未确认，安装已取消"),"安装停止：未确认，安装已取消"),(ValueError(secret),None),(OSError(secret),None),(subprocess.SubprocessError(secret),None)]:
            with self.subTest(error=type(error)), patch.object(setup,"main",side_effect=error), contextlib.redirect_stderr(io.StringIO()) as out:
                self.assertEqual(setup.cli(),1)
                self.assertIn("不会自动清理或重试",out.getvalue())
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


    def test_lxc_veth_candidate_and_host_side_refusals(self):
        def link(name="eth0", kind="veth", ip="172.16.1.57", **extra):
            dev = {"ifname": name, "flags": ["UP"], "link_type": "ether",
                   "linkinfo": {"info_kind": kind},
                   "addr_info": [{"local": ip, "prefixlen": 24, "scope": "global"}]}
            dev.update(extra)
            return dev
        self.assertEqual(setup.lan_candidates([link()], []), ["172.16.1.57"])
        self.assertEqual(setup.lan_candidates([link(kind="")], []), ["172.16.1.57"])
        for name in ("eth1", "vethabc"):
            for master in ("docker0", "br-deadbeef", "vmbr99"):
                with self.subTest(name=name, master=master):
                    self.assertEqual(setup.lan_candidates([link(name, master=master)], []), [])
        missing = link(); del missing["ifname"]
        for dev in (missing, link(""), link("vethabc"), link(flags=[]),
                    link(flags=["UP", "LOOPBACK"]), link(link_type="loopback"),
                    *(link(kind=k) for k in ("bridge", "tun", "tap", "macvlan", "ipvlan", "wireguard"))):
            with self.subTest(dev=dev):
                self.assertEqual(setup.lan_candidates([dev], []), [])
        self.assertEqual(setup.lan_candidates([link()], [ipaddress.ip_network("172.16.1.0/24")]), [])
        self.assertEqual(setup.lan_candidates([link(), link("eth1", kind="")], []), [])

    def test_lxc_veth_address_gates_preserved(self):
        dev = {"ifname": "eth0", "flags": ["UP"], "link_type": "ether",
               "linkinfo": {"info_kind": "veth"}}
        for addr in (
            {"local": "172.16.1.57", "prefixlen": 24, "scope": "link"},
            {"local": "172.16.1.57", "prefixlen": 24, "scope": "global", "tentative": True},
            {"local": "172.16.1.57", "prefixlen": 24, "scope": "global", "deprecated": True},
            {"local": "172.16.1.57", "prefixlen": 31, "scope": "global"},
            {"local": "172.16.1.0", "prefixlen": 24, "scope": "global"},
            {"local": "172.16.1.255", "prefixlen": 24, "scope": "global"},
            {"local": "192.0.2.3", "prefixlen": 24, "scope": "global"},
        ):
            with self.subTest(addr=addr):
                self.assertEqual(setup.lan_candidates([dict(dev, addr_info=[addr])], []), [])


class MaintainTest(unittest.TestCase):
    """Run actual maintain.sh with a fail-closed synthetic compose/Docker adapter."""
    def run_fixture(self, action="diagnose", drift="", *, bad_sums=False, symlink=False, extra=(), health="healthy", duplicate=False):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            cfg = root / "private.env"
            keys = ("YLREADER_PG_BOOTSTRAP_PASSWORD", "YLREADER_MIGRATOR_PASSWORD",
                    "YLREADER_APP_PASSWORD", "YLREADER_VALKEY_PASSWORD",
                    "YLREADER_SEED_PASSWORD", "YLREADER_HEADER_KEY")
            values = [f"SYNTHETIC_ONLY_SECRET_{n}_ABC" for n in range(len(keys))]
            cfg.write_text("".join(f"{k}={v}\n" for k, v in zip(keys, values)))
            cfg.chmod(0o600)
            argument = cfg
            if symlink:
                argument = root / "link.env"
                argument.symlink_to(cfg)
            shutil.copyfile(ROOT / "maintain.sh", root / "maintain.sh")
            chain = r"""sleep(){ SECONDS=$((SECONDS+91)); }
chain_init(){
  [[ $1 == synthetic-project && $2 == "$FIXTURE_CFG" ]] || return 2
  project=$1
  labels=("$PWD/compose.yaml" "$PWD/compose.source-egress.yaml")
  printf 'chain_init\n' >> "$FIXTURE_TRACE"
}
c(){
  printf 'c %s\n' "$*" >> "$FIXTURE_TRACE"
  case "$*" in
    'ps --all --quiet app') printf 'aaaaaaaaaaaa\n';;
    'ps --all --quiet pg') printf 'cccccccccccc\n';;
    'ps --all --quiet valkey') printf 'dddddddddddd\n';;
    'ps --all --quiet valkey-cache') printf '999999999999\n';;
    'ps --all --quiet worker1') printf 'bbbbbbbbbbbb\n';;
    'ps --all --quiet worker2') if [[ $FIXTURE_DUPLICATE == yes ]]; then printf 'eeeeeeeeeeee\nffffffffffff\n'; else printf 'eeeeeeeeeeee\n'; fi;;
    'stop app worker1 worker2 valkey-cache valkey pg'|'down') :;;
    'config --hash app') printf 'app %064d\n' 1;;
    'ps --all') printf 'SYNTHETIC STATUS\n';;
    'ps --all --format table {{.Service}}\t{{.State}}\t{{.Status}}') printf 'SERVICE STATE STATUS\napp running Up 2 minutes (healthy)\n';;
    *) echo 'UNEXPECTED COMPOSE CALL' >&2; return 99;;
  esac
}
d(){
  printf 'd %s\n' "$*" >> "$FIXTURE_TRACE"
  if [[ $1 == container && $2 == inspect && $3 == --format && $# == 5 ]]; then
    case "$4" in
      '{{index .Config.Labels "com.docker.compose.project.config_files"}}')
        [[ $5 == aaaaaaaaaaaa ]] || return 99
        if [[ $FIXTURE_DRIFT == chain ]]; then printf 'wrong-chain\n'; else printf '%s,%s\n' "$PWD/compose.yaml" "$PWD/compose.source-egress.yaml"; fi;;
      '{{index .Config.Labels "com.docker.compose.config-hash"}}')
        [[ $5 == aaaaaaaaaaaa ]] || return 99
        if [[ $FIXTURE_DRIFT == hash ]]; then printf '%064d\n' 2; else printf '%064d\n' 1; fi;;
      '{{.State.Status}} {{if .State.Health}}{{.State.Health.Status}}{{end}}')
        if [[ $5 == cccccccccccc && $FIXTURE_HEALTH != healthy ]]; then printf 'running unhealthy\n'; else printf 'running healthy\n'; fi;;
      'Service={{index .Config.Labels "com.docker.compose.service"}} Status={{.State.Status}} Health={{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}} RestartCount={{.RestartCount}} OOMKilled={{.State.OOMKilled}} ExitCode={{.State.ExitCode}}')
        case "$5" in
          aaaaaaaaaaaa) printf 'Service=app Status=running Health=healthy RestartCount=2 OOMKilled=false ExitCode=0\n';;
          bbbbbbbbbbbb) printf 'Service=worker1 Status=exited Health=none RestartCount=3 OOMKilled=true ExitCode=137\n';;
          *) return 99;;
        esac;;
      *) return 99;;
    esac
  elif [[ "$*" == 'container start cccccccccccc' || "$*" == 'container start dddddddddddd' || "$*" == 'container start 999999999999' || "$*" == 'container start bbbbbbbbbbbb eeeeeeeeeeee' || "$*" == 'container start aaaaaaaaaaaa' ]]; then
    :
  elif [[ "$*" == 'container ls -a --quiet --filter label=com.docker.compose.project=synthetic-project' ]]; then
    printf 'aaaaaaaaaaaa\nbbbbbbbbbbbb\n'
  elif [[ "$*" == 'volume ls --format {{.Name}} --filter label=com.docker.compose.project=synthetic-project' ]]; then
    printf 'synthetic-project_pg\nsynthetic-project_storage\n'
  else echo 'UNEXPECTED DOCKER CALL' >&2; return 99
  fi
}
"""
            (root / "compose-chain.sh").write_text(chain)
            (root / "SHA256SUMS").write_text("".join(
                f"{hashlib.sha256((root / name).read_bytes()).hexdigest()}  {name}\n"
                for name in ("maintain.sh", "compose-chain.sh")))
            if bad_sums:
                with (root / "compose-chain.sh").open("a") as f:
                    f.write("# checksum mismatch\n")
            trace = root / "trace"
            proc = subprocess.run(["/bin/bash", str(root / "maintain.sh"), "synthetic-project", str(argument), action,*extra],
                                  cwd=root, env={"PATH": "/usr/bin:/bin", "HOME": str(root), "LC_ALL": "C",
                                                 "FIXTURE_CFG": str(cfg), "FIXTURE_TRACE": str(trace), "FIXTURE_DRIFT": drift, "FIXTURE_HEALTH": health, "FIXTURE_DUPLICATE": "yes" if duplicate else "no"},
                                  text=True, capture_output=True, timeout=10)
            result = proc.stdout + proc.stderr
            for secret in values:
                self.assertNotIn(secret, result)
            return proc.returncode, result, trace.read_text() if trace.exists() else ""

    def test_diagnose_reports_only_project_metadata(self):
        code, out, trace = self.run_fixture()
        self.assertEqual(code, 0, out)
        for value in ("Chain:", "compose.yaml,", "compose.source-egress.yaml",
                      "app running Up 2 minutes (healthy)", "Service=app Status=running Health=healthy RestartCount=2 OOMKilled=false ExitCode=0",
                      "Service=worker1 Status=exited Health=none RestartCount=3 OOMKilled=true ExitCode=137",
                      "synthetic-project_pg", "synthetic-project_storage"):
            self.assertIn(value, out)
        self.assertIn("c ps --all --format", trace)
        self.assertIn("d container ls -a --quiet --filter label=com.docker.compose.project=synthetic-project", trace)
        self.assertIn("d volume ls --format {{.Name}} --filter label=com.docker.compose.project=synthetic-project", trace)
        self.assertNotIn("UNEXPECTED", out)

    def test_diagnose_refuses_chain_and_config_hash_drift(self):
        for drift, message in (("chain", "Refusing to alter the installed Compose chain"),
                               ("hash", "App config diverged")):
            with self.subTest(drift=drift):
                code, out, trace = self.run_fixture(drift=drift)
                self.assertNotEqual(code, 0)
                self.assertIn(message, out)
                self.assertNotIn("Chain:", out)
                self.assertNotIn("d container ls", trace)
                self.assertNotIn("d volume ls", trace)

    def test_diagnose_refuses_tampered_checksum_and_symlink(self):
        for args in ({"bad_sums": True}, {"symlink": True}):
            with self.subTest(args=args):
                code, out, trace = self.run_fixture(**args)
                self.assertNotEqual(code, 0)
                self.assertEqual(trace, "")
                self.assertNotIn("Chain:", out)

    def test_invalid_action_usage_and_original_status(self):
        code, out, trace = self.run_fixture(action="invalid")
        self.assertEqual(code, 2)
        self.assertIn("diagnose", out)
        self.assertEqual(trace, "")
        code, out, trace = self.run_fixture(action="status")
        self.assertEqual(code, 0, out)
        self.assertIn("SYNTHETIC STATUS", out)
        self.assertNotIn("d container ls", trace)

    def test_em1_stop(self):
        code,out,trace=self.run_fixture(action="stop")
        self.assertEqual(code,0,out)
        self.assertEqual([x for x in trace.splitlines() if x.startswith("c stop")],["c stop app worker1 worker2 valkey-cache valkey pg"])

    def test_em1_start_only_existing_containers_in_order(self):
        code,out,trace=self.run_fixture(action="start")
        self.assertEqual(code,0,out)
        operations=[x for x in trace.splitlines() if x.startswith("d container start") or ".State.Status" in x]
        self.assertEqual([x.split()[-1] for x in operations],["cccccccccccc","cccccccccccc","dddddddddddd","dddddddddddd","999999999999","999999999999","eeeeeeeeeeee","aaaaaaaaaaaa","aaaaaaaaaaaa"])
        self.assertIn("d container start bbbbbbbbbbbb eeeeeeeeeeee",operations)
        self.assertNotIn("c up",trace); self.assertNotIn("migrate",trace); self.assertNotIn("permissions",trace)

    def test_em1_start_failure_and_ambiguous_identity(self):
        code,out,trace=self.run_fixture(action="start",health="unhealthy")
        self.assertNotEqual(code,0); self.assertIn("d container start cccccccccccc",trace)
        self.assertNotIn("d container start dddddddddddd",trace)
        code,out,trace=self.run_fixture(action="start",duplicate=True)
        self.assertNotEqual(code,0); self.assertNotIn("d container start",trace)

    def test_em1_uninstall_confirmation_and_retention(self):
        for action,extra in (("uninstall",()),("uninstall",("--wrong",)),("uninstall",("--confirm-uninstall","extra")),("stop",("--confirm-uninstall",))):
            code,out,trace=self.run_fixture(action=action,extra=extra)
            self.assertEqual(code,2); self.assertEqual(trace,"")
        code,out,trace=self.run_fixture(action="uninstall",extra=("--confirm-uninstall",))
        self.assertEqual(code,0,out)
        self.assertEqual([x for x in trace.splitlines() if x.startswith("c down")],["c down"])
        for v in ("pg","cache","storage","cover_cache","ipc1","ipc2"):
            self.assertIn("synthetic-project_"+v,out)
        self.assertIn("配置",out); self.assertIn("证书",out)
        for bad in ("--volumes","--rmi","prune","volume rm","c down -v"):
            self.assertNotIn(bad,trace)

    def test_em1_mutating_actions_refuse_existing_guards(self):
        for action,extra in (("stop",()),("start",()),("uninstall",("--confirm-uninstall",))):
            for args in ({"drift":"chain"},{"drift":"hash"},{"bad_sums":True},{"symlink":True}):
                with self.subTest(action=action,args=args):
                    code,out,trace=self.run_fixture(action=action,extra=extra,**args)
                    self.assertNotEqual(code,0)
                    for bad in ("c stop","d container start","c down"):
                        self.assertNotIn(bad,trace)

    def test_audit_s4_mutating_refused_with_pending_upgrade_state(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            cfg_dir = root / "cfg"
            cfg_dir.mkdir(mode=0o700)
            cfg = cfg_dir / ".env"
            cfg.write_text("YLREADER_V2_ACCESS_MODE=lan-only\n")
            (cfg_dir / ".upgrade-state.json").write_text('{"phase":"prepared"}')
            shutil.copyfile(ROOT / "maintain.sh", root / "maintain.sh")
            (root / "compose-chain.sh").write_text(
                'chain_init(){ project=$1; labels=("$PWD/compose.yaml"); }\n'
                'c(){ echo "UNEXPECTED" >&2; return 99; }\n'
                'd(){ echo "UNEXPECTED" >&2; return 99; }\n'
            )
            (root / "SHA256SUMS").write_text("".join(
                f"{hashlib.sha256((root / name).read_bytes()).hexdigest()}  {name}\n"
                for name in ("maintain.sh", "compose-chain.sh")))
            proc = subprocess.run(
                ["/bin/bash", str(root / "maintain.sh"), "synthetic-project", str(cfg), "stop-app"],
                cwd=root, env={"PATH": "/usr/bin:/bin", "HOME": str(root), "LC_ALL": "C"},
                text=True, capture_output=True, timeout=10,
            )
            self.assertNotEqual(proc.returncode, 0)
            self.assertIn("Pending upgrade state exists", proc.stderr)
            self.assertNotIn("UNEXPECTED", proc.stderr)

    def test_audit_s4_partial_install_allows_readonly_diagnose_only(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            cfg_dir = root / "cfg"
            cfg_dir.mkdir(mode=0o700)
            cfg = cfg_dir / ".env"
            cfg.write_text("YLREADER_V2_ACCESS_MODE=lan-only\n")
            shutil.copyfile(ROOT / "maintain.sh", root / "maintain.sh")
            (root / "compose-chain.sh").write_text('''chain_init(){ project=$1; labels=("$PWD/compose.yaml"); }
c(){
  case "$*" in
    'ps --all --quiet app') : ;;
    'ps --all --format table {{.Service}}\\t{{.State}}\\t{{.Status}}') printf 'SERVICE STATE STATUS\\npg running Up 2 minutes (healthy)\\n';;
    *) echo "UNEXPECTED COMPOSE: $*" >&2; return 99;;
  esac
}
d(){
  case "$*" in
    'container ls -a --quiet --filter label=com.docker.compose.project=synthetic-project') printf 'cccccccccccc\\n';;
    'container inspect --format {{index .Config.Labels "com.docker.compose.project.config_files"}} cccccccccccc') printf '%s\\n' "$PWD/compose.yaml";;
    'container inspect --format Service='*) printf 'Service=pg Status=running Health=healthy RestartCount=0 OOMKilled=false ExitCode=0\\n';;
    'volume ls --format {{.Name}} --filter label=com.docker.compose.project=synthetic-project') printf 'synthetic-project_pg\\n';;
    *) echo "UNEXPECTED DOCKER: $*" >&2; return 99;;
  esac
}
''')
            (root / "SHA256SUMS").write_text("".join(
                f"{hashlib.sha256((root / name).read_bytes()).hexdigest()}  {name}\n"
                for name in ("maintain.sh", "compose-chain.sh")))
            diag = subprocess.run(
                ["/bin/bash", str(root / "maintain.sh"), "synthetic-project", str(cfg), "diagnose"],
                cwd=root, env={"PATH": "/usr/bin:/bin", "HOME": str(root), "LC_ALL": "C"},
                text=True, capture_output=True, timeout=10,
            )
            self.assertEqual(diag.returncode, 0, diag.stdout + diag.stderr)
            self.assertIn("Partial install detected", diag.stderr)
            self.assertIn("Service=pg Status=running Health=healthy", diag.stdout)
            stop = subprocess.run(
                ["/bin/bash", str(root / "maintain.sh"), "synthetic-project", str(cfg), "stop-app"],
                cwd=root, env={"PATH": "/usr/bin:/bin", "HOME": str(root), "LC_ALL": "C"},
                text=True, capture_output=True, timeout=10,
            )
            self.assertNotEqual(stop.returncode, 0)
            self.assertIn("Cannot uniquely identify existing App", stop.stderr)


class PayloadLockTest(unittest.TestCase):
    def test_payload_lock_all_23_source_bytes_and_git_modes(self):
        repo = ROOT.parents[3]
        rows = (ROOT.parent / "locks/payload-sha256.tsv").read_text().splitlines()
        self.assertEqual(len(rows), 23)
        names = set()
        for row in rows:
            digest, mode, name, path = row.split("\t")
            with self.subTest(name=name):
                self.assertNotIn(name, names)
                names.add(name)
                source = repo / path
                self.assertTrue(source.is_file() and not source.is_symlink())
                self.assertEqual(hashlib.sha256(source.read_bytes()).hexdigest(), digest)
                self.assertIn(mode, ("0644", "0755"))
                git_row = subprocess.check_output(["git", "ls-files", "--stage", "--", path], cwd=repo, text=True).strip()
                self.assertEqual(git_row.split()[0], "100" + mode[1:])
                # Git records only the executable bit; packaging restores exact 0644/0755.
                self.assertEqual(bool(source.stat().st_mode & 0o111), mode == "0755")

    def test_image_identities_canonical_digests(self):
        repo = ROOT.parents[3]
        identities = json.loads((repo / "release/v2/install/locks/image-identities.json").read_text(encoding="utf-8"))
        sha_re = re.compile(r"sha256:[0-9a-f]{64}")
        self.assertRegex(identities["app_remote_digest"], r"^sha256:[0-9a-f]{64}$")
        for key in ("product_source_commit", "product_source_tree", "public_engineering_commit", "public_engineering_tree"):
            self.assertRegex(identities[key], r"^[0-9a-f]{40}$", msg=key)
        self.assertEqual(set(identities["images"]), {"pg", "valkey", "app", "worker"})
        for role, entry in identities["images"].items():
            with self.subTest(role=role):
                ref_repo, sep, ref_digest = entry["ref"].partition("@")
                self.assertEqual(sep, "@")
                self.assertTrue(ref_repo)
                self.assertIsNotNone(sha_re.fullmatch(ref_digest), msg=f"{role}.ref")
                for field in ("platform_manifest", "config_digest", "archive_sha256", "registry_tag_digest", "local_platform_manifest"):
                    if field in entry:
                        self.assertIsNotNone(sha_re.fullmatch(entry[field]), msg=f"{role}.{field}")
                diff_ids = entry["diff_ids"]
                self.assertIsInstance(diff_ids, list)
                self.assertGreater(len(diff_ids), 0)
                for idx, digest in enumerate(diff_ids):
                    self.assertIsNotNone(sha_re.fullmatch(digest), msg=f"{role}.diff_ids[{idx}]")
                self.assertEqual(len(set(diff_ids)), len(diff_ids), msg=f"{role}.diff_ids duplicate")

    def test_new31_synology_templates_match_frozen_image_identities(self):
        repo = ROOT.parents[3]
        identities = json.loads((repo / "release/v2/install/locks/image-identities.json").read_text(encoding="utf-8"))
        expected = {
            "YLREADER_APP_IMAGE": identities["images"]["app"]["ref"],
            "YLREADER_WORKER_IMAGE": identities["images"]["worker"]["ref"],
            "YLREADER_PG_IMAGE": identities["images"]["pg"]["ref"],
            "YLREADER_VALKEY_IMAGE": identities["images"]["valkey"]["ref"],
        }
        for rel in ("deploy/synology/.env.example", "deploy/synology/init-synology.sh"):
            text = (repo / rel).read_text(encoding="utf-8")
            for var, ref in expected.items():
                matches = re.findall(rf"^{var}=(.+)$", text, flags=re.M)
                self.assertEqual(matches, [ref], msg=f"{rel}: {var}")
        compose_text = (repo / "deploy/synology/docker-compose.yml").read_text(encoding="utf-8")
        image_specs = re.findall(r"^\s+image:\s+\$\{(YLREADER_[A-Z_]+_IMAGE):-([^}]+)\}\s*$", compose_text, flags=re.M)
        self.assertEqual(len(image_specs), 7, msg="expected 7 service image refs in deploy/synology/docker-compose.yml")
        for var, default_ref in image_specs:
            self.assertIn(var, expected)
            self.assertEqual(default_ref, expected[var], msg=f"docker-compose.yml default for {var}")

    def test_new35_write_config_atomic_publish_and_no_partial_file(self):
        with tempfile.TemporaryDirectory() as tmp:
            target = Path(tmp) / ".env"
            values = setup.make_config(
                ROOT, "192.168.1.24", "18443", "https://192.168.1.24:18443",
                "/tmp/tls", "10.253.1.0/24", "10.253.2.0/24", None,
            )
            # 1. Partial write / EFBIG must leave neither .env nor stray temp files, allowing retry.
            real_fdopen = setup.os.fdopen

            class FailingStream:
                def __init__(self, inner):
                    self._inner = inner

                def __enter__(self):
                    return self

                def __exit__(self, *exc):
                    self._inner.close()

                def write(self, data):
                    self._inner.write(data[:32])
                    self._inner.flush()
                    raise OSError(errno.EFBIG, "File too large")

            with patch.object(setup.os, "fdopen", side_effect=lambda fd, mode: FailingStream(real_fdopen(fd, mode))):
                with self.assertRaises(OSError) as ctx:
                    setup.write_config(target, values)
                self.assertEqual(ctx.exception.errno, errno.EFBIG)
            self.assertFalse(target.exists())
            self.assertEqual(list(Path(tmp).iterdir()), [])

            # 2. Retry succeeds atomically with mode 0600, nlink=1, and no leftover temp files.
            setup.write_config(target, values)
            st = target.lstat()
            self.assertEqual(stat.S_IMODE(st.st_mode), 0o600)
            self.assertEqual(st.st_nlink, 1)
            self.assertEqual(list(Path(tmp).iterdir()), [target])

            # 3. Existing .env is never overwritten; failed publish cleans up its temp file.
            original = target.read_bytes()
            with self.assertRaises(FileExistsError):
                setup.write_config(target, values)
            self.assertEqual(target.read_bytes(), original)
            self.assertEqual(list(Path(tmp).iterdir()), [target])

        # Verify init-synology.sh uses private temp file + atomic no-overwrite ln publish and passes bash -n.
        repo = ROOT.parents[3]
        init_script = repo / "deploy/synology/init-synology.sh"
        script_text = init_script.read_text(encoding="utf-8")
        self.assertIn('ENV_TMP="$(mktemp "$TARGET_DIR/.env.tmp.XXXXXX")"', script_text)
        self.assertIn('ln "$ENV_TMP" "$TARGET_DIR/.env"', script_text)
        self.assertIn("trap cleanup_env_tmp EXIT", script_text)
        syntax = subprocess.run(["/bin/bash", "-n", str(init_script)], capture_output=True, text=True, timeout=10)
        self.assertEqual(syntax.returncode, 0, syntax.stderr)

    def test_new37_setup_cli_rolls_back_unpublished_config_dir_and_allows_retry(self):
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp)
            pkg = base / "pkg"
            pkg.mkdir()
            shutil.copyfile(ROOT / "env.example", pkg / "env.example")
            shutil.copyfile(ROOT.parent / "locks/image-identities.json", pkg / "IMAGE-IDENTITIES.json")
            archive = base / "fixture.zip"
            archive.write_bytes(b"fixture")
            cfg = base / "cfg"
            argv = ["setup.py", "--archive", str(archive), "--sha256", "a" * 64, "--config-dir", str(cfg), "--mode", "quick"]
            links = [{"flags": ["UP"], "link_type": "ether", "addr_info": [{"local": "192.168.10.2", "prefixlen": 24, "scope": "global"}]}]

            def run_once(write_side_effect=None, post_fail=False):
                out = io.StringIO()
                with contextlib.ExitStack() as stack:
                    stack.enter_context(patch.object(setup, "ROOT", pkg))
                    stack.enter_context(patch.object(sys, "argv", argv))
                    for name, value in {
                        "verify_archive": None,
                        "host_inputs": (links, [{"dst": "10.253.0.0/24"}], []),
                        "check_daemon_api": (1, 57),
                        "check_compose_version": None,
                        "direct_routing_guard": None,
                        "inspect_loaded_roles": ["app", "worker", "pg", "valkey"],
                        "check_port_available": True,
                        "check_bind_port_available": True,
                    }.items():
                        stack.enter_context(patch.object(setup.preflight, name, return_value=value))
                    stack.enter_context(patch.object(setup.os, "geteuid", return_value=0))
                    stack.enter_context(patch.object(setup, "local_ca", side_effect=lambda d, _lan: (d / "tls").mkdir(mode=0o750)))
                    if write_side_effect is not None:
                        stack.enter_context(patch.object(setup, "write_config", side_effect=write_side_effect))
                    if post_fail:
                        def fail_after_publish(label, *args, **kwargs):
                            if label == "执行正式全新安装链":
                                raise setup.SetupError("post-publish failure")
                        stack.enter_context(patch.object(setup, "run_step", side_effect=fail_after_publish))
                    else:
                        stack.enter_context(patch.object(setup, "run_step"))
                    stack.enter_context(patch("builtins.input", return_value="y"))
                    stack.enter_context(contextlib.redirect_stdout(out))
                    stack.enter_context(contextlib.redirect_stderr(out))
                    return setup.cli(), out.getvalue()

            # 1. ENOSPC/EFBIG during write_config must roll back the newly created unpublished config_dir.
            for err_no in (errno.EFBIG, errno.ENOSPC):
                with self.subTest(errno=err_no):
                    rc, output = run_once(write_side_effect=OSError(err_no, "disk limit"))
                    self.assertEqual(rc, 1, output)
                    self.assertFalse(cfg.exists(), "unpublished config_dir should be rolled back for retry")

            # 2. Same-argument CLI retry now succeeds and publishes .env cleanly.
            rc, output = run_once()
            self.assertEqual(rc, 0, output)
            self.assertTrue((cfg / ".env").is_file())

            # 3. Once .env exists, rerunning with the same --config-dir is still strictly refused and preserves .env.
            original_env = (cfg / ".env").read_bytes()
            rc, output = run_once()
            self.assertEqual(rc, 1, output)
            self.assertIn("配置目录已存在", output)
            self.assertEqual((cfg / ".env").read_bytes(), original_env)

            # 4. A post-publish failure after .env was created must keep config_dir and .env intact.
            cfg2 = base / "cfg-post-fail"
            argv[argv.index("--config-dir") + 1] = str(cfg2)
            rc, output = run_once(post_fail=True)
            self.assertEqual(rc, 1, output)
            self.assertTrue((cfg2 / ".env").is_file())

    def test_new38_synology_reused_cert_requires_matching_lan_ip_and_key(self):
        repo = ROOT.parents[3]
        script = repo / "deploy/synology/init-synology.sh"
        text = script.read_text(encoding="utf-8")
        normalized = text.replace('"$OPENSSL_BIN"', "openssl")
        self.assertIn('openssl verify -purpose sslserver -CAfile "$TLS_DIR/ca.pem" -verify_ip "$LAN_IP" "$TLS_DIR/fullchain.pem"', normalized)
        self.assertIn('openssl verify -purpose sslserver -CAfile "$TLS_DIR/ca.pem" -verify_ip 127.0.0.1 "$TLS_DIR/fullchain.pem"', normalized)
        self.assertIn('x509 -in "$TLS_DIR/fullchain.pem" -pubkey -noout', text)
        self.assertIn('pkey -in "$TLS_DIR/key.pem" -passin pass: -pubout </dev/null', text)
        self.assertIn('-----BEGIN ENCRYPTED PRIVATE KEY-----|Proc-Type:.*ENCRYPTED', text)
        # Verify real openssl -purpose sslserver + -verify_ip accepts the issued cert and rejects
        # changed LAN IP, clientAuth-only EKU, and missing loopback SAN.
        openssl = shutil.which("openssl")
        if openssl:
            with tempfile.TemporaryDirectory() as tmp:
                d = Path(tmp)
                subprocess.run([openssl, "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "2",
                                "-subj", "/CN=Test CA", "-addext", "basicConstraints=critical,CA:TRUE",
                                "-addext", "keyUsage=critical,keyCertSign,cRLSign",
                                "-keyout", str(d / "ca.key"), "-out", str(d / "ca.pem")],
                               check=True, capture_output=True)
                subprocess.run([openssl, "req", "-new", "-newkey", "rsa:2048", "-nodes",
                                "-subj", "/CN=Test LAN", "-keyout", str(d / "key.pem"), "-out", str(d / "leaf.csr")],
                               check=True, capture_output=True)

                def sign_leaf(name: str, ext: str) -> Path:
                    ext_file = d / f"{name}.ext"
                    cert_file = d / f"{name}.pem"
                    ext_file.write_text(ext)
                    subprocess.run([openssl, "x509", "-req", "-in", str(d / "leaf.csr"),
                                    "-CA", str(d / "ca.pem"), "-CAkey", str(d / "ca.key"),
                                    "-set_serial", "0x01", "-days", "2", "-sha256",
                                    "-extfile", str(ext_file), "-out", str(cert_file)],
                                   check=True, capture_output=True)
                    return cert_file

                good_cert = sign_leaf(
                    "good",
                    "basicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature,keyEncipherment\nextendedKeyUsage=serverAuth\nsubjectAltName=IP:192.168.1.10,IP:127.0.0.1\n",
                )
                ok_lan = subprocess.run([openssl, "verify", "-purpose", "sslserver", "-CAfile", str(d / "ca.pem"), "-verify_ip", "192.168.1.10", str(good_cert)], capture_output=True)
                ok_loopback = subprocess.run([openssl, "verify", "-purpose", "sslserver", "-CAfile", str(d / "ca.pem"), "-verify_ip", "127.0.0.1", str(good_cert)], capture_output=True)
                bad_ip = subprocess.run([openssl, "verify", "-purpose", "sslserver", "-CAfile", str(d / "ca.pem"), "-verify_ip", "192.168.1.99", str(good_cert)], capture_output=True)
                self.assertEqual(ok_lan.returncode, 0, ok_lan.stderr)
                self.assertEqual(ok_loopback.returncode, 0, ok_loopback.stderr)
                self.assertNotEqual(bad_ip.returncode, 0)

                # NEW-41: Same CA, same key, same SANs, but clientAuth-only EKU must be rejected.
                client_only_cert = sign_leaf(
                    "client_only",
                    "basicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature\nextendedKeyUsage=clientAuth\nsubjectAltName=IP:192.168.1.10,IP:127.0.0.1\n",
                )
                bad_eku = subprocess.run([openssl, "verify", "-purpose", "sslserver", "-CAfile", str(d / "ca.pem"), "-verify_ip", "192.168.1.10", str(client_only_cert)], capture_output=True)
                self.assertNotEqual(bad_eku.returncode, 0)

                # NEW-41: serverAuth cert missing 127.0.0.1 loopback SAN must be rejected.
                no_loopback_cert = sign_leaf(
                    "no_loopback",
                    "basicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature,keyEncipherment\nextendedKeyUsage=serverAuth\nsubjectAltName=IP:192.168.1.10\n",
                )
                ok_lan_only = subprocess.run([openssl, "verify", "-purpose", "sslserver", "-CAfile", str(d / "ca.pem"), "-verify_ip", "192.168.1.10", str(no_loopback_cert)], capture_output=True)
                bad_loopback = subprocess.run([openssl, "verify", "-purpose", "sslserver", "-CAfile", str(d / "ca.pem"), "-verify_ip", "127.0.0.1", str(no_loopback_cert)], capture_output=True)
                self.assertEqual(ok_lan_only.returncode, 0, ok_lan_only.stderr)
                self.assertNotEqual(bad_loopback.returncode, 0)

                # NEW-43: Encrypted PKCS#8 PEM private key matching the same valid cert must be rejected non-interactively.
                enc_key = d / "enc-key.pem"
                subprocess.run([openssl, "pkcs8", "-topk8", "-in", str(d / "key.pem"),
                                "-v2", "aes-256-cbc", "-passout", "pass:synthetic-test-pass",
                                "-out", str(enc_key)],
                               check=True, capture_output=True)
                self.assertIn("BEGIN ENCRYPTED PRIVATE KEY", enc_key.read_text(encoding="utf-8"))
                plain_pub = subprocess.run([openssl, "pkey", "-in", str(d / "key.pem"), "-passin", "pass:", "-pubout"],
                                           stdin=subprocess.DEVNULL, capture_output=True, text=True)
                cert_pub = subprocess.run([openssl, "x509", "-in", str(good_cert), "-pubkey", "-noout"],
                                          capture_output=True, text=True)
                enc_pub = subprocess.run([openssl, "pkey", "-in", str(enc_key), "-passin", "pass:", "-pubout"],
                                         stdin=subprocess.DEVNULL, capture_output=True, text=True)
                self.assertEqual(plain_pub.returncode, 0, plain_pub.stderr)
                self.assertEqual(cert_pub.returncode, 0, cert_pub.stderr)
                self.assertEqual(plain_pub.stdout, cert_pub.stdout)
                self.assertNotEqual(enc_pub.returncode, 0)

    def test_aud08_synology_init_script_ipv4_and_port_validation(self):
        repo = ROOT.parents[3]
        script = repo / "deploy/synology/init-synology.sh"
        bad_cases = [
            ("192.168.300.999", "18443", "IPv4"),
            ("192.168.1.256", "18443", "IPv4"),
            ("192.168.01.10", "18443", "IPv4"),
            ("172.15.0.1", "18443", "IPv4"),
            ("172.32.0.1", "18443", "IPv4"),
            ("8.8.8.8", "18443", "IPv4"),
            ("10.0.0.1", "0", "端口"),
            ("10.0.0.1", "65536", "端口"),
            ("10.0.0.1", "077777", "端口"),
            ("10.0.0.1", "09999", "端口"),
            ("10.0.0.1", "018443", "端口"),
            ("10.0.0.1", "abc", "端口"),
        ]
        for ip, port, expect in bad_cases:
            with self.subTest(ip=ip, port=port):
                r = subprocess.run(
                    ["/bin/bash", str(script), ip, port],
                    text=True, capture_output=True, timeout=10,
                )
                self.assertNotEqual(r.returncode, 0)
                self.assertIn(expect, r.stderr)
        # Valid RFC1918 + decimal port passes parameter validation (only fails non-root if EUID!=0).
        if setup.os.geteuid() != 0:
            for ip, port in (("10.0.0.1", "1"), ("172.16.0.255", "443"), ("172.31.255.254", "65535"), ("192.168.1.10", "18443")):
                with self.subTest(valid_ip=ip, valid_port=port):
                    r = subprocess.run(
                        ["/bin/bash", str(script), ip, port],
                        text=True, capture_output=True, timeout=10,
                    )
                    self.assertNotEqual(r.returncode, 0)
                    self.assertIn("root / sudo", r.stderr)

    def test_aud12_install_doc_free_of_stale_rc_operations(self):
        repo = ROOT.parents[3]
        pkg_spec = importlib.util.spec_from_file_location("pkg_doc_check", repo / "scripts/release/package-install.py")
        pkg_mod = importlib.util.module_from_spec(pkg_spec)
        pkg_spec.loader.exec_module(pkg_mod)
        install_md = (ROOT / "INSTALL.md").read_text(encoding="utf-8")
        main_body = install_md.split("## 附录", 1)[0]
        self.assertIn(pkg_mod.NAME, main_body)
        self.assertNotIn("v2.0.0-rc.", main_body)
        self.assertNotIn("RC.15", main_body)
        self.assertNotIn("NOT_GA_READY", install_md)

    def test_aud06_verify_release_accepts_clean_merge_and_rejects_drift(self):
        repo = ROOT.parents[3]
        pkg_spec = importlib.util.spec_from_file_location("pkg_rel_check", repo / "scripts/release/package-install.py")
        pkg_mod = importlib.util.module_from_spec(pkg_spec)
        pkg_spec.loader.exec_module(pkg_mod)

        def git_run(cwd, *args):
            env = {
                "PATH": "/usr/bin:/bin", "LC_ALL": "C",
                "GIT_AUTHOR_NAME": "Test", "GIT_AUTHOR_EMAIL": "t@example.invalid",
                "GIT_COMMITTER_NAME": "Test", "GIT_COMMITTER_EMAIL": "t@example.invalid",
                "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": "/dev/null",
            }
            return subprocess.check_output(["/usr/bin/git", "-C", str(cwd), *args], env=env, text=True).strip()

        with tempfile.TemporaryDirectory() as tmp:
            base_dir = Path(tmp)
            test_repo = base_dir / "repo"
            test_repo.mkdir()
            git_run(test_repo, "init", "-b", "main")
            # Copy all required files into temp repo for base commit.
            for rel in set(pkg_mod.SOURCES.values()) | set(pkg_mod.EXTRA):
                dst = test_repo / rel
                dst.parent.mkdir(parents=True, exist_ok=True)
                shutil.copy2(repo / rel, dst)
            git_run(test_repo, "add", ".")
            git_run(test_repo, "commit", "-m", "base")
            base_sha = git_run(test_repo, "rev-parse", "HEAD")

            # Candidate commit on branch directly parented on base_sha.
            git_run(test_repo, "checkout", "-b", "release/test")
            (test_repo / "release/v2/install/README.md").write_text("candidate release readme\n")
            git_run(test_repo, "add", ".")
            git_run(test_repo, "commit", "-m", "candidate")
            cand_sha = git_run(test_repo, "rev-parse", "HEAD")
            cand_tree = git_run(test_repo, "rev-parse", "HEAD^{tree}")

            # Two-parent no-ff merge commit onto main (same shape as GitHub PR merge).
            git_run(test_repo, "checkout", "main")
            git_run(test_repo, "merge", "--no-ff", "release/test", "-m", "merge candidate")
            merge_sha = git_run(test_repo, "rev-parse", "HEAD")
            merge_tree = git_run(test_repo, "rev-parse", "HEAD^{tree}")
            self.assertEqual(merge_tree, cand_tree)

            with patch.object(pkg_mod, "BASE", base_sha), patch.object(
                pkg_mod, "IDENTITIES_HASH",
                hashlib.sha256((test_repo / "release/v2/install/locks/image-identities.json").read_bytes()).hexdigest(),
            ):
                # Strict candidate verify rejects two-parent merge commit.
                with self.assertRaisesRegex(ValueError, "exact frozen parent"):
                    pkg_mod.pinned_inputs(test_repo, merge_sha, merge_tree, allow_release_merge=False)
                # verify-release accepts exact two-parent merge commit with identical tree.
                files = pkg_mod.pinned_inputs(test_repo, merge_sha, merge_tree, allow_release_merge=True)
                self.assertEqual(len(files), 24)

                # Tampered merge commit whose tree diverges from candidate must be rejected.
                (test_repo / "release/v2/install/README.md").write_text("tampered in merge\n")
                git_run(test_repo, "add", ".")
                git_run(test_repo, "commit", "--amend", "--no-edit")
                bad_merge = git_run(test_repo, "rev-parse", "HEAD")
                bad_tree = git_run(test_repo, "rev-parse", "HEAD^{tree}")
                with self.assertRaisesRegex(ValueError, "differs from merged candidate tree"):
                    pkg_mod.pinned_inputs(test_repo, bad_merge, bad_tree, allow_release_merge=True)

if __name__ == "__main__":
    unittest.main(verbosity=2)
