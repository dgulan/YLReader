#!/usr/bin/env python3
"""Interactive, fresh-only setup wrapper for the exact YLReader installer."""
import argparse
import base64
import ipaddress
import json
import os
from pathlib import Path
import re
import secrets
import stat
import subprocess
import sys
import zipfile

sys.dont_write_bytecode = True
import preflight
from install_plan import read_config

ROOT = Path(__file__).resolve().parent
DOCKER = ["/usr/bin/docker", "--host", "unix:///var/run/docker.sock"]
SAFE_VALUE = re.compile(r"[A-Za-z0-9_./:@+=\-]+")


class SetupError(ValueError):
    """A refusal containing only a constant, safe message from this module."""


class SetupParser(argparse.ArgumentParser):
    def error(self, message):
        # argparse otherwise echoes untrusted command-line values.
        super().error("invalid command-line options; use --help (choose only --sha256 or --checksums)")


def external_digest(path, archive, root):
    """Read the exact ZIP digest from trusted, external release checksums."""
    if path.is_symlink() or not path.is_file() or path.resolve().is_relative_to(root.resolve()):
        raise SetupError("use a regular, non-symlink SHA256SUMS outside the extracted package")
    with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), "r", encoding="utf-8") as stream:
        if not stat.S_ISREG(os.fstat(stream.fileno()).st_mode):
            raise SetupError("checksums must be a regular file")
        lines = stream.read(65537)
    if len(lines) > 65536:
        raise SetupError("external SHA256SUMS is too large")
    matches = []
    for line in lines.splitlines():
        match = re.fullmatch(r"([0-9a-f]{64})  ([^/\\\x00-\x1f\x7f]+)", line)
        if not match or match[2] != match[2].strip() or match[2] in (".", ".."):
            raise SetupError("invalid external SHA256SUMS line format")
        if match[2] == archive.name:
            matches.append(match[1])
    if len(matches) != 1:
        raise SetupError("external SHA256SUMS must contain exactly one matching ZIP filename")
    return matches[0]


def env():
    return {"PATH": "/usr/bin:/bin", "HOME": str(Path.home()),
            "LC_ALL": "C.UTF-8", "COMPOSE_DISABLE_ENV_FILE": "1",
            "PYTHONDONTWRITEBYTECODE": "1"}


def ask(label, default=None):
    value = input(label + (f" [{default}]" if default is not None else "") + ": ").strip()
    if not value and default is not None:
        return default
    if not value:
        raise SetupError("required input missing")
    return value


def confirm(label):
    if input(label + " (type YES): ").strip() != "YES":
        raise SetupError("operator confirmation not supplied")


def run_step(label, command, extra_env=None):
    print(label, flush=True)
    result = subprocess.run(command, cwd=ROOT, env=env() | (extra_env or {}),
                            stdin=subprocess.DEVNULL, capture_output=True)
    # Never echo subprocess output containing private .env or Compose data.
    if result.returncode:
        print(f"{label} failed (exit {result.returncode}); stop and consult INSTALL.md", file=sys.stderr)
        raise ValueError("qualified entry point failed")


def check_new_directory(path, root):
    if path.exists() or path.is_symlink():
        raise SetupError("configuration directory already exists; preserve it and consult INSTALL.md")
    if (not path.is_absolute() or path != path.resolve() or path.is_relative_to(root) or
            not path.parent.is_dir() or not SAFE_VALUE.fullmatch(str(path)) or
            any((parent / ".git").exists() for parent in path.parents)):
        raise SetupError("use a new absolute private config directory outside the package and Git worktrees, with an existing parent")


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
    raise SetupError("no free suggested subnet; ask the network administrator")


def checked_net(value, occupied):
    net = ipaddress.IPv4Network(value)
    if (not preflight.rfc1918(net.network_address) or
            not preflight.rfc1918(net.broadcast_address) or net.prefixlen > 29 or
            any(net.overlaps(n) for n in occupied)):
        raise SetupError("subnet is not disjoint usable RFC1918 IPv4")
    return net


def password():
    while True:
        value = secrets.token_urlsafe(32)
        if any(c.isupper() for c in value) and any(c.islower() for c in value) and any(c.isdigit() for c in value):
            return value


def make_config(root, lan, port, origin, tls, net, egress, public):
    if not preflight.rfc1918(ipaddress.IPv4Address(lan)):
        raise SetupError("LAN address must be RFC1918 IPv4")
    net = checked_net(net, [])
    if net.prefixlen > 28:
        raise SetupError("private subnet must allow reserved PG/Valkey addresses and migration attachments")
    if egress is not None:
        checked_net(egress, [net])
    name, number = preflight.exact_origin(origin)
    if number != preflight.port_number(port):
        raise SetupError("Origin port must match LAN port")
    if not Path(tls).is_absolute():
        raise SetupError("absolute TLS directory required")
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
                  YLREADER_SEED_USER="admin")
    if egress:
        values["YLREADER_V2_EGRESS_SUBNET"] = egress
    if public:
        pub_origin, host_port, pub_tls = public
        pub_name, _ = preflight.exact_origin(pub_origin)
        pub_ip = ipaddress.IPv4Address(pub_name)
        if not pub_ip.is_global or pub_ip.is_multicast or pub_ip.is_reserved:
            raise SetupError("public Origin requires globally scoped unicast IPv4")
        if preflight.port_number(host_port) == number or not Path(pub_tls).is_absolute() or Path(tls).resolve() == Path(pub_tls).resolve():
            raise SetupError("public listener requires a separate port and certificate directory")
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
        raise SetupError("configuration value is not in the existing .env grammar")
    return values


