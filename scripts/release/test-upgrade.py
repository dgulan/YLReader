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

if __name__=="__main__":
    unittest.main(verbosity=2)
