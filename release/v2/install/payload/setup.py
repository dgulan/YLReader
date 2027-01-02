#!/usr/bin/env python3
"""YLReader 安装向导（仅全新实例，不覆盖现有安装）。"""
import argparse
import base64
import ipaddress
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import stat
import subprocess
import sys
import zipfile

sys.dont_write_bytecode = True
import preflight
from install_plan import read_config

ROOT = Path(__file__).resolve().parent
DOCKER = [preflight.find_docker_bin(), "--host", "unix:///var/run/docker.sock"]
SAFE_VALUE = re.compile(r"[A-Za-z0-9_./:@+=\-]+")


class SetupError(ValueError):
    """A refusal containing only a constant, safe message from this module."""


class SetupParser(argparse.ArgumentParser):
    def error(self, message):
        # argparse otherwise echoes untrusted command-line values.
        super().error("参数无效，请查看 --help；--sha256 与 --checksums 二选一")


def external_digest(path, archive, root):
    """Read the exact ZIP digest from trusted, external release checksums."""
    if path.is_symlink() or not path.is_file() or path.resolve().is_relative_to(root.resolve()):
        raise SetupError("请使用解包目录之外的普通 SHA256SUMS 文件（不可为符号链接）")
    with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), "r", encoding="utf-8") as stream:
        if not stat.S_ISREG(os.fstat(stream.fileno()).st_mode):
            raise SetupError("校验清单必须是普通文件")
        lines = stream.read(65537)
    if len(lines) > 65536:
        raise SetupError("外部 SHA256SUMS 超过大小限制")
    matches = []
    for line in lines.splitlines():
        match = re.fullmatch(r"([0-9a-f]{64})  ([^/\\\x00-\x1f\x7f]+)", line)
        if not match or match[2] != match[2].strip() or match[2] in (".", ".."):
            raise SetupError("外部 SHA256SUMS 格式无效")
        if match[2] == archive.name:
            matches.append(match[1])
    if len(matches) != 1:
        raise SetupError("外部 SHA256SUMS 必须包含且仅包含一条当前 ZIP 对应校验记录")
    return matches[0]


def env():
    return {"PATH": "/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin", "HOME": str(Path.home()),
            "LC_ALL": "C.UTF-8", "COMPOSE_DISABLE_ENV_FILE": "1",
            "PYTHONDONTWRITEBYTECODE": "1"}


def ask(label, default=None):
    for _ in range(3):
        try:
            value = input(label + (f" [默认：{default}]" if default is not None else "") + "：").strip()
        except EOFError:
            break
        if value:
            return value
        if default is not None:
            return default
        print("该项为必填，请重新输入（按 Ctrl+C 取消）。")
    raise SetupError("缺少必填输入")


def ask_public_origin():
    for _ in range(3):
        try:
            value = input("公网访问地址（例如 https://1.2.3.4:8510）：").strip()
        except EOFError:
            break
        try:
            host, _ = preflight.exact_origin(value)
            ip = ipaddress.IPv4Address(host)
            if ip.is_global and not ip.is_multicast and not ip.is_reserved:
                return value
        except (SystemExit, ValueError):
            pass
        print("该项为必填，请输入完整公网 IPv4 HTTPS 地址，例如 https://1.2.3.4:8510。")
    raise SetupError("公网访问地址格式无效，请使用类似 https://1.2.3.4:8510 的格式")


def confirm(label):
    for _ in range(3):
        try:
            answer = input(label + " [y/n]：").strip().lower()
        except EOFError:
            break
        if answer in ("y", "yes"):
            return
        if answer in ("n", "no"):
            break
        print("请输入 y 确认，或输入 n 取消。")
    raise SetupError("未确认，安装已取消")


def run_step(label, command, extra_env=None, stream=False):
    print(label, flush=True)
    result = subprocess.run(command, cwd=ROOT, env=env() | (extra_env or {}),
                            stdin=subprocess.DEVNULL, capture_output=not stream)
    # Never echo subprocess output containing private .env or Compose data.
    if result.returncode:
        print(f"✗ {label}失败（退出码 {result.returncode}）；请核对 INSTALL.md，不要覆盖或删除已有配置。", file=sys.stderr)
        if stream:
            print("提示：若因网络超时导致镜像拉取失败，可检查网络或为 Docker 配置 systemd 代理（http-proxy.conf）后重试；重新运行安装引导器可安全续跑已校验目录。", file=sys.stderr)
        raise SetupError("安装步骤失败，请按上方阶段名称定位问题")