def write_config(path, values):
    with os.fdopen(os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600), "w") as stream:
        stream.write("".join(f"{k}={v}\n" for k,v in values.items()))


def local_ca(directory, lan):
    # The CA private key is never mounted in App, never printed, never trusted automatically.
    ca = directory / "private-ca"
    tls = directory / "lan-tls"
    ca.mkdir(mode=0o700)
    tls.mkdir(mode=0o750)
    binary = "/usr/bin/openssl"
    run_step("Generate private LAN CA", [binary, "req", "-x509", "-newkey", "rsa:3072", "-nodes",
        "-days", "3650", "-subj", "/CN=YLReader Private LAN CA",
        "-addext", "basicConstraints=critical,CA:TRUE",
        "-addext", "keyUsage=critical,keyCertSign,cRLSign",
        "-keyout", str(ca/"ca.key"), "-out", str(tls/"ca.pem")])
    csr = ca/"leaf.csr"
    run_step("Generate LAN certificate key", [binary, "req", "-new", "-newkey", "rsa:2048", "-nodes",
        "-subj", "/CN=YLReader LAN", "-keyout", str(tls/"key.pem"), "-out", str(csr)])
    ext = ca/"leaf.ext"
    ext.write_text("basicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature,keyEncipherment\n"
                   f"extendedKeyUsage=serverAuth\nsubjectAltName=IP:{lan},IP:127.0.0.1\n")
    run_step("Sign LAN certificate", [binary, "x509", "-req", "-in", str(csr),
        "-CA", str(tls/"ca.pem"), "-CAkey", str(ca/"ca.key"),
        "-set_serial", "0x"+secrets.token_hex(16), "-days", "825", "-sha256",
        "-extfile", str(ext), "-out", str(tls/"fullchain.pem")])
    (ca/"ca.key").chmod(0o600)
    os.chown(tls, -1, 10001)
    tls.chmod(0o750)
    for name in ("key.pem", "fullchain.pem", "ca.pem"):
        path = tls/name
        os.chown(path, -1, 10001)
        path.chmod(0o640)


