# YLReader v2.0.0-rc.5 · 安装向导（Linux/amd64）

**非 latest Pre-release，真实 LAN 向导新装限定通过，不是 GA。** 采用已验收新 App/Worker 镜像，固定 PG 16.16 与 Valkey 8.1.13，保留 RC.3/RC.4 网络与数据安全契约，不是覆盖升级包。RC.2–RC.4 原资产不变。

## 1. 全新安装：三步

准备 Linux/amd64、Docker Engine >= 25.0（Daemon API >= 1.44）、支持 gw_priority 与 healthcheck.start_interval 的 Docker Compose v2、Python 3、Bash、OpenSSL、unzip；可信管理员终端有 Docker 管理权限。先核对主机资源、LAN 路由、防火墙和隔离边界。不要在现有实例目录运行。

**PVE Debian LXC（本地候选说明，尚未发布或在真实 LXC 上动态验收）**：向导允许独立的容器主网卡（例如内核显示为非网桥从属 veth 的 eth0），仍拒绝宿主机/网桥侧 veth 端口和 Docker 网段。LXC 内需安装符合上方要求的官方 Docker CE Engine >= 25.0 与 Compose v2，并能通过既有 RFC1918、子网、TLS 及 preflight.py 门禁；不改变 PVE 网络或宿主权限。已发布 RC.5 原 ZIP 不包含此候选修复，不直接覆盖现有安装。

**1. 校验并解包。** 把 RC.5 ZIP 与三个配套文件放入新目录 `/opt/ylreader-v2-download`（下例固定路径）。先从可信渠道独立确认外层 SHA256SUMS 的来源与摘要。进入管理员 Bash 终端（root，普通用户先执行 `sudo -i`），在同一终端完成以下步骤，不使用已有实例目录：

```bash
set -e
cd /opt/ylreader-v2-download
sha256sum -c SHA256SUMS
umask 077
mkdir /opt/ylreader-v2-install
unzip YLReader-v2.0.0-rc.5-linux-amd64-install.zip -d /opt/ylreader-v2-install
cd /opt/ylreader-v2-install
sha256sum -c SHA256SUMS
```

精简 Debian 若未安装 unzip，可使用官方软件仓库安装 unzip；离线环境可在步骤 1 的外层摘要校验、新空目录创建之后，用 Python 替代 unzip（按原包文件模式解包），再执行内层校验。不要解包不可信文件：

```bash
cd /opt/ylreader-v2-download
python3 - <<'PYZIP'
from pathlib import Path
import stat, zipfile
root = Path("/opt/ylreader-v2-install")
assert root.is_dir() and not root.is_symlink() and not list(root.iterdir())
with zipfile.ZipFile("YLReader-v2.0.0-rc.5-linux-amd64-install.zip") as z:
    assert len(z.infolist()) == 19 and len(set(z.namelist())) == 19 and z.testzip() is None
    for item in z.infolist():
        assert Path(item.filename).name == item.filename and stat.S_ISREG(item.external_attr >> 16)
        with (root / item.filename).open("xb") as f:
            f.write(z.read(item))
        (root / item.filename).chmod(stat.S_IMODE(item.external_attr >> 16))
PYZIP
cd /opt/ylreader-v2-install
sha256sum -c SHA256SUMS
```

**2. 运行向导。** 无需手填 .env 或跨终端传变量。外层可信 SHA256SUMS 必须在解包目录之外：

```bash
python3 -B setup.py --archive /opt/ylreader-v2-download/YLReader-v2.0.0-rc.5-linux-amd64-install.zip --checksums /opt/ylreader-v2-download/SHA256SUMS
```

也可使用 `--sha256 <可信ZIP摘要>` 代替 `--checksums`；不提供两者时，需交互粘贴独立核验的摘要。不得使用包内 SHA256SUMS 给 ZIP 自证。

默认推荐 LAN-only、外部书源出网开启；用户可明确选择已支持的 dual 或 disabled。向导只推荐实际合格的私有 LAN IPv4 与不冲突网段；多网卡需明确选择，不监听全网。私网至少 /28，PG/Valkey 固定使用网段内 .10/.11 偏移，保持已验地址分配惯例。默认端口 18443 可修改。六组随机秘密直接写入私有 0600 .env，不回显、不复用原配置。选择现有证书，或经明确确认生成仅供 LAN 使用的私有 CA 与 IP SAN 叶证书（需要管理员或可设置 GID 10001 的权限）。独立 CA 私钥不挂载 App；客户端自行核对并信任 ca.pem，不跳过验证。

首次联网安装明确输入 yes，离线且已预载四个固定镜像时输入 no；不提供默认选项，只有明确 yes 才由 Docker 拉取四个固定 digest。向导委托原预检、固定镜像检查和首装脚本：PG → migrate → schema-v2 check / UUID → 最小 username ACL → Valkey/Worker → App，最后调用维护状态检查。不自动改主机信任、路由器、防火墙或 Docker 配置，不把裸 compose up 当成首装。遇失败保留配置和资源，不自动删卷、重试或初始化现有实例。

