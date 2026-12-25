#!/usr/bin/env python3
"""同代固定摘要升级：仅替换 App/Worker，绝不执行迁移或删除数据。"""
import datetime
import fcntl
import json
import os
from pathlib import Path
import re
import shlex
import stat
import subprocess
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
import preflight
import setup
from setup import DOCKER, SetupError, env
from install_plan import read_config

ROOT = Path(__file__).resolve().parent
REPOS = {"app":"ghcr.io/dgulan/ylreader", "worker":"ghcr.io/dgulan/ylreader-worker",
         "pg":"docker.io/library/postgres", "valkey":"docker.io/valkey/valkey"}
KEYS = {r:"YLREADER_"+r.upper()+"_IMAGE" for r in REPOS}
ROLES = {"app":"app", "worker1":"worker", "worker2":"worker", "pg":"pg", "valkey":"valkey",
         "migrate":"app", "permissions":"pg"}
VOLUMES = {"pg","cache","storage","cover_cache","ipc1","ipc2"}
SCHEMA = r"schema-v2 check: ok \(instance [0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\)\n?"


def require(ok, message):
    if not ok:
        raise SetupError(message)


def command(args, stream=False):
    result = subprocess.run(args, cwd=ROOT, env=env(), stdin=subprocess.DEVNULL,
                            capture_output=not stream, text=True)
    require(result.returncode == 0, "Docker 操作失败；请检查阶段提示及 INSTALL.md")
    return result.stdout or ""


def compose(root, cfg, project, files):
    return DOCKER+["compose","--project-name",project,"--env-file",str(cfg)]+[
        x for f in files for x in ("-f",str(root/f))]


def private_bytes(path):
    with os.fdopen(os.open(path, os.O_RDONLY|os.O_NOFOLLOW|os.O_NONBLOCK), "rb") as f:
        s = os.fstat(f.fileno())
        require(stat.S_ISREG(s.st_mode) and s.st_uid == os.getuid() and
                stat.S_IMODE(s.st_mode) == 0o600 and s.st_nlink == 1, "需要当前用户独占的 0600 普通配置文件")
        return f.read()


def fixed(ref, role):
    return re.fullmatch(re.escape(REPOS[role])+r"@sha256:[0-9a-f]{64}", ref) is not None


def changed_bytes(raw, values):
    # Preserve comments, ordering, line endings and every non-image byte.
    return re.sub(rb"(?m)^(YLREADER_(?:APP|WORKER)_IMAGE)=([^\r\n]+)",
                  lambda m:m[1]+b"="+values[m[1].decode()].encode("ascii"),raw)


def backup_env(path, raw):
    with os.fdopen(os.open(path, os.O_WRONLY|os.O_CREAT|os.O_EXCL|os.O_NOFOLLOW,0o600),"wb") as f:
        f.write(raw)
        f.flush()
        os.fsync(f.fileno())


def execute(a):
    require(sys.version_info >= (3,9) and re.fullmatch(r"[a-z0-9][a-z0-9_-]*",a.project_name),
            "Python >= 3.9 与合法 Compose 项目名必需")
    directory=a.config_dir
    require(directory.is_absolute() and directory == directory.resolve() and directory.is_dir(),
            "配置目录必须为真实绝对路径")
    # No new permanent lock file; serialize this script on the existing config directory.
    fd=os.open(directory,os.O_RDONLY|os.O_DIRECTORY|os.O_NOFOLLOW)
    try:
        fcntl.flock(fd,fcntl.LOCK_EX|fcntl.LOCK_NB)
        upgrade_locked(a,directory/".env")
    finally:
        os.close(fd)


def verify_rollback_package():
    rows=(ROOT/"SHA256SUMS").read_text().splitlines()
    names=set()
    for line in rows:
        match=re.fullmatch(r"([0-9a-f]{64})  ([A-Za-z0-9][A-Za-z0-9_.-]*)",line)
        require(match and match[2] not in names and match[2]!="SHA256SUMS","安装包校验清单无效")
        path=ROOT/match[2]
        require(path.is_file() and not path.is_symlink() and preflight.h(path.read_bytes())==match[1],
                "安装包内容校验失败")
        names.add(match[2])
    require(names=={f.name for f in ROOT.iterdir()}-{"SHA256SUMS"} and
            {"upgrade.py","compose.yaml","maintain.sh","IMAGE-IDENTITIES.json"}<=names,"安装包成员不一致")


