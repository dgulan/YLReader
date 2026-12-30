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
SERVICES = {"pg":"pg","valkey":"valkey","valkey-cache":"valkey","app":"app","worker1":"worker","worker2":"worker"}
SCHEMA_OK = "schema-v2 check: ok (instance 12345678-1234-1234-1234-123456789abc)\n"


ORIGINAL_INSPECT=u.preflight.inspect_loaded_roles
ORIGINAL_CHECK=u.preflight.check_daemon_api
ORIGINAL_INSPECT_IMAGE=u.preflight.inspect_image
ORIGINAL_TLS=u.preflight.check_tls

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
        self.actual=OLD.copy(); self.installed=self.old; self.service_refs={}; self.service_dirs={}; self.runtime_ids={}; self.post_bad={}; self.post_health={}; self.post_rebuild=False
        self.states={}
        self.control_volume="fixture_cache"
        legacy=b"# legacy single-valkey v2.0.3 compose\n"
        patch.dict(u.LEGACY_BASE, {"compose.yaml":u.preflight.h(legacy)}).start()
        self.calls=[]; self.hash_inputs=[]; self.ready={"pg","valkey","worker"}; self.schema=SCHEMA_OK; self.fail_app=False
        self.args=SimpleNamespace(project_name="fixture",config_dir=self.cfgdir,archive=self.base/"archive.zip",
                                  sha256="a"*64,checksums=None,rollback=None)
        self.plan=["compose.yaml","compose.source-egress.yaml"]
        self.ids={r:format(i+1,"064x") for i,r in enumerate(SERVICES)}
        self.healthy=True; self.chain_ok=True; self.missing=None; self.api_version="1.57"; self.bad_image=None; self.bad_digest=None
        for name,value in (("ROOT",self.root),("command",self.command)):
            self.addCleanup(patch.stopall); patch.object(u,name,value).start()
        patch.object(u.preflight,"verify_archive").start()
        patch.object(u,"verify_rollback_package").start()
        patch.object(u.preflight,"check_daemon_api",return_value=(1,57)).start(); patch.object(u.preflight,"check_compose_version").start()
        patch.object(u.preflight,"inspect_loaded_roles",side_effect=ORIGINAL_INSPECT).start()
        patch.object(u.preflight,"inspect_image",side_effect=lambda docker,env,ref,version:
                     (json.loads(self.command(u.preflight.image_inspect_args(docker,env,ref,version)))[0] if self.available(ref) else None)).start()
        patch.object(u.preflight,"check_healthcheck_render").start()
        patch.object(u.preflight,"check_tls").start()
        patch.object(u.setup,"confirm").start()

    def write(self,path,values):
        path.write_text("".join(f"{k}={v}\n" for k,v in values.items()))
        path.chmod(0o600)

    def role(self,ref):
        return next(r for r in IMAGES if ref.split("@")[0]==NEW[r].split("@")[0])

    def available(self,ref):
        return ref!=NEW[self.role(ref)] or self.role(ref) in self.ready

    def image_id(self,ref):
        role=self.role(ref)
        return IMAGES[role]["config_digest"] if ref==NEW[role] else ref.split("@")[1]

    def command(self,args,stream=False):
        self.calls.append((args,stream))
        if "compose" in args:
            start=args.index("--env-file"); cfg=Path(args[start+1]); vals=u.read_config(self.root,cfg,allow_legacy_valkey_cache=True)[0]
            first_file=Path(args[args.index("-f")+1])
            if first_file.parent==self.root and "YLREADER_V2_VALKEY_CACHE_IP" not in vals:
                raise u.SetupError("required variable YLREADER_V2_VALKEY_CACHE_IP is missing a value")
            tail=args[args.index("-f")+2*len(self.plan):]
            if tail[:3]==["ps","--all","--quiet"]:
                return self.ids[tail[3]] if tail[3]!=self.missing else ""
            if tail[:2]==["config","--hash"]:
                self.hash_inputs.append((tail[2], vals[KEY[SERVICES[tail[2]]]]))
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
                for svc in tail[tail.index("worker1"):] if "worker1" in tail else [tail[-1]]:
                    self.service_refs[svc]=vals[KEY[SERVICES[svc]]]; self.service_dirs[svc]=self.root
                    if self.missing==svc:self.missing=None
                    self.states.pop(svc,None)
                self.post_rebuild=True
                return ""
        if args[0]=="bash": return ""
        if "inspect" in args and ("volume" in args or "network" in args):
            kind="volume" if "volume" in args else "network"
            name=args[-1]
            return json.dumps([{"Name":name,"Labels":{"com.docker.compose.project":"fixture",
                "com.docker.compose."+kind:name.removeprefix("fixture_")}}])
        if "container" in args and "inspect" in args:
            service=next(s for s,id in self.ids.items() if id==args[-1])
            files=[str(self.service_dirs.get(service,self.installed)/p) for p in self.plan]
            if not self.chain_ok: files=files[:1]
            ref=self.service_refs.get(service,self.actual[SERVICES[service]])
            return json.dumps([{"Id":self.ids[service],"Image":self.post_bad.get(service,self.runtime_ids.get(service,self.image_id(ref))) if self.post_rebuild else self.runtime_ids.get(service,self.image_id(ref)),"Config":{"Image":ref,"Labels":{
                "com.docker.compose.project":"fixture","com.docker.compose.service":service,
                "com.docker.compose.project.config_files":",".join(files),"com.docker.compose.config-hash":"a"*64}},
                "Mounts":[{"Destination":"/data","Type":"volume","Name":self.control_volume}] if service=="valkey" else [],
                "State":self.states.get(service,{"Status":"running","Health":{"Status":self.post_health.get(service,"healthy" if self.healthy else "unhealthy") if self.post_rebuild else ("healthy" if self.healthy else "unhealthy")}})}])
        if "pull" in args:
            self.ready.add(self.role(args[-1]))
            return ""
        if "image" in args and "inspect" in args:
            if tuple(map(int,self.api_version.split(".")))<(1,49) and "--platform" in args:
                raise u.SetupError("fake daemon rejects unsupported option")
            self.assertEqual("--platform" in args,tuple(map(int,self.api_version.split(".")))>=(1,49))
            role=self.role(args[-1])
            im=IMAGES[role]
            entry={"Os":"linux","Architecture":"arm64" if self.bad_image==role else "amd64","RepoDigests":["wrong"] if self.bad_digest==role else [args[-1]],"RootFS":{"Layers":im["diff_ids"]},"Id":self.image_id(args[-1])}
            return json.dumps([entry])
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

    def batch7_matrix(self,version,rollback=False,bad=None):
        self.api_version=version; self.bad_image=bad if bad!="digest" else None; self.bad_digest="pg" if bad=="digest" else None
        if version=="1.44":
            value=u.read_config(self.root,self.cfg)[0]
            value["YLREADER_V2_SOURCE_MODE"]="disabled"
            value.pop("YLREADER_V2_EGRESS_SUBNET",None)
            self.write(self.cfg,value); self.initial=self.cfg.read_bytes()
            self.values=value; self.plan=["compose.yaml"]
        if rollback: self.prepare_rollback()
        self.ready=set(IMAGES)
        original_run=subprocess.run
        def fake_run(args,**kw):
            if "image" in args and "inspect" in args:
                try:
                    if not self.available(args[-1]): return SimpleNamespace(returncode=1,stdout=b"[]",stderr=("Error: No such image: "+args[-1]).encode())
                    out=self.command(args)
                except u.SetupError: return SimpleNamespace(returncode=1,stdout=b"")
                return SimpleNamespace(returncode=0,stdout=out.encode())
            return original_run(args,**kw)
        with patch.object(u.preflight,"json_cmd",return_value=version), patch.object(u.preflight,"check_daemon_api",side_effect=ORIGINAL_CHECK), patch.object(u.preflight,"inspect_loaded_roles",side_effect=ORIGINAL_INSPECT), patch.object(u.preflight,"inspect_image",side_effect=ORIGINAL_INSPECT_IMAGE), patch.object(u.preflight.subprocess,"run",side_effect=fake_run):
            if bad or version in ("1.43","1.47"):
                with self.assertRaises((u.SetupError,SystemExit)): self.execute()
                self.assertEqual(self.cfg.read_bytes(),self.initial)
                self.assertFalse(any("up" in a for a,_ in self.calls))
            else:
                self.execute()
                inspects=[a for a,_ in self.calls if "image" in a and "inspect" in a]
                self.assertTrue(inspects)
                self.assertTrue(all(("--platform" in a)==(tuple(map(int,version.split(".")))>=(1,49)) for a in inspects))

    def test_batch7_y016_upgrade_144(self): self.batch7_matrix("1.44")
    def test_batch7_y016_upgrade_148(self): self.batch7_matrix("1.48")
    def test_batch7_y016_upgrade_149(self): self.batch7_matrix("1.49")
    def test_batch7_y016_upgrade_157(self): self.batch7_matrix("1.57")
    def test_batch7_y016_rollback_144(self): self.batch7_matrix("1.44",True)
    def test_batch7_y016_rollback_148(self): self.batch7_matrix("1.48",True)
    def test_batch7_y016_rollback_149(self): self.batch7_matrix("1.49",True)
    def test_batch7_y016_rollback_157(self): self.batch7_matrix("1.57",True)
    def test_batch7_y016_upgrade_refuses_bad_platform(self): self.batch7_matrix("1.48",bad="pg")
    def test_batch7_y016_rollback_refuses_bad_platform(self): self.batch7_matrix("1.48",True,bad="pg")
    def test_batch7_y016_upgrade_refuses_bad_digest(self): self.batch7_matrix("1.48",bad="digest")
    def test_batch7_y016_rollback_refuses_bad_digest(self): self.batch7_matrix("1.48",True,bad="digest")
    def test_batch7_y016_upgrade_refuses_low_api(self): self.batch7_matrix("1.47")
    def test_r2_ops01_interrupted_journal_never_publishes_before_sync(self):
        state=self.cfgdir/".upgrade-state.json"
        target=self.values | {KEY[r]:v for r,v in NEW.items()}
        raw=u.changed_bytes(self.initial,target)
        args=(state,"fixture",self.cfg,self.initial,raw,target)
        with patch.object(u.os,"fsync",side_effect=OSError("interrupted")), self.assertRaises(OSError):
            u.write_transition(*args)
        self.assertFalse(state.exists())
        self.assertEqual(list(self.cfgdir.iterdir()),[self.cfg])
        with patch.object(u.os,"replace",wraps=u.os.replace) as publish:
            u.write_transition(*args)
        src,dest=publish.call_args.args
        self.assertEqual(Path(src).parent,state.parent)
        self.assertEqual(dest,state)
        self.assertEqual(state.stat().st_mode & 0o777,0o600)
        self.assertEqual(json.loads(state.read_bytes())["phase"],"prepared")

    def test_journal_replace_failure_leaves_old_config_and_allows_retry(self):
        with patch.object(u.os,"replace",side_effect=OSError("rename failed")), self.assertRaises(OSError):
            self.execute()
        self.assertEqual(self.cfg.read_bytes(),self.initial)
        self.assertFalse(list(self.cfgdir.glob(".upgrade-state*")))
        self.assertFalse(any("up" in args for args,_ in self.calls))
        self.assertIn("升级完成",self.execute())

    def test_journal_directory_sync_failure_can_resume_before_config_switch(self):
        state=self.cfgdir/".upgrade-state.json"
        with patch.object(u,"sync_directory",side_effect=OSError("directory sync failed")), self.assertRaises(OSError):
            self.execute()
        self.assertEqual(self.cfg.read_bytes(),self.initial)
        backup=self.cfgdir/json.loads(state.read_bytes())["backup"]
        self.assertEqual(backup.read_bytes(),self.initial)
        self.assertIn(str(backup),self.execute())
        self.assertEqual(list(self.cfgdir.glob("*.bak")),[backup])
        self.assertFalse(state.exists())

    def test_journal_existing_destination_is_never_replaced(self):
        state=self.cfgdir/".upgrade-state.json"
        state.write_bytes(b"preserve")
        target=self.values | {KEY[r]:v for r,v in NEW.items()}
        with self.assertRaises(u.SetupError):
            u.write_transition(state,"fixture",self.cfg,self.initial,u.changed_bytes(self.initial,target),target)
        self.assertEqual(state.read_bytes(),b"preserve")
        self.assertEqual(list(self.cfgdir.glob(".upgrade-state*")),[state])

    def interrupted_app(self):
        self.fail_app=True
        with self.assertRaises(u.SetupError): self.execute()
        self.initial=self.cfg.read_bytes()
        self.fail_app=False
        self.post_rebuild=False
        self.installed=self.root
        self.calls.clear()
        self.assertTrue((self.cfgdir/".upgrade-state.json").is_file())

    def test_r2_ops02_old_healthy_app_in_target_directory_is_recreated(self):
        self.interrupted_app()
        out=self.execute()
        self.assertEqual([a[-1] for a,_ in self.calls if "up" in a],["app"],out)
        self.assertFalse((self.cfgdir/".upgrade-state.json").exists())

    def test_r2_ops03_forward_resume_after_container_removal(self):
        self.interrupted_app()
        backup=list(self.cfgdir.glob("*.bak"))
        for service in ("pg","valkey"):
            self.missing=service
            with self.assertRaises((ValueError,SystemExit)): self.execute()
        for service in ("worker1","worker2","app"):
            with self.subTest(service=service):
                self.calls.clear()
                self.missing=service
                self.fail_app=service!="app"
                if self.fail_app:
                    with self.assertRaisesRegex(u.SetupError,"synthetic app failure"): self.execute()
                    self.assertTrue(any("up" in a and "worker1" in a and "worker2" in a for a,_ in self.calls))
                else:
                    self.assertIn("升级完成",self.execute())
                self.assertTrue(any("up" in a and a[-1]=="app" for a,_ in self.calls))
                self.assertEqual(list(self.cfgdir.glob("*.bak")),backup)
        self.assertFalse((self.cfgdir/".upgrade-state.json").exists())

    def test_audit_p1_1_rollback_resume(self):
        old=self.prepare_rollback()
        self.fail_app=True
        with self.assertRaises(u.SetupError): self.execute()
        self.assertEqual(self.cfg.read_bytes(),old.read_bytes())
        self.initial=self.cfg.read_bytes()
        self.fail_app=False
        self.hash_inputs.clear()
        self.assertIn("回退完成",self.execute())
        self.assertIn(("app",NEW["app"]),self.hash_inputs)
        self.assertEqual(self.cfg.read_bytes(),old.read_bytes())
        self.assertFalse((self.cfgdir/".upgrade-state.json").exists())

    def test_audit_p1_2_tls_refused_before_switch(self):
        # Existing fixture supplies a missing real TLS directory; this must block.
        with patch.object(u.preflight,"check_tls",side_effect=ORIGINAL_TLS) as check:
            self.refused()
            check.assert_called_once()

    def test_audit_p2_1_upgrade_resume_backup(self):
        self.fail_app=True
        with self.assertRaises(u.SetupError): self.execute()
        saved=list(self.cfgdir.glob("*.bak"));self.assertEqual(len(saved),1)
        self.initial=self.cfg.read_bytes()
        self.fail_app=False
        # On the retry the App is present at the target but unhealthy.
        self.actual=NEW.copy()
        out=self.execute()
        self.assertEqual(list(self.cfgdir.glob("*.bak")),saved)
        self.assertIn(str(saved[0]),out)
        self.assertFalse((self.cfgdir/".upgrade-state.json").exists())

    def test_audit_state_hardlink_and_tamper_refused(self):
        old=self.prepare_rollback()
        self.fail_app=True
        with self.assertRaises(u.SetupError): self.execute()
        self.initial=self.cfg.read_bytes()
        self.fail_app=False
        state=self.cfgdir/".upgrade-state.json"
        original=state.read_bytes()
        alias=self.cfgdir/"alias"
        alias.hardlink_to(state)
        with self.assertRaises((ValueError,OSError)):self.execute()
        alias.unlink()
        state.write_text(json.dumps(json.loads(original)|{"target_sha256":"0"*64}))
        with self.assertRaises((ValueError,OSError)):self.execute()
        self.assertEqual(self.cfg.read_bytes(),old.read_bytes())
        state.write_bytes(original)
        self.assertIn("回退完成",self.execute())

    def test_audit_same_configuration_without_state_no_backup(self):
        self.values.update({KEY[r]:v for r,v in NEW.items()})
        self.write(self.cfg,self.values);self.initial=self.cfg.read_bytes()
        self.actual=NEW.copy();self.ready=set(NEW)
        out=self.execute()
        self.assertIn("不生成伪旧版回退备份",out)
        self.assertFalse(list(self.cfgdir.glob("*.bak")))
        self.assertFalse((self.cfgdir/".upgrade-state.json").exists())

    def test_audit_s4_same_digest_rebuild_interrupt_and_resume(self):
        self.values.update({KEY[r]:v for r,v in NEW.items()})
        self.write(self.cfg,self.values);self.initial=self.cfg.read_bytes()
        self.actual=NEW.copy();self.ready=set(NEW)
        self.fail_app=True
        with self.assertRaises(u.SetupError): self.execute()
        state=self.cfgdir/".upgrade-state.json"
        self.assertTrue(state.is_file())
        self.assertEqual(json.loads(state.read_text())["phase"],"rebuild")
        self.assertFalse(list(self.cfgdir.glob("*.bak")))
        # Simulate App removed mid-recreate, then resume cleanly.
        self.missing="app"
        self.fail_app=False
        out=self.execute()
        self.assertIn("升级完成",out)
        self.assertFalse(state.exists())

    def test_audit_s4_project_lock_contention(self):
        import os as _os
        lock_dir=self.base/"locks"
        with patch.dict(_os.environ,{"YLREADER_LOCK_DIR":str(lock_dir)}):
            pfd=u.open_project_lock("fixture")
            try:
                with self.assertRaises(BlockingIOError):
                    self.execute()
            finally:
                _os.close(pfd)

    def test_audit_dual_tls_failure_before_change(self):
        self.values.update({"YLREADER_V2_ACCESS_MODE":"dual","YLREADER_V2_PUBLIC_TLS_DIR":"/tmp/synthetic-public-tls",
                            "YLREADER_V2_PUBLIC_ORIGIN":"https://192.0.0.9:24443","YLREADER_V2_PUBLIC_HOST_PORT":"19443",
                            "YLREADER_V2_PUBLIC_BOUNDARY":"confirmed"})
        self.write(self.cfg,self.values);self.initial=self.cfg.read_bytes()
        with patch.object(u.preflight,"check_tls",side_effect=[None,SystemExit("REFUSE: public TLS invalid")]) as check:
            self.refused()
            self.assertEqual(check.call_count,2)
            self.assertEqual(check.call_args_list[0].args[1],("192.168.1.24","127.0.0.1"))
            self.assertEqual(check.call_args_list[1].args[1],("192.0.0.9",))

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

    def test_v204_legacy_single_valkey_upgrade_to_dual_valkey(self):
        legacy_values=dict(self.values)
        legacy_values.pop("YLREADER_V2_VALKEY_CACHE_IP")
        self.write(self.cfg,legacy_values)
        self.initial=self.cfg.read_bytes()
        # Simulate pre-v2.0.4 installed compose.yaml (single-Valkey) and absent valkey-cache container.
        (self.old/"compose.yaml").write_text("# legacy single-valkey v2.0.3 compose\n")
        self.missing="valkey-cache"
        out=self.execute()
        self.assertIn("升级完成",out)
        upgraded=u.read_config(self.root,self.cfg)[0]
        self.assertEqual(upgraded["YLREADER_V2_VALKEY_CACHE_IP"],"10.253.1.12")
        self.assertEqual(upgraded[KEY["app"]],NEW["app"])
        ups=[a[-1] for a,_ in self.calls if "up" in a]
        self.assertEqual(ups,["valkey","valkey-cache","app"])
        backups=list(self.cfgdir.glob(".env.pre-upgrade-*.bak"))
        self.assertEqual(len(backups),1)
        self.assertEqual(backups[0].read_bytes(),self.initial)

    def test_v205_legacy_single_valkey_upgrade_interrupted_resume(self):
        legacy_values=dict(self.values)
        legacy_values.pop("YLREADER_V2_VALKEY_CACHE_IP")
        self.write(self.cfg,legacy_values)
        self.initial=self.cfg.read_bytes()
        (self.old/"compose.yaml").write_text("# legacy single-valkey v2.0.3 compose\n")
        self.missing="valkey-cache"
        self.fail_app=True
        with self.assertRaises(u.SetupError):
            self.execute()
        # Resume after app failure: .env already has YLREADER_V2_VALKEY_CACHE_IP,
        # valkey & valkey-cache are on self.root, while pg still references self.old.
        self.fail_app=False
        self.initial=self.cfg.read_bytes()
        self.calls.clear()
        out=self.execute()
        self.assertIn("升级完成",out)
        ups=[a[-1] for a,_ in self.calls if "up" in a]
        self.assertEqual(ups,["app"])

    def interrupted_dual(self):
        values = dict(self.values)
        values.pop("YLREADER_V2_VALKEY_CACHE_IP")
        self.write(self.cfg,values)
        (self.old/"compose.yaml").write_text("# legacy single-valkey v2.0.3 compose\n")
        self.initial=self.cfg.read_bytes()
        self.missing="valkey-cache"
        self.fail_app=True
        with self.assertRaisesRegex(u.SetupError,"synthetic app failure"):
            self.execute()
        self.fail_app=False
        self.initial=self.cfg.read_bytes()
        self.calls.clear()

    def test_resume_dual_created_control_and_exited_cache(self):
        self.interrupted_dual()
        self.states={"valkey":{"Status":"created"},"valkey-cache":{"Status":"exited"}}
        self.assertIn("升级完成",self.execute())
        ups=[a for a,_ in self.calls if "up" in a]
        self.assertEqual([a[-1] for a in ups],["valkey","valkey-cache","app"])
        for a in ups[:2]:
            self.assertIn("--no-recreate",a)
            self.assertIn("--wait",a)
        self.assertFalse((self.cfgdir/".upgrade-state.json").exists())

    def test_resume_dual_missing_control_and_starting_cache(self):
        self.interrupted_dual()
        self.missing="valkey"
        self.states={"valkey-cache":{"Status":"running","Health":{"Status":"starting"}}}
        self.assertIn("升级完成",self.execute())
        self.assertEqual([a[-1] for a,_ in self.calls if "up" in a],["valkey","valkey-cache","app"])

    def test_resume_dual_refuses_wrong_volume_and_unhealthy_cache(self):
        self.interrupted_dual()
        self.control_volume="other_cache"
        with self.assertRaisesRegex(u.SetupError,"数据卷"):
            self.execute()
        self.control_volume="fixture_cache"
        self.states={"valkey-cache":{"Status":"running","Health":{"Status":"unhealthy"}}}
        with self.assertRaisesRegex(u.SetupError,"健康"):
            self.execute()
        self.assertFalse(any("up" in a for a,_ in self.calls))
        self.assertTrue((self.cfgdir/".upgrade-state.json").exists())

    def test_completed_dual_rechecks_retained_pg_and_workers(self):
        self.interrupted_dual()
        self.assertIn("升级完成",self.execute())
        self.calls.clear()
        self.assertIn("无需重复升级",self.execute())
        self.assertFalse(any("up" in a for a,_ in self.calls))
        (self.old/"compose.yaml").write_text("# drift\n")
        with self.assertRaisesRegex(u.SetupError,"Compose 链"):
            self.execute()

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

    def test_audit_pending_upgrade_autodetect(self):
        directory,raw=self.instance("fixture")
        backup=directory/".env.pre-upgrade-fixture.bak"
        u.backup_env(backup,raw)
        new=u.read_config(ROOT,backup)[0]|{KEY["app"]:NEW["app"]}
        target=u.changed_bytes(raw,new)
        u.write_transition(directory/".upgrade-state.json","fixture",backup,raw,target,new)
        (directory/".env").write_bytes(target)
        u.select_target(self.args)
        self.assertEqual((self.args.project_name,self.args.config_dir),("fixture",directory))
        self.assertFalse(u.matching_config(directory,str(directory/"tls"),
                        OLD["app"].split("@")[0]+"@sha256:"+"2"*64,"fixture"))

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