def check_new_directory(path, root):
    if path.exists() or path.is_symlink():
        raise SetupError("配置目录已存在，禁止覆盖；请使用 maintain.sh 或另选 --config-dir")
    if (not path.is_absolute() or path != path.resolve() or path.is_relative_to(root) or
            not path.parent.is_dir() or not SAFE_VALUE.fullmatch(str(path)) or
            any((parent / ".git").exists() for parent in path.parents)):
        raise SetupError("请选择包与 Git 工作树之外的全新绝对私有配置目录，父目录必须存在")


def lan_candidates(links, docker_subnets):
    result = []
    for dev in links:
        kind = dev.get("linkinfo", {}).get("info_kind")
        if ("UP" not in dev.get("flags", []) or "LOOPBACK" in dev.get("flags", []) or
                dev.get("link_type") != "ether" or
                kind in {"bridge", "tun", "tap", "macvlan", "ipvlan", "wireguard"}):
            continue
        # A standalone LXC eth0 can be a veth. Keep host/bridge-side veth ports excluded.
        ifname = dev.get("ifname")
        if kind == "veth" and (dev.get("master") or not ifname or ifname.startswith("veth")):
            continue
        for info in dev.get("addr_info", []):
            if info.get("scope") != "global" or info.get("tentative") or info.get("deprecated"):
                continue
            iface = ipaddress.IPv4Interface(f"{info['local']}/{info['prefixlen']}")
            if (preflight.rfc1918(iface.ip) and iface.network.prefixlen <= 30 and
                    iface.ip not in (iface.network.network_address, iface.network.broadcast_address) and
                    not any(iface.ip in n for n in docker_subnets)):
                result.append(str(iface.ip))
    # Repeated addresses must be rejected, not silently deduplicated.
    return [x for x in result if result.count(x) == 1]


def choose_subnet(occupied):
    for pool in ("10.253.0.0/16", "172.30.0.0/16", "192.168.0.0/16"):
        for net in ipaddress.IPv4Network(pool).subnets(new_prefix=24):
            if not any(net.overlaps(n) for n in occupied):
                return net
    raise SetupError("没有可用的无冲突子网，请联系网络管理员")


def checked_net(value, occupied):
    net = ipaddress.IPv4Network(value)
    if (not preflight.rfc1918(net.network_address) or
            not preflight.rfc1918(net.broadcast_address) or net.prefixlen > 29 or
            any(net.overlaps(n) for n in occupied)):
        raise SetupError("子网必须为无冲突的可用 RFC1918 IPv4")
    return net


def password():
    while True:
        value = secrets.token_urlsafe(32)
        if any(c.isupper() for c in value) and any(c.islower() for c in value) and any(c.isdigit() for c in value):
            return value