**3. 登录与确认。** 成功时向导输出 HTTPS Origin、首次用户名 admin 和私有配置路径（seed 密码仅从 .env 中在可信终端读取）。使用客户端信任的证书验证 readyz、登录、导入合法书源并主动搜索。只在无录屏、无日志的可信本机管理员终端读取初始密码（默认路径 `grep '^YLREADER_SEED_PASSWORD=' /opt/ylreader-v2-config/.env`）；不要分享输出。账号改名改密后不要将旧 seed 写回配置。独占环境已完成实际 LAN 向导新装，不代表生产部署或 GA 资格。

### 保留原网络与手工安装选择

- LAN：选择真实 RFC1918 IPv4，Origin 必须与端口、IP 或唯一解析到该 IP 的现有 LAN 域名匹配；叶证书含 LAN SAN 与 127.0.0.1 IP SAN；TLS 目录含 fullchain.pem/key.pem/ca.pem（目录0750、私钥0640、App UID/GID 10001 最小可读）。
- Dual：仅支持当前既有公网 IPv4 + 外部 HTTPS 端口、独立 TLS 目录及不同 LAN 转发目标端口。须实际确认隔离转发、匹配公网 IP SAN；不转发 LAN 登录入口、ops 或数据服务。两个 Origin 不共享 Cookie。默认 LAN-only 向导选择不改变底层安装器默认 dual/必须完整配置的合同；真实 WAN 入站未验证。
- 出网：默认 App 专用 NAT，PG/Valkey 无宿主发布、双 Worker 无网络。可显式 disabled，不配置 egress 子网。
- 私有 IP 不是来源 ACL。真实核对路由、Docker direct routing、宿主/上游防火墙后才确认边界。
- 若采用手工配置，按 env.example、上述模式及现有预检填完整独立私有 0600 .env；五个不同 >=24 字符 URL-safe 密码，seed 含大小写与数字，额外独立 32 字节 Base64 header key，禁止日志公开。非对应模式的字段必须删除。证书与密钥不放包内。

在同一原解包目录、独立配置及明确项目下仍可使用原入口（用于经核实尚无任何项目资源的首次安装；不是恢复或重试现有实例）：

```bash
PROJECT=ylreader-v2
CONFIG=/opt/ylreader-v2-config/.env
INSTALL_DIR=/opt/ylreader-v2-install
ZIP=/opt/ylreader-v2-download/YLReader-v2.0.0-rc.5-linux-amd64-install.zip
SHA='替换为独立核验的64位ZIP摘要'
python3 preflight.py --project-name "$PROJECT" --env-file "$CONFIG" --archive "$ZIP" --sha256 "$SHA" --check-loaded
YLREADER_INSTALL_SHA256="$SHA" bash install-fresh.sh "$PROJECT" "$CONFIG" "$ZIP"
bash maintain.sh "$PROJECT" "$CONFIG" status
```

## 2. 统一维护入口（同一项目、私有配置和有序 Compose 链）

始终从本版本同一固定解包目录操作，不临时拼 overlay，不更换配置路径或项目名。以下为默认路径；自定义安装使用实际值：

```bash
INSTALL_DIR=/opt/ylreader-v2-install
PROJECT=ylreader-v2
CONFIG=/opt/ylreader-v2-config/.env
cd "$INSTALL_DIR"
bash maintain.sh "$PROJECT" "$CONFIG" status
# App-only 操作，需要时选用一条：
bash maintain.sh "$PROJECT" "$CONFIG" stop-app
bash maintain.sh "$PROJECT" "$CONFIG" start-app
bash maintain.sh "$PROJECT" "$CONFIG" recreate-app
```

**候选只读状态自检**（仅供包含新 maintain.sh 且校验匹配的对应安装包使用；公开 RC.5 原包仍使用 status）：

```bash
bash maintain.sh "$PROJECT" "$CONFIG" diagnose
```

自检复用 status 前置门禁，显示已验证的 Compose 链、服务健康、重启次数、OOM/退出状态以及当前项目受管卷名称；不打印配置秘密或业务日志，不修改服务或卷。

此入口验证安装时 Compose 链与 App 配置哈希，只维护 App，不重复迁移、不拉取/构建、不重建 PG、Valkey、Worker。不能用来改变网络模式或升级旧版；如需停止整个本实例，先确认项目和数据、停写并排空任务，使用同一 `compose-chain.sh`（见下方卸载的括号子 shell）执行 `c stop`。日常 App 启停使用上面的维护入口。

## 3. 已有实例的升级、备份和恢复

