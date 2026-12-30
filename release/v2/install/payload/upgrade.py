#!/usr/bin/env python3
"""同代固定摘要升级。单转双时重建控制容器，保留原卷，不执行迁移。"""
import datetime
import fcntl
import ipaddress
import json
import os
from pathlib import Path
import re
import shlex
import subprocess
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
import preflight
import setup
from setup import DOCKER, SetupError, env
from install_plan import read_config, private_bytes as read_private_bytes

ROOT = Path(__file__).resolve().parent
DEFAULT_CONFIG_DIR = Path("/opt/ylreader-v2-config")
REPOS = {"app":"ghcr.io/dgulan/ylreader", "worker":"ghcr.io/dgulan/ylreader-worker",
         "pg":"docker.io/library/postgres", "valkey":"docker.io/valkey/valkey"}
KEYS = {r:"YLREADER_"+r.upper()+"_IMAGE" for r in REPOS}
ROLES = {"app":"app", "worker1":"worker", "worker2":"worker", "pg":"pg", "valkey":"valkey",
         "valkey-cache":"valkey", "migrate":"app", "permissions":"pg"}
VOLUMES = {"pg","cache","storage","cover_cache","ipc1","ipc2"}
SCHEMA = r"schema-v2 check: ok \(instance [0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\)\n?"


# Frozen base-file digests from the v2.0.0–v2.0.3 payload manifests.
# PG and unchanged workers may still refer to this chain after the journal is gone.
LEGACY_BASE = {
    "compose.yaml": "0afc72195797ecec8f46af0c63223bdfa0b36226be1da03b84a838c6c9e7d9ac",
    "compose.compat.yaml": "2f2f4c7c0b8973285106724f4c260fc8c49425722f257ccc277b7c34d25bf158",
}


def installed_chain_matches(parent, installed, files, allow_legacy):
    if not parent.is_absolute() or installed != [parent / name for name in files]:
        return False
    for path in installed + [parent / "bootstrap-postgres.sh"]:
        if not path.is_file() or path.is_symlink():
            return False
        data = path.read_bytes()
        if data == (ROOT / path.name).read_bytes():
            continue
        if not allow_legacy or preflight.h(data) != LEGACY_BASE.get(path.name):
            return False
    return True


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
    try:
        return read_private_bytes(path)
    except ValueError as exc:
        raise SetupError(str(exc)) from None


def fixed(ref, role):
    return re.fullmatch(re.escape(REPOS[role])+r"@sha256:[0-9a-f]{64}", ref) is not None


def derive_valkey_cache_ip(values):
    net = ipaddress.IPv4Network(values["YLREADER_V2_SUBNET"])
    used = {
        net.network_address,
        net.broadcast_address,
        net.network_address + 1,
        ipaddress.IPv4Address(values["YLREADER_V2_PG_IP"]),
        ipaddress.IPv4Address(values["YLREADER_V2_VALKEY_IP"]),
    }
    preferred = net.network_address + 12
    if preferred in net and preferred not in used:
        return str(preferred)
    for host in net.hosts():
        if host not in used:
            return str(host)
    raise SetupError("私网子网无可用地址分配给 valkey-cache")


def changed_bytes(raw, values):
    # Preserve comments, ordering, line endings and every non-image byte.
    out = re.sub(rb"(?m)^(YLREADER_(?:APP|WORKER)_IMAGE)=([^\r\n]+)",
                 lambda m:m[1]+b"="+values[m[1].decode()].encode("ascii"),raw)
    if "YLREADER_V2_VALKEY_CACHE_IP" in values and not re.search(rb"(?m)^YLREADER_V2_VALKEY_CACHE_IP=", out):
        eol = b"\r\n" if b"\r\n" in out else b"\n"
        line = b"YLREADER_V2_VALKEY_CACHE_IP=" + values["YLREADER_V2_VALKEY_CACHE_IP"].encode("ascii")
        out, n = re.subn(rb"(?m)^(YLREADER_V2_VALKEY_IP=[^\r\n]+)", lambda m: m.group(1) + eol + line, out, count=1)
        if n == 0:
            if out and not out.endswith((b"\n", b"\r")):
                out += eol
            out += line + eol
    return out