def make_config(root, lan, port, origin, tls, net, egress, public, compat=False):
    if not preflight.rfc1918(ipaddress.IPv4Address(lan)):
        raise SetupError("局域网地址必须为 RFC1918 IPv4")
    net = checked_net(net, [])
    if net.prefixlen > 28:
        raise SetupError("私网子网需容纳固定 PG/Valkey 地址及迁移服务")
    if egress is not None:
        checked_net(egress, [net])
    name, number = preflight.exact_origin(origin)
    if number != preflight.port_number(port):
        raise SetupError("Origin 端口必须与局域网端口一致")
    if not Path(tls).is_absolute():
        raise SetupError("证书目录必须使用绝对路径")
    values = {key: val for key,val in
              (line.split("=", 1) for line in (root / "env.example").read_text().splitlines()
               if line.startswith("YLREADER_") and "_IMAGE=" in line)}
    values.update(YLREADER_V2_ACCESS_MODE="dual" if public else "lan-only",
                  YLREADER_V2_SOURCE_MODE="enabled" if egress else "disabled",
                  YLREADER_V2_LAN_BIND_IP=lan, YLREADER_V2_LAN_BOUNDARY="confirmed",
                  YLREADER_V2_ORIGIN=origin, YLREADER_V2_HTTPS_PORT=port,
                  YLREADER_V2_TLS_DIR=tls, YLREADER_V2_SUBNET=str(net),
                  YLREADER_V2_PG_IP=str(net.network_address+10),
                  YLREADER_V2_VALKEY_IP=str(net.network_address+11),
                  YLREADER_V2_VALKEY_CACHE_IP=str(net.network_address+12),
                  YLREADER_SEED_USER="admin")
    if egress:
        values["YLREADER_V2_EGRESS_SUBNET"] = egress
    if compat:
        values["YLREADER_V2_COMPAT_MODE"] = "compat"
    if public:
        pub_origin, host_port, pub_tls = public
        pub_name, _ = preflight.exact_origin(pub_origin)
        pub_ip = ipaddress.IPv4Address(pub_name)
        if not pub_ip.is_global or pub_ip.is_multicast or pub_ip.is_reserved:
            raise SetupError("公网 Origin 必须使用全局单播 IPv4")
        if preflight.port_number(host_port) == number or not Path(pub_tls).is_absolute() or Path(tls).resolve() == Path(pub_tls).resolve():
            raise SetupError("公网入口必须使用独立端口和证书目录")
        values.update(YLREADER_V2_PUBLIC_ORIGIN=pub_origin,
                      YLREADER_V2_PUBLIC_HOST_PORT=host_port,
                      YLREADER_V2_PUBLIC_TLS_DIR=pub_tls,
                      YLREADER_V2_PUBLIC_BOUNDARY="confirmed")
    used = set()
    for role in ("PG_BOOTSTRAP", "MIGRATOR", "APP", "VALKEY", "SEED"):
        secret = password()
        while secret in used:
            secret = password()
        used.add(secret)
        values[f"YLREADER_{role}_PASSWORD"] = secret
    key = base64.b64encode(secrets.token_bytes(32)).decode("ascii")
    while key in used:
        key = base64.b64encode(secrets.token_bytes(32)).decode("ascii")
    values["YLREADER_HEADER_KEY"] = key
    if not all(SAFE_VALUE.fullmatch(v) for v in values.values()):
        raise SetupError("配置值不符合现有 .env 安全格式")
    return values


def _fsync_dir(directory):
    flags = os.O_RDONLY | getattr(os, "O_DIRECTORY", 0)
    fd = os.open(directory, flags)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def write_config(path, values):
    target = Path(path)
    parent = target.parent
    payload = "".join(f"{k}={v}\n" for k, v in values.items()).encode("utf-8")
    tmp = parent / f".{target.name}.tmp.{os.getpid()}.{secrets.token_hex(8)}"
    fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600)
    published = False
    try:
        with os.fdopen(fd, "wb") as stream:
            fd = -1
            if stream.write(payload) != len(payload):
                raise OSError("short write while writing configuration")
            stream.flush()
            os.fsync(stream.fileno())
        if os.lstat(tmp).st_size != len(payload):
            raise OSError("configuration file size mismatch before publish")
        # Atomic no-overwrite publish via hardlink, then remove temp alias and sync parent dir.
        os.link(tmp, target)
        published = True
        os.unlink(tmp)
        _fsync_dir(parent)
    finally:
        if fd >= 0:
            os.close(fd)
        if not published:
            try:
                os.unlink(tmp)
            except FileNotFoundError:
                pass


def _generate_ca(ca, tls, ca_cn, leaf_cn, sans, days, label_prefix):
    # The CA private key is never mounted in App, never printed, never trusted automatically.
    ca.mkdir(mode=0o700)
    tls.mkdir(mode=0o750)
    binary = preflight.find_openssl_bin()
    run_step("生成私有"+label_prefix+" CA", [binary, "req", "-x509", "-newkey", "rsa:3072", "-nodes",
        "-days", "3650", "-subj", "/CN="+ca_cn,
        "-addext", "basicConstraints=critical,CA:TRUE",
        "-addext", "keyUsage=critical,keyCertSign,cRLSign",
        "-keyout", str(ca/"ca.key"), "-out", str(tls/"ca.pem")])
    csr = ca/"leaf.csr"
    run_step("生成"+label_prefix+"证书密钥", [binary, "req", "-new", "-newkey", "rsa:2048", "-nodes",
        "-subj", "/CN="+leaf_cn, "-keyout", str(tls/"key.pem"), "-out", str(csr)])
    ext = ca/"leaf.ext"
    ext.write_text("basicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature,keyEncipherment\n"
                   f"extendedKeyUsage=serverAuth\nsubjectAltName={sans}\n")
    run_step("签发"+label_prefix+"证书", [binary, "x509", "-req", "-in", str(csr),
        "-CA", str(tls/"ca.pem"), "-CAkey", str(ca/"ca.key"),
        "-set_serial", "0x"+secrets.token_hex(16), "-days", str(days), "-sha256",
        "-extfile", str(ext), "-out", str(tls/"fullchain.pem")])
    (ca/"ca.key").chmod(0o600)
    os.chown(tls, -1, 10001)
    tls.chmod(0o750)
    for name in ("key.pem", "fullchain.pem", "ca.pem"):
        path = tls/name
        os.chown(path, -1, 10001)
        path.chmod(0o640)



