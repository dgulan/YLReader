#!/usr/bin/env python3
"""从已独立核验的发布资产安全解包，然后委托安装向导。"""
import argparse
import hashlib
import io
import os
from pathlib import Path
import re
import stat
import subprocess
import sys
import zipfile

LIMIT = 2 * 1024 * 1024
FLAT = re.compile(r"[A-Za-z0-9][A-Za-z0-9_.-]*")
ZIP_NAME = re.compile(r"YLReader-[A-Za-z0-9_.-]+-linux-amd64-install\.zip")
SIDECARS = ("ylreader-install.py", "IMAGE-IDENTITIES.json", "RELEASE-NOTES.md")


class Refusal(ValueError):
    pass


class Parser(argparse.ArgumentParser):
    def error(self, message):
        super().error("参数无效，请查看 --help")


def require(ok, reason):
    if not ok:
        raise Refusal(reason)


def read_regular(path, limit=LIMIT):
    with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), "rb") as f:
        st = os.fstat(f.fileno())
        require(stat.S_ISREG(st.st_mode) and st.st_size <= limit, "资产不是普通文件或超过大小上限")
        data = f.read(limit + 1)
        require(len(data) == st.st_size, "资产读取期间发生变化")
        return data


def sha(data):
    return hashlib.sha256(data).hexdigest()


def sums(raw, names):
    result = {}
    for line in raw.decode("ascii").splitlines():
        m = re.fullmatch(r"([0-9a-f]{64})  ([A-Za-z0-9][A-Za-z0-9_.-]*)", line)
        require(m and m[2] not in result, "SHA256SUMS 格式或重复条目错误")
        result[m[2]] = m[1]
    require(set(result) == set(names), "SHA256SUMS 与资产清单不一致")
    return result


def choose_archive(directory, explicit):
    if explicit is not None:
        path = explicit if explicit.is_absolute() else directory / explicit
        require(path.parent.resolve() == directory, "指定 ZIP 必须在资产目录中")
        require(ZIP_NAME.fullmatch(path.name) and path.is_file() and not path.is_symlink(), "指定 ZIP 不符合要求")
        return directory / path.name
    choices = [p for p in directory.iterdir() if ZIP_NAME.fullmatch(p.name) and p.is_file() and not p.is_symlink()]
    require(len(choices) == 1, "需要唯一 ZIP；无文件或多版本混放，请使用 --archive 精确指定")
    return choices[0]


def validated_members(raw, sidecars):
    with zipfile.ZipFile(io.BytesIO(raw)) as z:
        seen = set()
        total = 0
        for info in z.infolist():
            n = info.orig_filename
            require(n == info.filename and FLAT.fullmatch(n) and not n.endswith(".") and
                    n.casefold() not in seen, "ZIP 含不安全路径或重复成员")
            seen.add(n.casefold())
            mode = 0o755 if n in ("install-fresh.sh", "maintain.sh") else 0o644
            require(info.create_system == 3 and info.external_attr >> 16 == (stat.S_IFREG | mode)
                    and not info.flag_bits & 1, "ZIP 含非普通文件、加密成员或异常权限")
            total += info.file_size
            require(total <= LIMIT, "ZIP 解压体积超过 2 MiB")
        require(z.testzip() is None, "ZIP CRC 校验失败")
        data = {i.filename: (z.read(i), stat.S_IMODE(i.external_attr >> 16)) for i in z.infolist()}
    require(len(data) == 21 and {"SHA256SUMS", "setup.py", "upgrade.py", *SIDECARS} <= set(data), "ZIP 成员数量或必要成员不匹配")
    inner = sums(data["SHA256SUMS"][0], set(data)-{"SHA256SUMS"})
    require(all(sha(data[n][0]) == digest for n,digest in inner.items()), "ZIP 内层校验失败")
    require(all(data[n][0] == value for n,value in sidecars.items()), "ZIP 与外部侧件不同版本")
    return data


def install_destination(a, archive):
    if a.install_dir is not None:
        return a.install_dir
    if not a.upgrade:
        return Path("/opt/ylreader-v2-install")
    match = re.fullmatch(r"YLReader-([A-Za-z0-9][A-Za-z0-9._-]*)-linux-amd64-install\.zip", archive.name)
    require(match and ".." not in match[1] and not match[1].endswith("."),
            "ZIP 版本名不安全；请显式指定新的 --install-dir 并核对可信资产")
    return Path("/opt") / ("ylreader-" + match[1] + "-install")