def backup_env(path, raw):
    with os.fdopen(os.open(path, os.O_WRONLY|os.O_CREAT|os.O_EXCL|os.O_NOFOLLOW,0o600),"wb") as f:
        f.write(raw)
        f.flush()
        os.fsync(f.fileno())


def sync_directory(directory):
    fd=os.open(directory,os.O_RDONLY|os.O_DIRECTORY|os.O_NOFOLLOW)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def transition_record(cfg, project, raw, desired, rollback):
    """Validate an existing private transition, returning original and target bytes."""
    state=cfg.parent/".upgrade-state.json"
    if not os.path.lexists(state):
        return state,None,None,None,False
    state_raw=private_bytes(state)
    require(len(state_raw)<=4096,"升级状态记录过大")
    record=json.loads(state_raw)
    require(isinstance(record,dict) and set(record)=={"version","project","backup","before","target","original_sha256","target_sha256","phase"}
            and record["version"]==1 and record["project"]==project and record["phase"] in ("prepared","rebuild"),
            "升级状态记录格式或项目不一致")
    name=record["backup"]
    if record["phase"]=="rebuild":
        require(name=="" and not rollback,"重建状态记录无效或不支持回退")
        current=read_config(ROOT,cfg)[0]
        require(isinstance(record["before"],dict) and isinstance(record["target"],dict) and
                set(record["before"])==set(record["target"])=={KEYS["app"],KEYS["worker"]} and
                all(record["before"][KEYS[r]]==current[KEYS[r]] and record["target"][KEYS[r]]==current[KEYS[r]] for r in ("app","worker")),
                "重建状态镜像身份不一致")
        require(preflight.h(raw)==record["original_sha256"] and preflight.h(desired)==record["target_sha256"] and raw==desired,
                "重建状态与当前配置或目标不一致")
        return state,None,raw,desired,True
    require(isinstance(name,str) and re.fullmatch(r"\.env\.pre-upgrade-[A-Za-z0-9_-]+\.bak",name),
            "升级状态的备份名称无效")
    backup=cfg.parent/name
    require(not rollback or rollback.absolute()==backup,"回退必须使用原始升级备份")
    before=private_bytes(backup)
    original=read_config(ROOT,backup,allow_legacy_valkey_cache=True)[0]
    require(isinstance(record["before"],dict) and isinstance(record["target"],dict) and
            set(record["before"])==set(record["target"])=={KEYS["app"],KEYS["worker"]} and
            all(record["before"][KEYS[r]]==original[KEYS[r]] and
                isinstance(record["target"][KEYS[r]],str) and fixed(record["target"][KEYS[r]],r) for r in ("app","worker")),
            "升级状态镜像身份不一致")
    target_map=dict(record["target"])
    if "YLREADER_V2_VALKEY_CACHE_IP" not in original:
        target_map["YLREADER_V2_VALKEY_CACHE_IP"]=derive_valkey_cache_ip(original)
    target=changed_bytes(before,target_map)
    require(preflight.h(before)==record["original_sha256"] and preflight.h(target)==record["target_sha256"] and
            raw in (before,target) and desired==(before if rollback else target),
            "升级状态与当前配置或目标不一致")
    return state,backup,before,target,True