def local_ca(directory, lan):
    _generate_ca(directory/"private-ca", directory/"lan-tls", "YLReader Private LAN CA",
                 "YLReader LAN", f"IP:{lan},IP:127.0.0.1", 825, "局域网")


def public_ca(directory, public_ip):
    _generate_ca(directory/"public-private-ca", directory/"public-tls", "YLReader Private Public-IP CA",
                 "YLReader Public IP", f"IP:{public_ip}", 397, "公网")


def choose_lan(choices):
    if not choices:
        raise SetupError("未检测到合格的活跃 RFC1918 局域网网卡；请检查网卡、IP 与 Docker 网段")
    if len(choices)==1:
        return choices[0]
    for i, address in enumerate(choices,1):
        print(f"  {i}. {address}")
    n = ask("请选择局域网 IPv4 编号")
    if not n.isascii() or not n.isdecimal() or not 1 <= int(n) <= len(choices):
        raise SetupError("请选择有效的局域网 IPv4 编号")
    return choices[int(n)-1]


def quick_port(lan):
    if preflight.check_port_available(lan,18443):
        return "18443"
    alternative=next((p for p in range(18444,18500) if preflight.check_port_available(lan,p)),None)
    if alternative is None:
        raise SetupError("18443–18499 均不可用；请改用高级模式选择端口")
    print(f"18443 已占用，推荐 {alternative}；请输入端口确认，不自动改端口。")
    port=ask(f"请输入推荐端口 {alternative} 或其他空闲端口")
    if not preflight.check_port_available(lan,preflight.port_number(port)):
        raise SetupError("选定端口不可用，请检查监听端口")
    return port


def doctor(label, fn, guidance):
    try:
        result=fn()
    except (SystemExit,SetupError,OSError,ValueError,KeyError,TypeError,subprocess.SubprocessError):
        print("✗ "+label,file=sys.stderr)
        raise SetupError(guidance) from None
    print("✓ "+label)
    return result


def occupied_networks(links,routes,nets):
    docker_subnets=[ipaddress.IPv4Network(i["Subnet"],strict=False) for n in nets
                    for i in n.get("IPAM",{}).get("Config") or []
                    if i.get("Subnet") and ":" not in i["Subnet"]]
    occupied=docker_subnets+[ipaddress.IPv4Network(x["dst"],strict=False) for x in routes
                              if x.get("dst") not in (None,"default","0.0.0.0/0")]
    occupied += [ipaddress.IPv4Interface(f"{i['local']}/{i['prefixlen']}").network
                 for d in links for i in d.get("addr_info",[]) if i.get("local") and ":" not in i["local"]]
    return docker_subnets,occupied