def launch(a, self_path):
    require(self_path == self_path.resolve() and self_path.is_file(), "引导器必须是普通非符号链接文件")
    directory = (a.directory or self_path.parent).absolute()
    require(directory.is_dir() and directory == directory.resolve(), "下载目录必须是真实目录")
    archive = choose_archive(directory, a.archive)
    checksum = directory / "SHA256SUMS"
    outer = sums(read_regular(checksum, 65536), [archive.name, *SIDECARS])
    raw = read_regular(archive)
    sides = {n: read_regular(directory/n) for n in SIDECARS}
    require(sha(raw) == outer[archive.name] and all(sha(v) == outer[n] for n,v in sides.items())
            and read_regular(self_path) == sides["ylreader-install.py"], "外层校验失败：ZIP、引导器或侧件不匹配")
    destination = install_destination(a, archive)
    require(destination.is_absolute() and destination == destination.resolve() and
            not destination.is_symlink() and destination.parent.is_dir() and
            not destination.is_relative_to(directory) and
            not any((p/".git").exists() for p in destination.parents), "安装目录必须为下载目录和 Git 工作树之外的真实绝对路径")
    data = validated_members(raw, sides)
    print("SHA256SUMS 须独立核对官方来源；引导器不能为自身提供信任背书。", flush=True)
    existing = destination.exists()
    if not existing:
        destination.mkdir(mode=0o700)
        for name,(content,mode) in data.items():
            target=destination/name
            with target.open("xb") as stream:
                stream.write(content)
            target.chmod(mode)
    # Reuse only a private, caller-owned extraction. No file is repaired or overwritten;
    # hard-linked files may have a writable alias outside the private directory.
    st = destination.lstat()
    require(stat.S_ISDIR(st.st_mode) and stat.S_IMODE(st.st_mode) == 0o700 and
            st.st_uid == os.geteuid(), "安装目录必须是当前用户所有的 0700 普通目录")
    require(set(p.name for p in destination.iterdir()) == set(data),
            "安装目录已有其他版本；轻量升级请指定全新的 --install-dir（不要覆盖旧安装目录）"
            if a.upgrade else "解包目录成员不完全一致；禁止覆盖或清理")
    for name,(content,mode) in data.items():
        target=destination/name
        st=target.lstat()
        require(stat.S_ISREG(st.st_mode) and stat.S_IMODE(st.st_mode) == mode and
                st.st_uid == os.geteuid() and st.st_nlink == 1 and read_regular(target) == content,
                "安装目录已有其他版本；轻量升级请指定全新的 --install-dir（不要覆盖旧安装目录）"
                if a.upgrade else "解包目录成员内容、权限或类型不一致；禁止覆盖或清理")
    if existing:
        print("检测到同版本已核验解包目录，直接续跑安装向导（不覆写已有文件）。", flush=True)
    cmd=[sys.executable,"-B",str(destination/("upgrade.py" if a.upgrade else "setup.py")),"--archive",str(archive),"--checksums",str(checksum)]
    for flag,value in (("--project-name",a.project_name),("--config-dir",a.config_dir),("--mode",a.mode)):
        if value is not None:
            cmd.extend((flag,str(value)))
    # Wizard owns all installation, confirmations and safe diagnostics.
    return subprocess.run(cmd,cwd=destination).returncode


def main():
    os.umask(0o077)
    p=Parser(description=__doc__,allow_abbrev=False)
    p.add_argument("--from",dest="directory",type=Path)
    p.add_argument("--archive",type=Path)
    p.add_argument("--install-dir",type=Path)
    p.add_argument("--project-name")
    p.add_argument("--config-dir",type=Path)
    choice=p.add_mutually_exclusive_group()
    choice.add_argument("--mode",choices=("quick","dual","advanced"))
    choice.add_argument("--upgrade",action="store_true",help="同代固定摘要原地升级（新安装目录）")
    try:
        return launch(p.parse_args(),Path(__file__).absolute())
    except Refusal as exc:
        print("安装引导拒绝："+str(exc),file=sys.stderr)
    except (OSError,ValueError,KeyError,zipfile.BadZipFile,NotImplementedError,subprocess.SubprocessError,KeyboardInterrupt):
        print("安装引导停止：资产、目录或向导启动失败。请保留已有目录，核对 INSTALL.md；不会自动清理。",file=sys.stderr)
    return 1


if __name__=="__main__":
    sys.exit(main())