**RC.5 更新 App 与 Worker，未取得任意旧版通用原地升级资格。** 不要在已安装的实例直接覆盖本 ZIP、配置或镜像引用。公开 RC.2、私有 fix、旧 F6/COVER 现场的实际配置链与 RC.5 安装包可能不同，不能拿 `install-fresh.sh` 直接覆盖。没有经 RC.5 验收的一键原地升级；既有实例采用保留旧项目的配对备份及独立恢复路径：

**备份/迁出前四步核对（速查，详见下列步骤及 BACKUP-RECOVERY.md）**：

- 从原版本匹配的安装目录运行 diagnose（支持该命令时，否则使用 status 并独立核对卷身份），核对项目、Compose 链、服务与受管卷。
- 停止新写入，排空在途任务，停用所有使用同一数据库和书库的 App。
- 按 BACKUP-RECOVERY.md 生成同切面配对备份，安全保管 32 字节归档密钥与书源 keyring，完成认证读回与容量核验。
- 保留原项目、配置与卷不动，目标隔离恢复与业务验通后才切换；不是无条件一键升级。

1. 从旧版安装目录确认实际固定镜像、项目名、全部有序 Compose 文件、卷和数据库实例身份、配置与证书；停止新写入，排空在途工作，并停止使用该数据库与书库卷的所有 App。
2. **使用旧版匹配的维护/备份入口**，按 `BACKUP-RECOVERY.md` 中的实际 `/backup v2-id`、`v2-library-seal`、`v2-create`、`v2-inspect` 生成加密 Format 2 应用归档和同切面的独立书库副本/清单，保管32字节归档密钥与书源 keyring。默认4 GiB 明文/分段暂存预算，不是完整书库容量。未经认证读回或容量不足，停在旧版，恢复原服务。
3. 按该文档的恢复步骤建立新项目、新配置、新网络、新目标 PG/Valkey/Worker 与独立书库，迁移目标但**不要启动 App 或执行 seed 初始化**。新配置可使用本包 `compose-chain.sh` 的持久模式选择；不能直接运行会启动 App 的 `install-fresh.sh` 作为恢复入口。从版本匹配的维护环境执行 `/backup v2-restore`，以明确目标 DB UUID、独立书库身份和 Valkey run_id 完成恢复；恢复环境的最小权限、密钥挂载、容量和依赖必须先核定。保持目标不对公网开放。
4. 独立核验数据、对象摘要、用户名/密码、书架、进度、书签、合法搜索以及 HTTPS 就绪，确认目标非 pending 后才能切换入口。保持原项目/配置/卷及独立备份不动。若恢复、账号、数据或网络异常，保持目标隔离、继续原服务；回执不明不自动重试，不直接切换旧卷。新写入后旧切面不能视为无损回退。

这是沿用已经存在的 Format 2 版本化备份/恢复和迁移原则，不是 RC.5 已取得所有旧版/现场原地升级资格；实际旧版切换仍须逐实例独立验证。历史 App-only 工具只针对其明确合格的版本及 Compose 链，不拿来改变安装网络。V1/Format 1 不直接兼容。

## 4. 卸载：默认保留全部数据

先完成项目身份核对与备份、停写排空。仅在确定要移除该实例的容器和项目网络、并保留卷与私有配置时，运行：

```bash
cd "$INSTALL_DIR"
bash maintain.sh "$PROJECT" "$CONFIG" status
(
  set -e
  source ./compose-chain.sh
  chain_init "$PROJECT" "$CONFIG"
  c down
)
```

这是同一配置链上的官方 Compose 卸载，**不加 `--volumes`、不执行 prune、不删除私有配置、证书、备份或原始卷**。卸载不同于日常停止；重建保留数据须事先验证恢复/维护计划，不能用会拒绝现有卷的 `install-fresh.sh` 强行重新初始化。如果确实要永久清除数据，须另行逐卷确认和备份，本包没有自动删除入口。

## 5. 资格边界

RC.5 为非 latest Pre-release；真实 LAN 向导新装12秒，真实 Chrome 桌面及模拟375px 八项 UX、账号隔离、阅读、App 停启重建的精确进度和书签限定通过。新 App 与 Worker 公开摘要等价验证通过，PG/Valkey 固定，既有网络隔离和数据恢复合同保留。稳态探活15s、启动期2s；同 VM 有界空闲采样 CPU 6.89%→1.30%（降约81.2%），平均内存136.88 MiB，OOM=0。真实手机/Safari、本轮真实书源和现场 Worker 崩溃/断电未测。历史 R1 在隔离环境验证 LAN 登录/阅读、账号持久性、App 停启重建；速读谷单源搜索、目录、非缓存正文曾限定通过，不等于全源/完整 G3。真实公网入站、dual 向导新装、冷启动、通用原地升级及完整出网安全矩阵仍未验证。NOT_GA_READY。
