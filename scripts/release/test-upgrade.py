#!/usr/bin/env python3
"""Synthetic, offline upgrade checks; never contact a real Docker daemon."""
import contextlib
import io
import json
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest
from types import SimpleNamespace
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[2] / "release/v2/install/payload"
sys.dont_write_bytecode = True
sys.path.insert(0, str(ROOT))
import upgrade as u

IMAGES = json.loads((ROOT.parent/"locks/image-identities.json").read_text())["images"]
KEY = {r: "YLREADER_"+r.upper()+"_IMAGE" for r in IMAGES}
NEW = {r: i["ref"] for r,i in IMAGES.items()}
OLD = NEW | {"app":NEW["app"].split("@")[0]+"@sha256:"+"1"*64}
SERVICES = {"pg":"pg","valkey":"valkey","app":"app","worker1":"worker","worker2":"worker"}
SCHEMA_OK = "schema-v2 check: ok (instance 12345678-1234-1234-1234-123456789abc)\n"


class UpgradeTest(unittest.TestCase):
    def setUp(self):
        self.temp=tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.base=Path(self.temp.name)
        self.root=self.base/"package"; self.root.mkdir()
        self.old=self.base/"old"; self.old.mkdir()
        for n in ("compose.yaml","compose.public.yaml","compose.source-egress.yaml","env.example"):
            for directory in (self.root,self.old):
                shutil.copyfile(ROOT/n,directory/n)
        for directory in (self.root,self.old):
            shutil.copyfile(ROOT.parents[1]/"bootstrap-postgres.sh", directory/"bootstrap-postgres.sh")
        (self.root/"IMAGE-IDENTITIES.json").write_text(json.dumps({"phase":"PUBLIC-RELEASE","public_executable":True,"images":IMAGES}))
        self.cfgdir=self.base/"config"; self.cfgdir.mkdir(mode=0o700)
        self.cfg=self.cfgdir/".env"
        self.values=u.setup.make_config(self.root,"192.168.1.24","18443","https://192.168.1.24:18443",
                                        "/tmp/synthetic-tls","10.253.1.0/24","10.253.2.0/24",None)
        self.values.update({KEY[r]:v for r,v in OLD.items()})
        self.write(self.cfg,self.values)
        self.initial=self.cfg.read_bytes()
        self.actual=OLD.copy(); self.installed=self.old
        self.calls=[]; self.ready={"pg","valkey","worker"}; self.schema=SCHEMA_OK; self.fail_app=False
        self.args=SimpleNamespace(project_name="fixture",config_dir=self.cfgdir,archive=self.base/"archive.zip",
                                  sha256="a"*64,checksums=None,rollback=None)
        self.plan=["compose.yaml","compose.source-egress.yaml"]
        self.ids={r:format(i+1,"064x") for i,r in enumerate(SERVICES)}
        self.healthy=True; self.chain_ok=True; self.missing=None
        for name,value in (("ROOT",self.root),("command",self.command)):
            self.addCleanup(patch.stopall); patch.object(u,name,value).start()
        patch.object(u.preflight,"verify_archive").start()
        patch.object(u,"verify_rollback_package").start()
        patch.object(u.preflight,"check_daemon_api").start(); patch.object(u.preflight,"check_compose_version").start()
        patch.object(u.preflight,"inspect_loaded_roles",side_effect=lambda *_:list(self.ready)).start()
        patch.object(u.preflight,"check_healthcheck_render").start()
        patch.object(u.setup,"confirm").start()

    def write(self,path,values):
        path.write_text("".join(f"{k}={v}\n" for k,v in values.items()))
        path.chmod(0o600)

    def command(self,args,stream=False):
        self.calls.append((args,stream))
        if "compose" in args:
            start=args.index("--env-file"); cfg=Path(args[start+1]); vals=u.read_config(self.root,cfg)[0]
            tail=args[args.index("-f")+2*len(self.plan):]
            if tail[:3]==["ps","--all","--quiet"]:
                return self.ids[tail[3]] if tail[3]!=self.missing else ""
            if tail[:2]==["config","--hash"]:
                return tail[2]+" "+"a"*64
            if tail==["config","--format","json"]:
                result=subprocess.run([*args[:2],"unix:///nonexistent-test.sock",*args[3:]],
                    env=u.env(),text=True,capture_output=True)
                self.assertEqual(result.returncode,0,result.stderr)
                return result.stdout
            if tail==["run","--rm","--no-deps","-T","migrate","schema-v2","check"]:
                self.assertEqual(self.cfg.read_bytes(),self.initial)
                return self.schema
            if tail[:2]==["up","-d"]:
                if self.fail_app and tail[-1]=="app": raise u.SetupError("synthetic app failure")
                return ""
        if args[0]=="bash": return ""
        if "inspect" in args and ("volume" in args or "network" in args):
            kind="volume" if "volume" in args else "network"
            name=args[-1]
            return json.dumps([{"Name":name,"Labels":{"com.docker.compose.project":"fixture",
                "com.docker.compose."+kind:name.removeprefix("fixture_")}}])
        if "container" in args and "inspect" in args:
            service=next(s for s,id in self.ids.items() if id==args[-1])
            files=[str(self.installed/p) for p in self.plan]
            if not self.chain_ok: files=files[:1]
            return json.dumps([{"Config":{"Image":self.actual[SERVICES[service]],"Labels":{
                "com.docker.compose.project":"fixture","com.docker.compose.service":service,
                "com.docker.compose.project.config_files":",".join(files),"com.docker.compose.config-hash":"a"*64}},
                "State":{"Status":"running","Health":{"Status":"healthy" if self.healthy else "unhealthy"}}}])
        if "pull" in args:
            self.ready.add(next(r for r,v in NEW.items() if v==args[-1]))
            return ""
        if "image" in args and "inspect" in args:
            return json.dumps([{"Os":"linux","Architecture":"amd64","RepoDigests":[args[-1]]}])
        raise AssertionError(("unexpected",args))

    def execute(self):
        out=io.StringIO()
        with contextlib.redirect_stdout(out),contextlib.redirect_stderr(out):
            u.execute(self.args)
        return out.getvalue()

    def refused(self):
        with self.assertRaises((ValueError,SystemExit)):
            self.execute()
        self.assertEqual(self.cfg.read_bytes(),self.initial)
        self.assertFalse(list(self.cfgdir.glob("*.bak")))
        self.assertFalse(any("pull" in a or "up" in a for a,_ in self.calls))
        self.assertEqual(list(self.cfgdir.iterdir()),[self.cfg])

    def test_app_only(self):
        out=self.execute()
        self.assertEqual(u.read_config(self.root,self.cfg)[0], self.values|{KEY["app"]:NEW["app"]})
        backups=list(self.cfgdir.glob("*.bak")); self.assertEqual(len(backups),1)
        self.assertEqual(backups[0].read_bytes(),self.initial); self.assertEqual(backups[0].stat().st_mode&0o777,0o600)
        self.assertEqual([a[-1] for a,s in self.calls if "pull" in a],[NEW["app"]])
        self.assertTrue(all(s for a,s in self.calls if "pull" in a))
        self.assertEqual([a[-1] for a,s in self.calls if "up" in a],["app"])
        self.assertTrue(any(a[-1]=="status" for a,_ in self.calls))
        self.assertEqual([p.name for p in self.cfgdir.iterdir() if p.name.startswith(".env.upgrade-")],[])
        self.assertIn("--rollback",out); self.assertNotIn(self.values["YLREADER_SEED_PASSWORD"],out)

    def test_schema_mismatch(self):
        self.schema="not a valid schema"
        with self.assertRaises((ValueError,SystemExit)): self.execute()
        self.assertEqual(self.cfg.read_bytes(),self.initial); self.assertFalse(list(self.cfgdir.glob("*.bak")))
        self.assertFalse(any("up" in a for a,_ in self.calls))

    def test_pg_change(self):
        self.values[KEY["pg"]]=OLD["pg"].split("@")[0]+"@sha256:"+"2"*64
        self.write(self.cfg,self.values); self.initial=self.cfg.read_bytes(); self.refused()

    def test_chain_mismatch(self):
        self.chain_ok=False; self.refused()

    def test_unhealthy(self):
        self.healthy=False; self.refused()

    def test_missing(self):
        self.missing="worker2"; self.refused()

    def test_cancel(self):
        u.setup.confirm.side_effect=u.SetupError("cancelled"); self.refused()

    def test_both_images_change(self):
        self.values[KEY["worker"]]=NEW["worker"].split("@")[0]+"@sha256:"+"3"*64
        self.actual["worker"]=self.values[KEY["worker"]]
        self.ready.remove("worker")
        self.write(self.cfg,self.values); self.initial=self.cfg.read_bytes()
        self.execute()
        self.assertEqual({a[-1] for a,s in self.calls if "pull" in a},{NEW["app"],NEW["worker"]})
        self.assertEqual([a[-1] for a,s in self.calls if "up" in a],["worker2","app"])

    def test_idempotent(self):
        self.values.update({KEY[r]:v for r,v in NEW.items()})
        self.actual=NEW.copy(); self.installed=self.root; self.ready=set(NEW)
        self.write(self.cfg,self.values); self.initial=self.cfg.read_bytes()
        self.assertIn("无需重复升级",self.execute())
        self.assertFalse(any("pull" in a or "up" in a for a,_ in self.calls))
        self.assertFalse(list(self.cfgdir.glob("*.bak")))

    def test_valkey_change(self):
        self.values[KEY["valkey"]]=NEW["valkey"].split("@")[0]+"@sha256:"+"4"*64
        self.write(self.cfg,self.values); self.initial=self.cfg.read_bytes(); self.refused()

    def test_schema_strict_uuid(self):
        self.schema="schema-v2 check: ok (instance invalid)\n"
        with self.assertRaises((ValueError,SystemExit)): self.execute()
        self.assertEqual(self.cfg.read_bytes(),self.initial); self.assertFalse(list(self.cfgdir.glob("*.bak")))

    def test_app_failure_has_backup_and_rollback(self):
        self.fail_app=True
        out=io.StringIO()
        with contextlib.redirect_stdout(out),self.assertRaises(u.SetupError):
            u.execute(self.args)
        backup=next(self.cfgdir.glob("*.bak"))
        self.assertEqual(backup.read_bytes(),self.initial)
        self.assertIn("--rollback",out.getvalue())
        self.assertIn(str(backup),out.getvalue())
        self.assertNotIn(self.values["YLREADER_SEED_PASSWORD"],out.getvalue())

    def prepare_rollback(self):
        old=self.cfgdir/".env.pre-upgrade-fixture.bak"
        self.write(old,self.values)
        self.values.update({KEY[r]:v for r,v in NEW.items()})
        self.write(self.cfg,self.values); self.initial=self.cfg.read_bytes()
        self.actual=NEW.copy(); self.installed=self.root
        self.args.rollback=old; self.args.archive=None; self.args.sha256=None
        return old

    def test_rollback(self):
        old=self.prepare_rollback()
        out=self.execute()
        self.assertEqual(self.cfg.read_bytes(),old.read_bytes())
        self.assertIn("回退完成",out)
        self.assertEqual([a[-1] for a,_ in self.calls if "up" in a],["app"])
        self.assertTrue(old.exists())

    def test_rollback_missing_app(self):
        old=self.prepare_rollback(); self.missing="app"
        self.execute()
        self.assertEqual(self.cfg.read_bytes(),old.read_bytes())

    def test_rollback_refuses_non_image_change(self):
        old=self.prepare_rollback()
        saved=u.read_config(self.root,old)[0]
        saved["YLREADER_SEED_PASSWORD"]="SyntheticChangedPassword123"
        self.write(old,saved)
        with self.assertRaises(u.SetupError): self.execute()
        self.assertEqual(self.cfg.read_bytes(),self.initial)
        self.assertEqual(self.calls,[])

    def test_rollback_bad_file_and_floating(self):
        old=self.prepare_rollback(); content=old.read_bytes()
        with self.subTest("mode"):
            old.chmod(0o644)
            with self.assertRaises(u.SetupError): self.execute()
            old.chmod(0o600)
        with self.subTest("symlink"):
            copy=self.cfgdir/"copy"; copy.write_bytes(content); copy.chmod(0o600)
            old.unlink(); old.symlink_to(copy)
            with self.assertRaises((OSError,u.SetupError)): self.execute()
            old.unlink(); old.write_bytes(content); old.chmod(0o600)
        with self.subTest("outside"):
            other=self.base/old.name; other.write_bytes(content); other.chmod(0o600)
            self.args.rollback=other
            with self.assertRaises(u.SetupError): self.execute()
            self.args.rollback=old
        with self.subTest("floating"):
            saved=u.read_config(self.root,old)[0]; saved[KEY["app"]]="ghcr.io/dgulan/ylreader:latest"
            self.write(old,saved)
            with self.assertRaises(u.SetupError): self.execute()
        self.assertEqual(self.cfg.read_bytes(),self.initial)
        self.assertEqual(self.calls,[])