def write_transition(state, project, backup, before, target, target_values, phase="prepared"):
    if backup is not None:
        original=read_config(ROOT,backup,allow_legacy_valkey_cache=True)[0]
        backup_name=backup.name
    else:
        original=target_values
        backup_name=""
    keys=(KEYS["app"],KEYS["worker"])
    record={"version":1,"project":project,"backup":backup_name,
            "before":{k:original[k] for k in keys},"target":{k:target_values[k] for k in keys},
            "original_sha256":preflight.h(before),"target_sha256":preflight.h(target),"phase":phase}
    # The project lock serializes writers. Do not publish the journal until
    # its complete contents are durable, or replace an existing journal.
    tmp=None
    try:
        with tempfile.NamedTemporaryFile(dir=state.parent,prefix=".upgrade-state-",delete=False) as f:
            tmp=Path(f.name)
            os.fchmod(f.fileno(),0o600)
            f.write(json.dumps(record,sort_keys=True).encode("utf-8"))
            f.flush()
            os.fsync(f.fileno())
        require(not os.path.lexists(state),"升级状态记录已存在，拒绝覆盖")
        os.replace(tmp,state)
        tmp=None
        sync_directory(state.parent)
    finally:
        if tmp is not None:
            tmp.unlink(missing_ok=True)


def open_project_lock(project):
    base=os.environ.get("YLREADER_LOCK_DIR","").strip()
    if not base:
        if os.geteuid()==0 and Path("/run").is_dir() and os.access("/run",os.W_OK):
            base="/run/ylreader-v2-locks"
        else:
            base=str(Path(tempfile.gettempdir())/f"ylreader-v2-locks-{os.geteuid()}")
    lock_dir=Path(base)
    lock_dir.mkdir(mode=0o700,parents=True,exist_ok=True)
    st=os.lstat(lock_dir)
    require(not os.path.islink(lock_dir) and lock_dir.is_dir() and st.st_uid==os.geteuid(),
            "项目锁目录不安全")
    lock_path=lock_dir/f"{project}.lock"
    fd=os.open(lock_path,os.O_RDWR|os.O_CREAT|os.O_NOFOLLOW,0o600)
    try:
        fst=os.fstat(fd)
        require(fst.st_uid==os.geteuid(),"项目锁文件归属异常")
        fcntl.flock(fd,fcntl.LOCK_EX|fcntl.LOCK_NB)
    except BaseException:
        os.close(fd)
        raise
    return fd


def matching_config(directory, tls_source, image, project):
    """Only recognize an existing private config with the exact App and TLS identity."""
    try:
        if not (directory.is_absolute() and directory == directory.resolve() and
                directory.is_dir() and not directory.is_symlink()):
            return False
        cfg = directory / ".env"
        raw = private_bytes(cfg)
        values = read_config(ROOT, cfg, allow_legacy_valkey_cache=True)[0]
        if private_bytes(cfg)!=raw or values["YLREADER_V2_TLS_DIR"]!=tls_source:
            return False
        if values[KEYS["app"]]==image:
            return True
        # An interrupted upgrade can leave the old App running after the
        # target config is installed. Only the exact validated journal and
        # original backup may establish that alternate App identity.
        _,backup,_,_,_=transition_record(cfg,project,raw,raw,None)
        return backup is not None and read_config(ROOT,backup,allow_legacy_valkey_cache=True)[0][KEYS["app"]]==image
    except (OSError, ValueError, KeyError, RuntimeError):
        return False