def upgrade_locked(a,cfg):
    raw=private_bytes(cfg)
    old,_,source,files=read_config(ROOT,cfg)
    require(all(fixed(old[k],r) for r,k in KEYS.items()),"当前镜像不是受支持的固定摘要")
    new=old.copy()
    images=None
    if a.rollback:
        verify_rollback_package()
        backup=a.rollback.absolute()
        require(backup.parent==cfg.parent and backup!=cfg and backup.name.startswith(".env.pre-upgrade-")
                and backup.name.endswith(".bak"),"回退文件必须为同一配置目录内的原升级备份")
        desired=private_bytes(backup)
        new=read_config(ROOT,backup)[0]
        require(changed_bytes(raw,new)==desired,"备份除 App/Worker 镜像外存在差异；拒绝回退")
    else:
        require(a.archive and bool(a.sha256)!=bool(a.checksums),"--archive 与 --sha256 / --checksums 二选一必需")
        digest=a.sha256 or setup.external_digest(a.checksums,a.archive,ROOT)
        preflight.verify_archive(ROOT,a.archive,digest)
        book=json.loads((ROOT/"IMAGE-IDENTITIES.json").read_text())
        require(book.get("phase")=="PUBLIC-RELEASE" and book.get("public_executable") is True
                and set(book["images"])==set(REPOS),"必须为正式公开的四固定镜像安装包")
        images=book["images"]
        new.update({k:images[r]["ref"] for r,k in KEYS.items()})
        desired=changed_bytes(raw,new)
    require(all(fixed(new[k],r) for r,k in KEYS.items()),"目标镜像不是受支持的固定摘要")
    require(all(old[KEYS[r]]==new[KEYS[r]] for r in ("pg","valkey")),
            "PG/Valkey 摘要变化；改走 BACKUP-RECOVERY.md Format 2 备份与独立恢复")
    require(all(old[k]==new[k] for k in old if k not in (KEYS["app"],KEYS["worker"])),
            "只允许改变 App/Worker 镜像")
    preflight.check_daemon_api(DOCKER,env(),source=="enabled")
    preflight.check_compose_version(DOCKER,env(),source=="enabled")
    c=compose(ROOT,cfg,a.project_name,files)
    tmp=None
    try:
        with tempfile.NamedTemporaryFile(prefix=".env.upgrade-",dir=cfg.parent,delete=False) as f:
            tmp=Path(f.name)
            f.write(desired)
        require(private_bytes(tmp)==desired and read_config(ROOT,tmp)[0]==new,"候选配置不一致")
        nc=compose(ROOT,tmp,a.project_name,files)
        model=json.loads(command(nc+["config","--format","json"]))
        preflight.check_healthcheck_render(model)
        require(set(model["services"])==set(ROLES) and
                set(model["networks"])==({"private","loopback_edge","source_egress"} if source=="enabled" else {"private","loopback_edge"})
                and set(model["volumes"])==VOLUMES,"服务、网络或数据卷合同不一致")
        require(all(s["image"]==new[KEYS[ROLES[r]]] and s.get("pull_policy")=="never"
                    and not s.get("build") and not s.get("privileged") for r,s in model["services"].items()),
                "Compose 固定镜像或安全合同不一致")
        app=model["services"]["app"]
        tls={"/tls":new["YLREADER_V2_TLS_DIR"]}
        if "YLREADER_V2_PUBLIC_TLS_DIR" in new:
            tls["/public-tls"]=new["YLREADER_V2_PUBLIC_TLS_DIR"]
        mounts=[v for v in app.get("volumes",[]) if v.get("target") in ("/tls","/public-tls")]
        require(len(mounts)==len(tls) and all(v.get("type")=="bind" and v.get("read_only") is True and
                v.get("source")==tls.get(v["target"]) for v in mounts),"TLS 挂载不一致")
        require(set(app.get("networks",{}))==set(model["networks"]) and
                all(set(model["services"][r].get("networks",{}))=={"private"} for r in ("pg","valkey","migrate")) and
                all(model["services"][r].get("network_mode")=="none" and not model["services"][r].get("networks")
                    for r in ("worker1","worker2","permissions")),"服务网络隔离不一致")
        # Do not allow Compose to create a replacement network or named data volume.
        for kind,items in (("volume",model["volumes"]),("network",model["networks"])):
            for name,obj in items.items():
                expected_name=a.project_name+"_"+name
                require(obj["name"]==expected_name and not obj.get("external"),"项目资源名称不一致")
                row=json.loads(command(DOCKER+[kind,"inspect",expected_name]))
                require(len(row)==1 and row[0]["Name"]==expected_name and
                        row[0]["Labels"].get("com.docker.compose.project")==a.project_name and
                        row[0]["Labels"].get("com.docker.compose."+kind)==name,"缺少原项目资源，拒绝自动创建")
        active={}
        for service in ("pg","valkey","worker1","worker2","app"):
            sid=command(c+["ps","--all","--quiet",service]).strip()
            if not sid and a.rollback and service in ("app","worker1","worker2"):
                active[service]=(None,None,{})
                continue
            require(re.fullmatch(r"[a-f0-9]{12,64}",sid),"无法唯一识别项目服务")
            rows=json.loads(command(DOCKER+["container","inspect",sid]))
            require(len(rows)==1,"容器身份不唯一")
            row=rows[0]; labels=row["Config"]["Labels"]
            require(labels.get("com.docker.compose.project")==a.project_name and
                    labels.get("com.docker.compose.service")==service,"容器项目或服务不匹配")
            installed=[Path(p) for p in labels["com.docker.compose.project.config_files"].split(",")]
            parent=installed[0].parent
            require(installed==[parent/f for f in files] and parent.is_absolute() and
                    all(p.is_file() and not p.is_symlink() and p.read_bytes()==(ROOT/p.name).read_bytes()
                        for p in installed+[parent/"bootstrap-postgres.sh"]),
                    "现有 Compose 链或内容变化；请使用独立备份恢复流程")
            role=ROLES[service]; ref=row["Config"]["Image"]
            require(ref==old[KEYS[role]] or (a.rollback and ref==new[KEYS[role]]),
                    "实际容器镜像与配置不一致；拒绝覆盖")
            # Verify actual service config using its own installed chain and appropriate
            # image values, including the mixed old/new state after a failed upgrade.
            effective=tmp if ref!=old[KEYS[role]] else cfg
            expected=command(compose(parent,effective,a.project_name,files)+["config","--hash",service]).strip()
            require(re.fullmatch(service+r" [a-f0-9]{64}",expected) and
                    expected==service+" "+labels.get("com.docker.compose.config-hash",""),"现有容器配置已漂移")
            if service in ("pg","valkey"):
                require(row["State"]["Status"]=="running" and row["State"]["Health"]["Status"]=="healthy",
                        "PG/Valkey 必须运行且健康")
            active[service]=(ref,parent,row["State"])
        worker_changed=any(active[w][0]!=new[KEYS["worker"]] or
                           active[w][2].get("Status")!="running" for w in ("worker1","worker2"))
        if not a.rollback and raw==desired and active["app"][1]==ROOT and not worker_changed and all(
                active[s][2]["Status"]=="running" for s in active) and active["app"][2].get("Health",{}).get("Status")=="healthy":
            print("当前实例已运行该版本固定镜像，无需重复升级")
            return
        # Rollback has no new image metadata; it can only restore immutable digests
        # from the exact private backup. Validate digest and platform on each inspect.
        def loaded():
            if images is not None:
                return set(preflight.inspect_loaded_roles(DOCKER,env(),images))
            ready=set()
            for r,k in KEYS.items():
                try:
                    entries=json.loads(command(DOCKER+["image","inspect","--platform","linux/amd64",new[k]]))
                    if len(entries)==1 and entries[0]["Os"]=="linux" and entries[0]["Architecture"]=="amd64" and (
                        new[k] in entries[0]["RepoDigests"] or
                        (r in ("pg","valkey") and new[k].removeprefix("docker.io/").removeprefix("library/") in entries[0]["RepoDigests"])):
                        ready.add(r)
                except (SetupError,ValueError,KeyError):
                    pass
            return ready
        ready=loaded()
        missing=set(REPOS)-ready
        require(missing <= {r for r in ("app","worker") if a.rollback or old[KEYS[r]]!=new[KEYS[r]]},
                "固定数据镜像或未更换镜像缺失/身份不符；拒绝升级")
        print(f"项目：{a.project_name}\n配置：{cfg}\nApp：{old[KEYS['app']]} → {new[KEYS['app']]}\nWorker：{old[KEYS['worker']]} → {new[KEYS['worker']]}")
        print("PG / Valkey / 6 个数据卷 / 密码 / 证书保持不变；待拉取："+(", ".join(sorted(missing)) or "无"))
        setup.confirm("确认回退到备份配置中的旧版 App/Worker 镜像？" if a.rollback else "确认执行轻量原地升级？")
        for r in sorted(missing):
            print("拉取 "+r+"（失败请检查 Docker 代理及网络）",flush=True)
            command(DOCKER+["pull","--platform","linux/amd64",new[KEYS[r]]],stream=True)
        require(loaded()==set(REPOS),"四固定镜像身份核验失败")
        try:
            result=command(nc+["run","--rm","--no-deps","-T","migrate","schema-v2","check"])
            require(re.fullmatch(SCHEMA,result),"数据库 schema-v2 check 未通过")
        except SetupError:
            raise SetupError("数据库需迁移或身份不匹配；未切换配置，请先按 BACKUP-RECOVERY.md 备份") from None
        require(private_bytes(cfg)==raw,"配置在确认后已改变；停止")
        if not a.rollback:
            backup=cfg.parent/(".env.pre-upgrade-"+datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%dT%H%M%S%fZ")+".bak")
            backup_env(backup,raw)
        rollback=shlex.join(["python3","-B",str(ROOT/"upgrade.py"),"--rollback",str(backup),
                              "--project-name",a.project_name,"--config-dir",str(cfg.parent)])
        print("保留备份："+str(backup)+"\n回退："+rollback,flush=True)
        with tmp.open("rb") as f:
            os.fsync(f.fileno())
        os.replace(tmp,cfg)
        if worker_changed:
            command(c+["up","-d","--no-deps","--force-recreate","--no-build","--pull","never","worker1","worker2"])
        command(c+["up","-d","--no-deps","--force-recreate","--no-build","--pull","never","--wait","--wait-timeout","90","app"])
        command(["bash",str(ROOT/"maintain.sh"),a.project_name,str(cfg),"status"])
        print("回退完成" if a.rollback else "升级完成")
        print("后续维护目录："+str(ROOT))
    finally:
        if tmp is not None:
            tmp.unlink(missing_ok=True)


def main():
    os.umask(0o077)
    p=setup.SetupParser(description=__doc__,allow_abbrev=False)
    group=p.add_mutually_exclusive_group(required=True)
    group.add_argument("--archive",type=Path)
    group.add_argument("--rollback",type=Path)
    digest=p.add_mutually_exclusive_group()
    digest.add_argument("--sha256")
    digest.add_argument("--checksums",type=Path)
    p.add_argument("--project-name",default="ylreader-v2")
    p.add_argument("--config-dir",type=Path,default=Path("/opt/ylreader-v2-config"))
    a=p.parse_args()
    if bool(a.archive)!=bool(a.sha256 or a.checksums):
        p.error("升级需提供摘要；回退不接受摘要参数")
    try:
        execute(a)
        return 0
    except SetupError as exc:
        print("升级/回退停止："+str(exc),file=sys.stderr)
    except (OSError,ValueError,KeyError,TypeError,zipfile.BadZipFile,subprocess.SubprocessError,KeyboardInterrupt,SystemExit):
        print("升级/回退停止：配置、校验、容器或命令失败；请保留原安装及备份，不自动清理。",file=sys.stderr)
    return 1


if __name__=="__main__":
    sys.exit(main())