class DiscoveryTest(unittest.TestCase):
    def setUp(self):
        self.tmp=tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.base=Path(self.tmp.name)
        self.default=self.base/"default"
        self.default.mkdir()
        self.rows=[]
        self.args=SimpleNamespace(project_name=None,config_dir=None,rollback=None)
        self.calls=[]
        self.out=io.StringIO()
        self.addCleanup(patch.stopall)
        patch.object(u,"command",side_effect=self.command).start()
        patch.object(u,"DEFAULT_CONFIG_DIR",self.default,create=True).start()
        patch.object(sys.stdin,"isatty",return_value=True).start()
        patch("sys.stdout",self.out).start()

    def command(self,args,stream=False):
        self.calls.append(args)
        self.assertFalse(stream)
        if args==u.DOCKER+["ps","--all","--filter","label=com.docker.compose.service=app","--format","{{.ID}}"]:
            return "\n".join(r["Id"][:12] for r in self.rows)
        if args==u.DOCKER+["container","inspect"]+[r["Id"][:12] for r in self.rows]:
            return json.dumps(self.rows)
        self.fail("discovery issued an unexpected Docker operation")

    def config(self,directory,tls,image=OLD["app"]):
        directory.mkdir(exist_ok=True)
        vals=u.setup.make_config(ROOT,"192.168.1.24","18443","https://192.168.1.24:18443",str(tls),
                                 "10.253.1.0/24","10.253.2.0/24",None)
        vals.update({KEY[r]:v for r,v in OLD.items()});vals[KEY["app"]]=image
        u.setup.write_config(directory/".env",vals)
        return (directory/".env").read_bytes()

    def row(self,name,tls,image=OLD["app"]):
        row={"Id":format(len(self.rows)+1,"012x")+"0"*52,"Config":{"Image":image,"Labels":{
            "com.docker.compose.project":name,"com.docker.compose.service":"app"}},
             "Mounts":[{"Type":"bind","Destination":"/tls","Source":str(tls)}]}
        self.rows.append(row)
        return row

    def instance(self,name):
        directory=self.base/name; tls=directory/"tls"
        raw=self.config(directory,tls); self.row(name,tls)
        return directory,raw

    def test_single_instance_autodetect(self):
        directory,raw=self.instance("fixture")
        u.select_target(self.args)
        self.assertEqual((self.args.project_name,self.args.config_dir),("fixture",directory))
        self.assertIn("检测到本机 YLReader 实例", self.out.getvalue())
        self.assertNotIn("YLREADER_SEED_PASSWORD",self.out.getvalue())
        self.assertEqual((directory/".env").read_bytes(),raw)
        self.assertEqual(len(self.calls),2)

    def test_multiple_sorted_selection_and_retry(self):
        z,_=self.instance("zeta"); a,_=self.instance("alpha")
        with patch("builtins.input",side_effect=["0","x","2"]) as read:
            u.select_target(self.args)
        self.assertEqual(read.call_count,3)
        self.assertEqual((self.args.project_name,self.args.config_dir),("zeta",z))
        self.assertLess(self.out.getvalue().index("1. alpha"),self.out.getvalue().index("2. zeta"))

    def test_multiple_noninteractive_and_eof_refuse(self):
        self.instance("alpha"); self.instance("beta")
        with patch.object(sys.stdin,"isatty",return_value=False),patch("builtins.input") as read:
            with self.assertRaises(u.SetupError):u.select_target(self.args)
            read.assert_not_called()
        with patch("builtins.input",side_effect=EOFError):
            with self.assertRaises(u.SetupError):u.select_target(self.args)
        with patch("builtins.input",side_effect=["","3","no"]) as read:
            with self.assertRaises(u.SetupError):u.select_target(self.args)
            self.assertEqual(read.call_count,3)

    def test_single_explicit_parameter_filters(self):
        a,_=self.instance("alpha"); b,_=self.instance("beta")
        self.args.project_name="beta";u.select_target(self.args)
        self.assertEqual(self.args.config_dir,b)
        self.args.project_name=None; self.args.config_dir=a; u.select_target(self.args)
        self.assertEqual(self.args.project_name,"alpha")

    def test_explicit_both_and_rollback_skip_probe(self):
        self.args.project_name="explicit"; self.args.config_dir=self.base/"cfg"
        u.select_target(self.args)
        self.assertEqual(self.calls,[])
        self.args.rollback=Path("/backup");self.args.project_name=None;self.args.config_dir=None
        u.select_target(self.args)
        self.assertEqual((self.args.project_name,self.args.config_dir),("ylreader-v2",self.default))
        self.assertEqual(self.calls,[])

    def test_external_tls_default_and_manual(self):
        tls=self.base/"outside"/"certs"; self.row("external",tls)
        self.config(self.default,tls)
        u.select_target(self.args);self.assertEqual(self.args.config_dir,self.default)
        (self.default/".env").unlink(); other=self.base/"special";self.config(other,tls)
        self.args.project_name=None;self.args.config_dir=None
        with patch("builtins.input",return_value=str(other)):
            u.select_target(self.args)
        self.assertEqual(self.args.config_dir,other)
        self.args.project_name=None;self.args.config_dir=None
        with patch("builtins.input",side_effect=EOFError):
            with self.assertRaises(u.SetupError):u.select_target(self.args)
        self.args.project_name=None;self.args.config_dir=other
        u.select_target(self.args);self.assertEqual(self.args.project_name,"external")

    def test_empty_invalid_and_no_matching_explicit_refuse(self):
        with self.assertRaises(u.SetupError):u.select_target(self.args)
        self.assertEqual(len(self.calls),1)
        self.row("bad name",self.base/"tls");self.row("tagged",self.base/"tls","ghcr.io/dgulan/ylreader:latest")
        with self.assertRaises(u.SetupError):u.select_target(self.args)
        self.instance("fixture");self.args.project_name="missing"
        with self.assertRaises(u.SetupError):u.select_target(self.args)

    def test_unsafe_config_is_never_auto_selected(self):
        directory,raw=self.instance("fixture"); f=directory/".env";f.chmod(0o644)
        self.assertIsNone(u.discover_instances(self.args)[0][1])
        f.chmod(0o600); outside=self.base/"copy";outside.write_bytes(raw);outside.chmod(0o600)
        f.unlink();f.symlink_to(outside)
        self.assertIsNone(u.discover_instances(self.args)[0][1])
        self.args.config_dir=directory
        with self.assertRaises(u.SetupError):u.select_target(self.args)
        self.assertEqual(outside.read_bytes(),raw)

    def test_cli_auto_delegates_to_original_execute(self):
        directory,raw=self.instance("fixture")
        with patch.object(sys,"argv",["upgrade.py","--archive","candidate.zip","--sha256","a"*64]), \
                patch.object(u,"execute") as execute:
            self.assertEqual(u.main(),0)
            selected=execute.call_args.args[0]
            self.assertEqual((selected.project_name,selected.config_dir),("fixture",directory))
        self.assertEqual((directory/".env").read_bytes(),raw)

    def test_duplicate_project_refuses_and_no_secrets_echoed(self):
        directory,raw=self.instance("fixture");self.row("fixture",directory/"tls")
        with self.assertRaises(u.SetupError):u.select_target(self.args)
        self.assertEqual((directory/".env").read_bytes(),raw)
        self.assertNotIn("YLREADER_SEED_PASSWORD",self.out.getvalue())

    def test_manual_wrong_identity_refuses(self):
        self.row("fixture",self.base/"external"/"tls")
        wrong=self.base/"wrong"; self.config(wrong,self.base/"not-the-same-tls")
        with patch("builtins.input",return_value=str(wrong)):
            with self.assertRaises(u.SetupError):u.select_target(self.args)

if __name__=="__main__":
    unittest.main(verbosity=2)