def discover_instances(a):
    """Read-only discovery; never prints Docker inspect or .env contents."""
    ids = command(DOCKER+["ps","--all","--filter","label=com.docker.compose.service=app",
                          "--format","{{.ID}}"]).split()
    if not ids:
        return []
    require(len(set(ids))==len(ids) and all(re.fullmatch(r"[a-f0-9]{12,64}",x) for x in ids),
            "Docker App 容器身份异常")
    rows = json.loads(command(DOCKER+["container","inspect",*ids]))
    require(isinstance(rows,list) and len(rows)==len(ids) and all(
            sum(isinstance(row.get("Id"),str) and row["Id"].startswith(cid) for row in rows)==1
            for cid in ids), "Docker App 容器读回不一致")
    instances = {}
    for row in rows:
        config = row.get("Config") or {}
        labels = config.get("Labels") or {}
        project = labels.get("com.docker.compose.project")
        image = config.get("Image")
        if (not isinstance(project,str) or not re.fullmatch(r"[a-z0-9][a-z0-9_-]*",project)
                or labels.get("com.docker.compose.service")!="app"
                or not isinstance(image,str) or not fixed(image,"app")
                or (a.project_name is not None and a.project_name!=project)):
            continue
        mounts = [m for m in row.get("Mounts",[]) if m.get("Destination")=="/tls" and m.get("Type")=="bind"]
        if len(mounts)!=1 or not isinstance(mounts[0].get("Source"),str):
            continue
        tls_source = mounts[0]["Source"]
        if not Path(tls_source).is_absolute():
            continue
        directories = [a.config_dir] if a.config_dir is not None else list(dict.fromkeys(
            [Path(tls_source).parent, DEFAULT_CONFIG_DIR]))
        matches = [d for d in directories if matching_config(d,tls_source,image,project)]
        if a.config_dir is not None and not matches:
            continue
        require(project not in instances,"同一项目存在多个 App；拒绝自动选择，请核对并显式指定项目和配置目录")
        # If two distinct candidate directories match, ask rather than silently
        # replacing a possibly duplicated configuration.
        instances[project] = (matches[0] if len(matches)==1 else None,tls_source,image)
    return [(project,*instances[project]) for project in sorted(instances)]


def select_target(a):
    if a.rollback:
        # Rollback preserves the original defaults and does not discover anything.
        if a.project_name is None:
            a.project_name = "ylreader-v2"
        if a.config_dir is None:
            a.config_dir = DEFAULT_CONFIG_DIR
        return
    if a.project_name is not None and a.config_dir is not None:
        return
    choices = discover_instances(a)
    hint = "请确认 YLReader 已安装，或显式指定 --project-name 和 --config-dir"
    require(choices,"未找到匹配的本机 YLReader 实例；"+hint)
    if len(choices)==1:
        selected = choices[0]
    else:
        print("检测到多个 YLReader 实例，请选择：")
        for i,(project,directory,_,_) in enumerate(choices,1):
            print(f"{i}. {project}（配置目录：{directory or '待确认'}）")
        require(sys.stdin.isatty(),"非交互模式无法选择实例；"+hint)
        selected = None
        for _ in range(3):
            try:
                choice = input("请输入实例编号：").strip()
            except EOFError:
                break
            if choice in [str(i) for i in range(1,len(choices)+1)]:
                selected = choices[int(choice)-1]
                break
            print("编号无效，请重新输入。")
        require(selected is not None,"未选择有效实例；"+hint)
    project,directory,tls_source,image = selected
    if directory is None:
        require(sys.stdin.isatty(),"无法自动定位配置目录，非交互模式拒绝；"+hint)
        directory = Path(setup.ask(f"项目 {project} 的原配置目录绝对路径"))
        require(matching_config(directory,tls_source,image,project),"配置目录与原 App/TLS 身份不匹配；"+hint)
    a.project_name, a.config_dir = project, directory
    print(f"检测到本机 YLReader 实例：项目 {project}，配置目录 {directory}")