def main():
    os.umask(0o077)
    parser = SetupParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("--archive", required=True, type=Path)
    digest = parser.add_mutually_exclusive_group()
    digest.add_argument("--sha256", help="独立核验的 ZIP SHA256")
    digest.add_argument("--checksums", type=Path, help="包外可信 SHA256SUMS")
    parser.add_argument("--project-name", default="ylreader-v2")
    parser.add_argument("--config-dir", type=Path, default=Path("/opt/ylreader-v2-config"))
    parser.add_argument("--mode", choices=("quick","dual","advanced"))
    parser.add_argument("--source-mode", choices=("enabled","disabled"), default="enabled")
    a = parser.parse_args()
    print("YLReader 全新安装 · 装前只读环境体检")
    if sys.version_info < (3,9):
        raise SetupError("需要 Python 3.9 或更新版本")
    print(f"✓ Python {sys.version_info.major}.{sys.version_info.minor}.{sys.version_info.micro}")
    archive = a.archive.resolve(strict=True)
    if a.checksums is not None:
        sha256 = external_digest(a.checksums, archive, ROOT)
    elif a.sha256 is not None:
        sha256 = a.sha256
    else:
        sha256 = ask("请粘贴独立核验的官方 ZIP SHA256")
    doctor("安装包及可信 SHA256 校验",lambda: preflight.verify_archive(ROOT,archive,sha256),
           "安装包校验失败，请重新核对官方外层 SHA256SUMS 和完整资产")
    doctor("新配置目录可用",lambda: check_new_directory(a.config_dir,ROOT),
           "配置目录已存在或路径不安全；请使用 maintain.sh 或另选 --config-dir")
    if not re.fullmatch(r"[a-z0-9][a-z0-9_-]*",a.project_name):
        raise SetupError("项目名称无效")
    doctor("新 Docker 项目无冲突",lambda: run_step("核对新项目资源归属",["/bin/bash","-c",
        'set -euo pipefail; source ./compose-chain.sh; project=$1; fresh_project_guard',
        "setup-guard",a.project_name]),
        "同名项目已存在或 Docker 不可用；请使用 maintain.sh 或另选 --project-name 与 --config-dir")
    if not a.mode:
        print("1. 极速局域网安装（推荐 · 仅局域网访问）\n"
              "2. 双入口安装（局域网 + 固定公网 IP 端口转发，自动配置网段与证书）\n"
              "3. 高级自定义安装（自定义端口、容器网段或已有证书）")
        choice=ask("选择模式","1")
        if choice not in ("1","2","3"):
            raise SetupError("请选择 1、2 或 3")
        a.mode={"1":"quick","2":"dual","3":"advanced"}[choice]
    quick=a.mode!="advanced"
    if quick:
        access="dual" if a.mode=="dual" else "lan-only"
    else:
        access=ask("访问模式（lan-only / dual）","lan-only")
        if access not in ("lan-only","dual"):
            raise SetupError("访问模式无效")
    source=a.source_mode
    enabled=source=="enabled"
    compat=False
    try:
        api_version=preflight.check_daemon_api(DOCKER,env(),enabled)
        preflight.check_compose_version(DOCKER,env(),enabled)
        print("✓ Docker Engine API "+("≥ 1.48" if enabled else "≥ 1.44"))
        print("✓ Docker Compose "+("≥ 2.33.1" if enabled else "≥ 2.20.2"))
    except (SystemExit,OSError,ValueError,TypeError,subprocess.SubprocessError):
        compat=True
        api_version=doctor("Docker Engine API ≥ 1.43（兼容模式：适配群晖 DSM 7.x / Docker 24.0.x，实测基线 24.0.2）",
               lambda: preflight.check_daemon_api(DOCKER,env(),enabled,compat=True),
               "Docker Engine 版本过低；兼容模式至少需要 Daemon API 1.43（Docker 24.0.x，实测基线 24.0.2），现代模式需 API 1.48（Docker 28.0+）")
        doctor("Docker Compose ≥ 2.20.0（兼容模式）",
               lambda: preflight.check_compose_version(DOCKER,env(),enabled,compat=True),
               "Compose 版本不合格；兼容模式需 Compose >= 2.20.0，现代模式开启出网需 >= 2.33.1，关闭需 >= 2.20.2")
    doctor("Docker 直连路由安全检查",preflight.direct_routing_guard,
           "无法确认 Docker 直连路由安全，请检查 daemon 配置与防火墙")
    links,routes,nets=doctor("宿主机与 Docker 网络盘点",lambda: preflight.host_inputs(DOCKER,env()),
                            "无法读取本机网络，请检查 Docker 权限与 iproute2")
    docker_subnets,occupied=occupied_networks(links,routes,nets)
    lan=choose_lan(lan_candidates(links,docker_subnets))
    print("✓ 合格局域网 IPv4")
    port=quick_port(lan) if quick else ask("局域网 HTTPS 端口","18443")
    preflight.port_number(port)
    if not quick and not preflight.check_port_available(lan,int(port)):
        raise SetupError("局域网端口不可用")
    origin="https://"+lan+(":"+port if port!="443" else "")
    custom=False
    if not quick:
        choice=ask("自定义容器内部隔离网段（y/n）","n").lower()
        if choice not in ("y","yes","n","no"):
            raise SetupError("请选择 y 或 n")
        custom=choice in ("y","yes")
    def select_subnet(label,blocked):
        try:
            default=str(choose_subnet(blocked))
        except SetupError:
            if not custom:
                raise
            default=None
        return checked_net(ask(label,default) if custom else default,blocked)
    net=select_subnet("私网子网",occupied)
    if net.prefixlen>28:
        raise SetupError("私网子网过小，无法分配固定服务地址")
    egress=None
    if enabled:
        egress=str(select_subnet("App 专用出网子网",occupied+[net]))
    cert="generate" if quick else ask("局域网 TLS（generate 自动生成 / existing 已有证书）","generate")
    if cert=="generate":
        if os.geteuid()!=0 and 10001 not in os.getgroups() and os.getegid()!=10001:
            raise SetupError("生成证书需管理员或 GID 10001 权限；请改用高级模式提供已有证书")
        tls=str(a.config_dir/"lan-tls")
    elif cert=="existing":
        tls=ask("已有局域网 TLS 绝对目录（需含 fullchain.pem、key.pem、ca.pem）")
        origin=ask("已有局域网 HTTPS Origin",origin)
        lan_name,lan_port=preflight.exact_origin(origin)
        if lan_port!=int(port):
            raise SetupError("Origin 端口必须与局域网端口一致")
        if lan_name!=lan:
            if not preflight.canonical_lan_name(lan_name):
                raise SetupError("局域网 Origin 必须使用选定 IPv4 或规范的完整域名")
            doctor("局域网域名解析核验",lambda: preflight.resolve_lan(lan_name,lan),
                   "局域网域名必须仅解析至选定局域网 IPv4")
        doctor("已有局域网 TLS 目录及证书核验",
               lambda: preflight.check_tls(Path(tls),(lan_name,"127.0.0.1"),env()),
               "已有局域网 TLS 目录无效或缺少可信证书文件（需含 fullchain.pem、key.pem、ca.pem 且权限为 GID 10001 可读）")
    else:
        raise SetupError("证书选项无效")
    public=None
    pub_cert=None
    if access=="dual":
        pub_origin=ask_public_origin()
        pub_port=ask("公网转发的局域网目标端口","19443")
        pub_ip,_=preflight.exact_origin(pub_origin)
        pub_number=preflight.port_number(pub_port)
        if pub_number==int(port) or not preflight.check_bind_port_available(lan,pub_number):
            raise SetupError("公网转发目标端口与局域网端口冲突或不可用")
        pub_cert=ask("公网 TLS（generate 自动生成 397 天私有证书 / existing 已有证书）","generate")
        if pub_cert=="generate":
            if os.geteuid()!=0 and 10001 not in os.getgroups() and os.getegid()!=10001:
                raise SetupError("生成证书需管理员或 GID 10001 权限；请提供已有证书")
            pub_tls=str(a.config_dir/"public-tls")
        elif pub_cert=="existing":
            pub_tls=ask("已有公网 TLS 绝对目录（需含 fullchain.pem、key.pem、ca.pem）")
            pub_path=Path(pub_tls).resolve()
            if any(pub_path.is_relative_to(other) or other.is_relative_to(pub_path)
                   for other in (Path(tls).resolve(),a.config_dir)):
                raise SetupError("已有公网 TLS 目录不得与局域网 TLS 或新配置目录重叠")
            doctor("已有公网 TLS 目录及证书核验",
                   lambda: preflight.check_tls(Path(pub_tls),(pub_ip,),env()),
                   "已有公网 TLS 目录无效或缺少可信证书文件（需含 fullchain.pem、key.pem、ca.pem 且权限为 GID 10001 可读）")
        else:
            raise SetupError("证书选项无效")
        public=(pub_origin,pub_port,pub_tls)
    values=make_config(ROOT,lan,port,origin,tls,str(net),egress,public,compat=compat)
    images=json.loads((ROOT/"IMAGE-IDENTITIES.json").read_text())["images"]
    ready=doctor("按固定摘要核对本机 linux/amd64 镜像",
                 lambda: preflight.inspect_loaded_roles(DOCKER,env(),images,api_version),
                 "无法核对镜像，请检查 Docker 权限和固定镜像身份")
    missing=[role for role in ("app","worker","pg","valkey") if role not in ready]
    print(f"本地已就绪 {len(ready)}/4，缺失 {len(missing)}/4")
    plan="全部已就绪（离线不拉取）" if not missing else f"将通过官方 Docker 按固定摘要拉取缺失的 {len(missing)}/4 个镜像"
    print("\n安装摘要")
    mode_label={"quick":"极速局域网","dual":"双入口安装","advanced":"高级自定义"}[a.mode]
    print(f"模式：{mode_label}；项目：{a.project_name}")
    print(f"局域网访问：{origin}；配置目录：{a.config_dir}；证书目录：{tls}")
    if enabled:
        print(f"容器内部网段：{net} / {egress}（容器自动隔离网段，已避开宿主机局域网，无需手动配置）")
    else:
        print(f"容器内部网段：{net}（仅容器内部隔离网段，已按 --source-mode disabled 关闭外部书源）")
    if public:
        print(f"公网入口：{public[0]}；转发目标端口：{public[1]}；独立证书目录：{public[2]}")
        print("请确认独立公网证书和精确转发边界；不会修改路由器或防火墙。")
    print("镜像："+plan)
    print("安全确认：私有 IP 绑定不是 ACL；请核对 LAN 路由、Docker 直连路由与防火墙，并在客户端独立核对、手动信任 ca.pem。")
    confirm("确认执行上述配置并开始安装？")
    for role in missing:
        run_step("拉取固定镜像 "+role,DOCKER+["pull","--platform","linux/amd64",images[role]["ref"]],stream=True)
    # Preserve the existing no-overwrite gate after potentially slow pulls.
    check_new_directory(a.config_dir,ROOT)
    a.config_dir.mkdir(mode=0o700)
    cfg=a.config_dir/".env"
    try:
        if cert=="generate":
            local_ca(a.config_dir,lan)
        if pub_cert=="generate":
            public_ca(a.config_dir,pub_ip)
        write_config(cfg,values)
    except BaseException:
        # Only remove the brand-new directory created in this run when .env was
        # never published (e.g. ENOSPC/EFBIG), allowing clean same-argument retry
        # without ever touching pre-existing or published configurations (B-NEW-37).
        if not cfg.exists() and not cfg.is_symlink():
            shutil.rmtree(a.config_dir,ignore_errors=True)
        raise
    read_config(ROOT,cfg)
    args=[sys.executable,"-B",str(ROOT/"preflight.py"),"--env-file",str(cfg),
          "--archive",str(archive),"--sha256",sha256,"--project-name",a.project_name]
    run_step("核验生成的配置（不启动服务）",args)
    run_step("核验四只固定镜像",args+["--check-loaded"])
    run_step("执行正式全新安装链",["/bin/bash",str(ROOT/"install-fresh.sh"),a.project_name,str(cfg),str(archive)],
             {"YLREADER_INSTALL_SHA256":sha256})
    run_step("核验服务状态",["/bin/bash",str(ROOT/"maintain.sh"),a.project_name,str(cfg),"status"])
    print(f"\n安装完成：{origin}\n初始管理员：admin")
    print(f"密码仅在本机私有终端查看：grep '^YLREADER_SEED_PASSWORD=' {cfg}（0600；不要复制到日志或聊天）")
    print(f"CA 公共证书：{Path(tls)/'ca.pem'}")
    if public:
        print(f"公网访问：{public[0]}；公网 CA 公共证书：{Path(public[2])/'ca.pem'}")
    print("手机首次访问：1. 安全传输 ca.pem 并核对指纹；2. 按系统要求安装并开启信任；3. 打开访问地址登录。")
    print(f"维护：bash {ROOT/'maintain.sh'} {a.project_name} {cfg} status|diagnose|stop|start|recreate-app（任选其一）")
    print("保留配置与安装包；升级、备份和恢复请参阅 INSTALL.md。")


def cli():
    try:
        main()
        return 0
    except SetupError as exc:
        print("安装停止："+str(exc),file=sys.stderr)
    except SystemExit as exc:
        if isinstance(exc.code,int) or exc.code is None:
            return exc.code or 0
        print("安装停止：包、配置或网络校验未通过；请核对 INSTALL.md。",file=sys.stderr)
    except (EOFError,KeyboardInterrupt,OSError,ValueError,KeyError,zipfile.BadZipFile,subprocess.SubprocessError):
        print("安装停止：输入、权限或本地环境不符合要求；请核对 INSTALL.md。",file=sys.stderr)
    print("不会自动清理或重试；如已生成配置，请保留并按文档排查。",file=sys.stderr)
    return 1


if __name__=="__main__":
    sys.exit(cli())