def main():
    os.umask(0o077)
    parser = SetupParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("--archive", required=True, type=Path)
    digest = parser.add_mutually_exclusive_group()
    digest.add_argument("--sha256", help="independently verified ZIP SHA256")
    digest.add_argument("--checksums", type=Path, help="trusted external SHA256SUMS (outside the extracted package)")
    parser.add_argument("--project-name", default="ylreader-v2")
    parser.add_argument("--config-dir", type=Path, default=Path("/opt/ylreader-v2-config"))
    a = parser.parse_args()
    archive = a.archive.resolve(strict=True)
    if a.checksums is not None:
        sha256 = external_digest(a.checksums, archive, ROOT)
    elif a.sha256 is not None:
        sha256 = a.sha256
    else:
        sha256 = ask("Trusted external ZIP SHA256 (paste from verified release materials)")
    preflight.verify_archive(ROOT, archive, sha256)
    check_new_directory(a.config_dir, ROOT)
    if not re.fullmatch(r"[a-z0-9][a-z0-9_-]*", a.project_name):
        raise SetupError("invalid project name")
    # Reuse the exact installer existing-resource gate before creating any config.
    run_step("Check fresh project ownership", ["/bin/bash","-c",
        'set -euo pipefail; source ./compose-chain.sh; project=$1; fresh_project_guard',
        "setup-guard", a.project_name])
    links, routes, nets = preflight.host_inputs(DOCKER, env())
    docker_subnets = [ipaddress.IPv4Network(i["Subnet"], strict=False) for n in nets
                      for i in n.get("IPAM",{}).get("Config") or []
                      if i.get("Subnet") and ":" not in i["Subnet"]]
    choices = lan_candidates(links,docker_subnets)
    if not choices:
        raise SetupError("no qualified LAN IPv4; verify interface and address")
    lan = ask("LAN IPv4 ("+", ".join(choices)+")", choices[0] if len(choices)==1 else None)
    if lan not in choices:
        raise SetupError("select one qualified LAN IPv4")
    port = ask("LAN HTTPS port", "18443")
    preflight.port_number(port)
    origin = "https://"+lan+(":"+port if port!="443" else "")
    access = ask("Access mode (lan-only or dual)", "lan-only")
    source = ask("External book sources (enabled or disabled)", "enabled")
    if access not in ("lan-only","dual") or source not in ("enabled","disabled"):
        raise SetupError("invalid access/source mode")
    occupied = docker_subnets + [ipaddress.IPv4Network(x["dst"],strict=False) for x in routes
                              if x.get("dst") not in (None,"default","0.0.0.0/0")]
    occupied += [ipaddress.IPv4Interface(f"{i['local']}/{i['prefixlen']}").network
                 for d in links for i in d.get("addr_info",[]) if i.get("local")]
    net = checked_net(ask("Private subnet",str(choose_subnet(occupied))),occupied)
    if net.prefixlen > 28:
        raise SetupError("private subnet too small for fixed service addresses")
    egress = str(checked_net(ask("App-only egress subnet",str(choose_subnet(occupied+[net]))),occupied+[net])) if source=="enabled" else None
    cert = ask("LAN TLS (generate private CA or existing certificate directory: generate/existing)", "generate")
    if cert == "generate":
        if os.geteuid()!=0 and 10001 not in os.getgroups() and os.getegid()!=10001:
            raise SetupError("generated TLS requires administrator or GID 10001; use an existing correctly permissioned certificate directory")
        tls = str(a.config_dir/"lan-tls")
        confirm("Generate a private CA; you will independently verify/import its ca.pem on clients, no automatic trust")
    elif cert == "existing":
        tls = ask("Existing absolute LAN TLS directory")
        origin = ask("Existing canonical LAN HTTPS Origin",origin)
    else:
        raise SetupError("invalid TLS choice")
    confirm("I verified LAN routing, Docker direct routing and firewall boundary; private bind alone is not an ACL")
    public = None
    if access == "dual":
        public = (ask("Existing public IPv4 HTTPS Origin"), ask("LAN target port for public forwarding","19443"),
                  ask("Existing independent public TLS directory"))
        confirm("I verified separate public TLS and exact isolated forwarding target; setup does not modify router/firewall")
    values = make_config(ROOT,lan,port,origin,tls,str(net),egress,public)
    pull = ask("Pull four fixed images via official Docker (first online install: yes; offline with preloaded images: no; choose explicitly)")
    if pull not in ("yes","no"):
        raise SetupError("invalid image preparation selection")
    confirm(f"Fresh install {a.project_name} at {origin}; create {a.config_dir} and start new services only after existing preflight")
    a.config_dir.mkdir(mode=0o700)
    if cert == "generate":
        local_ca(a.config_dir,lan)
    cfg = a.config_dir/".env"
    write_config(cfg,values)
    read_config(ROOT,cfg)
    args = [sys.executable,"-B",str(ROOT/"preflight.py"),"--env-file",str(cfg),
            "--archive",str(archive),"--sha256",sha256,"--project-name",a.project_name]
    run_step("Verify generated configuration (no services)",args)
    if pull == "yes":
        images = json.loads((ROOT/"IMAGE-IDENTITIES.json").read_text())["images"]
        for role in ("app","worker","pg","valkey"):
            run_step("Pull fixed "+role, DOCKER+["pull","--platform","linux/amd64",images[role]["ref"]])
    run_step("Check loaded fixed image identities",args+["--check-loaded"])
    run_step("Install using qualified fresh startup chain",
             ["/bin/bash",str(ROOT/"install-fresh.sh"),a.project_name,str(cfg),str(archive)],
             {"YLREADER_INSTALL_SHA256":sha256})
    run_step("Verify installed App configuration and service status",
             ["/bin/bash",str(ROOT/"maintain.sh"),a.project_name,str(cfg),"status"])
    print(f"Ready: {origin}\nInitial login: admin; private seed password is in {cfg} (0600).")
    if cert=="generate":
        print(f"Verify and import the LAN CA certificate {Path(tls)/'ca.pem'} on clients before HTTPS login.")
    print("Read the initial password only in a private local terminal, never in recorded/shared output. Keep configuration and package. See INSTALL.md for maintenance.")


def cli():
    try:
        main()
        return 0
    except SetupError as exc:
        print("REFUSE: " + str(exc), file=sys.stderr)
    except SystemExit as exc:
        if isinstance(exc.code, int) or exc.code is None:
            return exc.code or 0
        # preflight may include an untrusted ZIP member name in its error.
        if exc.code == "REFUSE: archive SHA256 mismatch":
            print(exc.code, file=sys.stderr)
        else:
            print("REFUSE: archive/package or input verification failed", file=sys.stderr)
    except (EOFError, KeyboardInterrupt, OSError, ValueError, KeyError, zipfile.BadZipFile, subprocess.SubprocessError):
        # Do not echo untrusted inputs, credentials or subprocess output.
        pass
    print("Setup stopped; no automatic cleanup or retry. If configuration exists, preserve it and follow INSTALL.md.",file=sys.stderr)
    return 1


if __name__ == "__main__":
    sys.exit(cli())