def execute(a):
    require(sys.version_info >= (3,9) and re.fullmatch(r"[a-z0-9][a-z0-9_-]*",a.project_name),
            "Python >= 3.9 与合法 Compose 项目名必需")
    directory=a.config_dir
    require(directory.is_absolute() and directory == directory.resolve() and directory.is_dir(),
            "配置目录必须为真实绝对路径")
    # Serialize across upgrade, install-fresh, and mutating maintain operations
    # via the shared project lock, while keeping the config-dir lock.
    pfd=open_project_lock(a.project_name)
    try:
        fd=os.open(directory,os.O_RDONLY|os.O_DIRECTORY|os.O_NOFOLLOW)
        try:
            fcntl.flock(fd,fcntl.LOCK_EX|fcntl.LOCK_NB)
            upgrade_locked(a,directory/".env")
        finally:
            os.close(fd)
    finally:
        os.close(pfd)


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
    old,_,source,files=read_config(ROOT,cfg,allow_legacy_valkey_cache=not a.rollback)
    legacy_valkey="YLREADER_V2_VALKEY_CACHE_IP" not in old
    compat=old.get("YLREADER_V2_COMPAT_MODE","modern")=="compat"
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
        if legacy_valkey:
            new["YLREADER_V2_VALKEY_CACHE_IP"]=derive_valkey_cache_ip(old)
        desired=changed_bytes(raw,new)
    require(all(fixed(new[k],r) for r,k in KEYS.items()),"目标镜像不是受支持的固定摘要")
    require(all(old[KEYS[r]]==new[KEYS[r]] for r in ("pg","valkey")),
            "PG/Valkey 摘要变化；改走 BACKUP-RECOVERY.md Format 2 备份与独立恢复")
    require(all(old[k]==new[k] for k in old if k not in (KEYS["app"],KEYS["worker"])) and
            (set(new)-set(old) <= ({"YLREADER_V2_VALKEY_CACHE_IP"} if legacy_valkey else set())),
            "只允许改变 App/Worker 镜像")
    state,saved_backup,original_raw,target_raw,has_transition=transition_record(cfg,a.project_name,raw,desired,a.rollback)
    if saved_backup is not None:
        backup=saved_backup
    # Check the actual mounted certificate material before any configuration or container change.
    lan_name,_=preflight.exact_origin(new["YLREADER_V2_ORIGIN"])
    preflight.check_tls(Path(new["YLREADER_V2_TLS_DIR"]),(lan_name,"127.0.0.1"),env())
    if "YLREADER_V2_PUBLIC_TLS_DIR" in new:
        public_name,_=preflight.exact_origin(new["YLREADER_V2_PUBLIC_ORIGIN"])
        preflight.check_tls(Path(new["YLREADER_V2_PUBLIC_TLS_DIR"]),(public_name,),env())
    api_version=preflight.check_daemon_api(DOCKER,env(),source=="enabled",compat=compat)
    preflight.check_compose_version(DOCKER,env(),source=="enabled",compat=compat)
    c=compose(ROOT,cfg,a.project_name,files)
    tmp=None
    transition_tmp=None
    try:
        with tempfile.NamedTemporaryFile(prefix=".env.upgrade-",dir=cfg.parent,delete=False) as f:
            tmp=Path(f.name)
            f.write(desired)
        require(private_bytes(tmp)==desired and read_config(ROOT,tmp)[0]==new,"候选配置不一致")
        nc=compose(ROOT,tmp,a.project_name,files)
        model=json.loads(command(nc+["config","--format","json"]))
        preflight.check_healthcheck_render(model,compat=compat)
        expected_nets=({"private","source_egress"} if source=="enabled" else {"private","loopback_edge"}) if compat else ({"private","loopback_edge","source_egress"} if source=="enabled" else {"private","loopback_edge"})
        require(set(model["services"])==set(ROLES) and
                set(model["networks"])==expected_nets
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
                all(set(model["services"][r].get("networks",{}))=={"private"} for r in ("pg","valkey","valkey-cache","migrate")) and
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
        # A validated private state can authorize exactly the two image generations;
        # create a private alternate config to verify the existing service hashes.
        alternate=None
        if saved_backup is not None:
            alternate_raw=target_raw if raw==original_raw else original_raw
            with tempfile.NamedTemporaryFile(prefix=".env.upgrade-",dir=cfg.parent,delete=False) as f:
                transition_tmp=Path(f.name)
                f.write(alternate_raw)
            alternate=read_config(ROOT,transition_tmp,allow_legacy_valkey_cache=True)[0]
            if "YLREADER_V2_VALKEY_CACHE_IP" not in alternate:
                legacy_valkey=True
        # Only a verified single-to-dual journal with the target already on disk
        # can authorize repair of a stopped/missing control container.
        resume_dual = bool(legacy_valkey and saved_backup and raw == target_raw and not a.rollback)
        def observed(final=False):
            active={}
            ps_cmd=c if final else nc
            for service in ("pg","valkey","valkey-cache","worker1","worker2","app"):
                sid=command(ps_cmd+["ps","--all","--quiet",service]).strip()
                if not final and not sid and (
                        (service=="valkey" and resume_dual) or
                        (service=="valkey-cache" and (legacy_valkey or has_transition)) or
                        ((a.rollback or has_transition) and service in ("app","worker1","worker2"))):
                    active[service]=(None,None,{},None)
                    continue
                require(re.fullmatch(r"[a-f0-9]{12,64}",sid),"无法唯一识别项目服务")
                rows=json.loads(command(DOCKER+["container","inspect",sid]))
                require(len(rows)==1,"容器身份不唯一")
                row=rows[0]; labels=row["Config"]["Labels"]
                require(labels.get("com.docker.compose.project")==a.project_name and
                        labels.get("com.docker.compose.service")==service,"容器项目或服务不匹配")
                installed=[Path(p) for p in labels["com.docker.compose.project.config_files"].split(",")]
                parent=installed[0].parent
                allow_legacy = service in ("pg","worker1","worker2") or (
                    legacy_valkey and not final and service in ("app","valkey"))
                require(installed_chain_matches(parent,installed,files,allow_legacy),
                        "现有 Compose 链或内容变化；请使用独立备份恢复流程")
                role=ROLES[service]; ref=row["Config"]["Image"]
                require((ref==new[KEYS[role]]) if final else (ref==old[KEYS[role]] or (a.rollback and ref==new[KEYS[role]]) or
                        (alternate is not None and ref==alternate[KEYS[role]])),
                        "实际容器镜像与配置不一致；拒绝覆盖")
                # Verify actual service config using its own installed chain and appropriate
                # image values, including the mixed old/new state after a failed upgrade.
                effective=cfg if final or ref==old[KEYS[role]] else tmp if ref==new[KEYS[role]] else transition_tmp
                expected=command(compose(parent,effective,a.project_name,files)+["config","--hash",service]).strip()
                require(re.fullmatch(service+r" [a-f0-9]{64}",expected) and
                        expected==service+" "+labels.get("com.docker.compose.config-hash",""),"现有容器配置已漂移")
                if service in ("pg","valkey","valkey-cache"):
                    status = row["State"].get("Status")
                    health = (row["State"].get("Health") or {}).get("Status")
                    recoverable = (not final and resume_dual and service != "pg" and
                                   (status in ("created","exited") or
                                    (status == "running" and health == "starting")))
                    require((status == "running" and health == "healthy") or recoverable,
                            "PG/Valkey 必须运行且健康")
                    if resume_dual and service == "valkey":
                        mounts = [m for m in row.get("Mounts",[]) if m.get("Destination")=="/data"]
                        require(len(mounts)==1 and mounts[0].get("Type")=="volume" and
                                mounts[0].get("Name")==model["volumes"]["cache"]["name"],
                                "原 Valkey 数据卷身份不匹配，拒绝续跑")
                active[service]=(ref,parent,row["State"],row.get("Image"))
            return active
        active=observed()
        def needs_start(service):
            status = active[service][2]
            return status.get("Status")!="running" or (status.get("Health") or {}).get("Status")!="healthy"
        replace_control = legacy_valkey and active["valkey"][1] not in (None, ROOT)
        control_needed = replace_control or needs_start("valkey")
        valkey_cache_needed = needs_start("valkey-cache")
        worker_changed=any(active[w][0]!=new[KEYS["worker"]] or
                           active[w][2].get("Status")!="running" for w in ("worker1","worker2"))
        # Validate exact target references and retain the Engine identity associated
        # with each verified inspect response. Classic IDs are config digests;
        # containerd may report an index/manifest ID. Do not substitute one for
        # another: the running container must report the same verified Engine ID.
        def loaded():
            ready={}
            for r,k in KEYS.items():
                entry=preflight.inspect_image(DOCKER,env(),new[k],api_version)
                if entry is None:
                    continue
                if images is not None:
                    try:
                        preflight.verify_loaded(entry,images[r],r)
                    except (ValueError,TypeError,AttributeError,KeyError):
                        raise SystemExit("REFUSE: loaded image identity invalid: "+r) from None
                else:
                    # Rollback only has the exact private backup's immutable ref,
                    # not an old package's independent config/DiffID manifest.
                    refs=entry.get("RepoDigests")
                    require(entry.get("Os")=="linux" and entry.get("Architecture")=="amd64" and
                            isinstance(refs,list) and (new[k] in refs or
                            (r in ("pg","valkey") and new[k].removeprefix("docker.io/").removeprefix("library/") in refs)),
                            "回退镜像平台或固定摘要不一致")
                identity=entry.get("Id")
                require(isinstance(identity,str) and re.fullmatch(r"sha256:[0-9a-f]{64}",identity),
                        "无法确认目标镜像身份："+r)
                ready[r]=identity
            return ready
        def completed(actual,ready):
            require(set(ready)==set(REPOS),"四固定镜像身份核验失败")
            for service,(ref,parent,status,identity) in actual.items():
                role=ROLES[service]
                require(ref==new[KEYS[role]] and isinstance(identity,str) and identity==ready[role],
                        "运行镜像身份与目标不一致："+service)
                require(status.get("Status")=="running" and
                        (service not in ("pg","valkey","valkey-cache","app") or status.get("Health",{}).get("Status")=="healthy"),
                        "运行服务尚未就绪："+service)
        ready=loaded()
        missing=set(REPOS)-set(ready)
        require(missing <= {r for r in ("app","worker") if a.rollback or old[KEYS[r]]!=new[KEYS[r]]},
                "固定数据镜像或未更换镜像缺失/身份不符；拒绝升级")
        if not a.rollback and raw==desired and active["app"][0]==new[KEYS["app"]] and active["app"][1]==ROOT and not worker_changed and not control_needed and not valkey_cache_needed and all(
                active[s][2]["Status"]=="running" for s in active) and active["app"][2].get("Health",{}).get("Status")=="healthy":
            completed(active,ready)
            if has_transition:
                state.unlink()
                sync_directory(cfg.parent)
            print("当前实例已运行该版本固定镜像，无需重复升级")
            return
        print(f"项目：{a.project_name}\n配置：{cfg}\nApp：{old[KEYS['app']]} → {new[KEYS['app']]}\nWorker：{old[KEYS['worker']]} → {new[KEYS['worker']]}")
        if legacy_valkey:
            print("PG / 6 个具名卷（含原 Valkey cache 卷）/ 密码 / 证书保持不变；单转双将重建控制容器 valkey 并启动 valkey-cache；待拉取："+(", ".join(sorted(missing)) or "无"))
        else:
            print("PG / Valkey / 6 个数据卷 / 密码 / 证书保持不变；待拉取："+(", ".join(sorted(missing)) or "无"))
        setup.confirm("确认回退到备份配置中的旧版 App/Worker 镜像？" if a.rollback else "确认执行轻量原地升级？")
        for r in sorted(missing):
            print("拉取 "+r+"（失败请检查 Docker 代理及网络）",flush=True)
            command(DOCKER+["pull","--platform","linux/amd64",new[KEYS[r]]],stream=True)
        require(set(loaded())==set(REPOS),"四固定镜像身份核验失败")
        try:
            result=command(nc+["run","--rm","--no-deps","-T","migrate","schema-v2","check"])
            require(re.fullmatch(SCHEMA,result),"数据库 schema-v2 check 未通过")
        except SetupError:
            raise SetupError("数据库需迁移或身份不匹配；未切换配置，请先按 BACKUP-RECOVERY.md 备份") from None
        require(private_bytes(cfg)==raw,"配置在确认后已改变；停止")
        if not has_transition:
            if raw!=desired:
                if not a.rollback:
                    backup=cfg.parent/(".env.pre-upgrade-"+datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%dT%H%M%S%fZ")+".bak")
                    backup_env(backup,raw)
                    original_raw,target_raw=raw,desired
                else:
                    original_raw,target_raw=desired,raw
                write_transition(state,a.project_name,backup,original_raw,target_raw,old if a.rollback else new)
                saved_backup=backup
                has_transition=True
            else:
                write_transition(state,a.project_name,None,raw,desired,new,phase="rebuild")
                has_transition=True
        if legacy_valkey:
            print("保留备份："+str(backup)+"。单转双不支持直接回退，请保留原卷并用相同参数续跑。",flush=True)
        elif a.rollback or saved_backup is not None:
            rollback=shlex.join(["python3","-B",str(ROOT/"upgrade.py"),"--rollback",str(backup),
                                  "--project-name",a.project_name,"--config-dir",str(cfg.parent)])
            print("保留备份："+str(backup)+"\n回退："+rollback,flush=True)
        else:
            print("配置未变化；不生成伪旧版回退备份。",flush=True)
        with tmp.open("rb") as f:
            os.fsync(f.fileno())
        os.replace(tmp,cfg)
        sync_directory(cfg.parent)
        if control_needed:
            # Confirmation and image checks may have taken minutes. Recheck the
            # original named volume before letting Compose attach it.
            name = model["volumes"]["cache"]["name"]
            volumes = json.loads(command(DOCKER+["volume","inspect",name]))
            require(len(volumes)==1 and volumes[0].get("Name")==name and
                    volumes[0]["Labels"].get("com.docker.compose.project")==a.project_name and
                    volumes[0]["Labels"].get("com.docker.compose.volume")=="cache",
                    "原控制面卷缺失或身份变化，拒绝自动创建")
            action = "--force-recreate" if replace_control else "--no-recreate"
            command(c+["up","-d","--no-deps",action,"--no-build","--pull","never","--wait","--wait-timeout","90","valkey"])
        if valkey_cache_needed:
            command(c+["up","-d","--no-deps","--no-recreate","--no-build","--pull","never","--wait","--wait-timeout","90","valkey-cache"])
        if worker_changed:
            command(c+["up","-d","--no-deps","--force-recreate","--no-build","--pull","never","worker1","worker2"])
        command(c+["up","-d","--no-deps","--force-recreate","--no-build","--pull","never","--wait","--wait-timeout","90","app"])
        command(["bash",str(ROOT/"maintain.sh"),a.project_name,str(cfg),"status"])
        completed(observed(final=True),loaded())
        if has_transition:
            state.unlink()
            sync_directory(cfg.parent)
        print("回退完成" if a.rollback else "升级完成")
        print("后续维护目录："+str(ROOT))
    finally:
        if tmp is not None:
            tmp.unlink(missing_ok=True)
        if transition_tmp is not None:
            transition_tmp.unlink(missing_ok=True)


def main():
    os.umask(0o077)
    p=setup.SetupParser(description=__doc__,allow_abbrev=False)
    group=p.add_mutually_exclusive_group(required=True)
    group.add_argument("--archive",type=Path)
    group.add_argument("--rollback",type=Path)
    digest=p.add_mutually_exclusive_group()
    digest.add_argument("--sha256")
    digest.add_argument("--checksums",type=Path)
    p.add_argument("--project-name")
    p.add_argument("--config-dir",type=Path)
    a=p.parse_args()
    if bool(a.archive)!=bool(a.sha256 or a.checksums):
        p.error("升级需提供摘要；回退不接受摘要参数")
    try:
        select_target(a)
        execute(a)
        return 0
    except SetupError as exc:
        print("升级/回退停止："+str(exc),file=sys.stderr)
    except (OSError,ValueError,KeyError,TypeError,zipfile.BadZipFile,subprocess.SubprocessError,KeyboardInterrupt,SystemExit):
        print("升级/回退停止：配置、校验、容器或命令失败；请保留原安装及备份，不自动清理。",file=sys.stderr)
    return 1


if __name__=="__main__":
    sys.exit(main())
