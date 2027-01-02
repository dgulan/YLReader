# YLReader v2.0.11 · 安装向导（Linux/amd64）

支持 **Debian**、**PVE LXC Debian** 与 **群晖 Synology DSM 7.2 / 7.4+**（实测对齐 SA6400 DSM 7.4.1 / Docker 24.0.2 / Compose v2.20.1）三平台部署。App / Worker 使用固定摘要 OCI 镜像，PostgreSQL 16.16 与双 Valkey 8.1.13（`valkey` 专职限流/准入、`valkey-cache` 专职正文 LRU 缓存，复用同一官方镜像）固定不变；同代 `v2.0.x` 支持免参原地升级与受控回退。

> 群晖用户若偏好图形界面部署，也可直接使用仓库 `deploy/synology/` 下的 Container Manager GUI 项目模板（见 `deploy/synology/README.md`）。

## 1. 全新安装：可信单文件引导（SSH 一键向导）

准备 Linux/amd64、Python 3.9+、Bash、OpenSSL、iproute2（`ip`）和可信管理员 Docker 权限（`root` 或自行 `sudo -i`）：
- **现代模式（Debian / PVE LXC Debian 推荐）**：Docker Engine ≥ 28.0（Daemon API ≥ 1.48）、Compose ≥ 2.33.1（关闭出网至少 Engine ≥ 25.0 / API ≥ 1.44、Compose ≥ 2.20.2），自动启用 `gw_priority` 与 `healthcheck.start_interval`。
- **兼容模式（群晖 DSM 7.2/7.4+ 等环境自动启用）**：Daemon API ≥ 1.43（对应 Docker Engine 24.0.x，实测基线为 Docker 24.0.2）、Compose ≥ 2.20.0（兼容 `v2.20.1-6047-g6817716` 等发行版后缀），自动探测 `/usr/local/bin/docker`、`/sbin/ip`（无 `-j` 参数时自动文本解析）与 `/var/packages/ContainerManager/etc/dockerd.json`，使用 `compose.compat.yaml` 保持完整 PG/Valkey 私网与双无网络 Worker 隔离。
- 实际准入门槛以 Daemon API 与 Compose 能力为准：低于 Daemon API 1.43 或 Compose 2.20.0 的旧环境仍会明确拒绝，不自动降级安全边界。

**PVE Debian LXC**：向导允许合格独立主网卡（例如非网桥从属 veth 的 `eth0`），拒绝宿主/网桥侧 veth 与 Docker 网段。

从同一官方发布页将安装 ZIP 与四件侧件（`IMAGE-IDENTITIES.json`、`RELEASE-NOTES.md`、`SHA256SUMS`、`ylreader-install.py`）下载至新目录。请先独立确认外层 `SHA256SUMS` 的官方来源及摘要；引导脚本不能为自身提供信任背书。

```bash
set -e
cd /opt/ylreader-v2-download
sha256sum -c SHA256SUMS
python3 -B ylreader-install.py
```

引导器要求同目录唯一 ZIP，不会自动按版本号选择；混放时使用 `--archive <精确文件名>`，校验清单仍须与该 ZIP 及所有侧件完全匹配。默认解包目录 `/opt/ylreader-v2-install` 支持新建或安全续跑：重新执行 `python3 -B ylreader-install.py` 时，仅复用当前用户所有的 0700 目录，24 项成员（含内层清单）名称、字节、权限完全一致且无链接；空目录、不同版本、额外文件或权限漂移均拒绝，不覆盖、不清理。支持 `--from <资产目录>`、`--install-dir <绝对路径>`、`--project-name`、`--config-dir` 和 `--mode quick|dual|advanced`（全新安装模式）。不依赖 unzip。取消时不会创建私有配置、拉取镜像或启动容器。已有私有配置或同名项目仍拒绝覆盖；续跑仅复用解包目录，不是升级或恢复已有实例。

向导默认选极速局域网：仅一个合格 LAN IPv4 时自动选中；多地址明确编号。端口 18443 空闲时采用，否则明确推荐并让用户确认其他端口；两段不冲突 RFC1918 网段自动计算。默认 LAN-only、App 专用出网开启、生成 LAN 私有 CA 与 IP SAN 证书（需管理员或 GID 10001）；模式 2 双入口安装（dual）同样自动分配 LAN 端口和容器隔离网段，自动生成 LAN CA；仅询问公网 IPv4 HTTPS 地址、转发目标端口（默认 19443）与公网 TLS 选项（默认 generate）。模式 3 高级自定义（advanced）保留端口、已有证书及手工子网配置，仅明确选择自定义网段 y/yes 后才询问子网。默认不再询问书源开关；特殊离线场景在可信解包校验后直接运行 `setup.py` 时显式加 `--source-mode disabled`（三档模式均支持）。六组独立秘密写入私有 0600 `.env`，不回显。最终摘要列出配置、证书、网段和缺失镜像；仅明确输入 y/yes（不区分大小写）才执行，n/no 取消；空回车或无效输入重问，连续三次未确认或 EOF 安全取消；默认值明确标注 `[默认：xxx]`，必填项与公网 IPv4 HTTPS 地址最多温和重问三次。四固定摘要镜像已就绪则离线不拉取，仅经确认拉缺失项，实时显示公开固定镜像下载进度，其余步骤不回显私密输出。安装仍委托既有预检、PG、迁移、最小 ACL、Valkey/双 Worker、App 及状态检查。私有地址不是 ACL；核对防火墙与 Docker 直连策略，不修改路由器或自动信任 CA。

网络慢或镜像拉取超时时，可检查网络或按 Docker 官方说明为 daemon 配置 systemd 代理（`http-proxy.conf`）后重试。若已生成私有配置，保留原配置；确认未创建任何项目资源后，按下方原手工安装入口继续，或选择新的独立 `--config-dir`，不要删除或覆盖已有配置。

如已从可信包安全解包并通过内层校验，可直接运行向导（与引导器同一执行链）：

```bash
cd /opt/ylreader-v2-install
python3 -B setup.py --archive /opt/ylreader-v2-download/YLReader-v2.0.11-linux-amd64-install.zip --checksums /opt/ylreader-v2-download/SHA256SUMS --mode advanced
```

将路径替换为真实下载目录与 ZIP 文件名；支持旧 `--sha256 <可信ZIP摘要>` 或交互粘贴独立核验摘要，禁止使用包内清单自证 ZIP。高级模式保留原配置能力。安装成功后按中文信息卡片独立核对并传输公共 `ca.pem`、在客户端安装并启用信任，然后打开 HTTPS 地址，以 `admin` 登录。初始密码仅在无日志/录屏的可信本机终端查看私有 `.env`（默认 `grep '^YLREADER_SEED_PASSWORD=' /opt/ylreader-v2-config/.env`），不要分享输出。账号改名改密后不得把旧 seed 写回配置。

### 保留原网络与手工安装选择

- LAN：选择真实 RFC1918 IPv4，Origin 必须与端口、IP 或唯一解析到该 IP 的现有 LAN 域名匹配；叶证书含 LAN SAN 与 127.0.0.1 IP SAN；TLS 目录含 `fullchain.pem`/`key.pem`/`ca.pem`（目录 0750、私钥 0640、App UID/GID 10001 最小可读）。
- Dual：仅支持当前既有公网 IPv4 + 外部 HTTPS 端口、独立 TLS 目录及不同 LAN 转发目标端口。双入口及高级 dual 默认 generate；仅显式选择 existing 才要求已有证书目录（`fullchain.pem`、`key.pem`、`ca.pem`），LAN 和公网 existing 均在最终确认前按原证书身份、信任链和权限合同核验；无效或冲突目录提前停止且不创建配置目录。generate 在最终确认后生成独立公网 CA 及 397 天 IP SAN 证书，私钥保存在 `public-private-ca`（0700/0600，不挂载），`public-tls` 仅含 CA/叶证书/叶私钥（0750/0640、GID 10001）。证书需独立核对，客户端手动信任公网 `ca.pem`。仍为固定公网 IPv4 + 端口转发（默认目标 19443），须实际确认隔离转发、匹配公网 IP SAN；不转发 LAN 登录入口、ops 或数据服务。两个 Origin 不共享 Cookie。
- 无固定公网 IPv4（动态地址或无公网入站）时，可在宿主机或路由器自行部署 Tailscale/WireGuard 私有组网，按原 `lan-only` 配置通过受控私网路由访问既有 LAN HTTPS Origin；无需公网端口转发。仍须使用与原 LAN 证书 SAN 匹配的地址并信任 CA、限制组网访问权限，不使用 VPN 地址替代冻结 Origin；软件不自动配置组网。
- 出网：默认 App 专用 NAT，PG/Valkey 无宿主发布、双 Worker 无网络。可在已校验解包后直接运行 `setup.py` 时传 `--source-mode disabled`，不配置 egress 子网。
- 私有 IP 不是来源 ACL。真实核对路由、Docker direct routing、宿主/上游防火墙后才确认边界。
- 若采用手工配置，按 `env.example`、上述模式及现有预检填完整独立私有 0600 `.env`；五个不同 >=24 字符 URL-safe 密码，seed 含大小写与数字，额外独立 32 字节 Base64 header key，禁止日志公开。非对应模式的字段必须删除。证书与密钥不放包内。

在同一原解包目录、独立配置及明确项目下仍可使用原入口（用于经核实尚无任何项目资源的首次安装；不是恢复或重试现有实例）：

```bash
PROJECT=ylreader-v2
CONFIG=/opt/ylreader-v2-config/.env
INSTALL_DIR=/opt/ylreader-v2-install
ZIP=/opt/ylreader-v2-download/YLReader-v2.0.11-linux-amd64-install.zip
SHA='替换为独立核验的64位ZIP摘要'
python3 preflight.py --project-name "$PROJECT" --env-file "$CONFIG" --archive "$ZIP" --sha256 "$SHA" --check-loaded
YLREADER_INSTALL_SHA256="$SHA" bash install-fresh.sh "$PROJECT" "$CONFIG" "$ZIP"
bash maintain.sh "$PROJECT" "$CONFIG" status
```

## 2. 统一维护入口（同一项目、私有配置和有序 Compose 链）

始终从当前实例对应的固定安装目录操作（全新安装默认为 `/opt/ylreader-v2-install`，原地升级后为对应版本目录，例如 `/opt/ylreader-v2.0.11-install`），不临时拼 overlay，不更换配置路径或项目名：

```bash
INSTALL_DIR=/opt/ylreader-v2.0.11-install   # 若为全新安装未升级过，则为 /opt/ylreader-v2-install
PROJECT=ylreader-v2
CONFIG=/opt/ylreader-v2-config/.env
cd "$INSTALL_DIR"
bash maintain.sh "$PROJECT" "$CONFIG" status
bash maintain.sh "$PROJECT" "$CONFIG" diagnose
# App-only 操作，需要时选用一条：
bash maintain.sh "$PROJECT" "$CONFIG" stop-app
bash maintain.sh "$PROJECT" "$CONFIG" start-app
bash maintain.sh "$PROJECT" "$CONFIG" recreate-app
```

只读状态自检 `diagnose` 复用 `status` 前置门禁，显示已验证的 Compose 链、服务健康、重启次数、OOM/退出状态以及当前项目受管卷名称；不打印配置秘密或业务日志，不修改服务或卷。

此入口验证安装时 Compose 链与 App 配置哈希，不重复迁移、不拉取/构建、不重建 PG、Valkey、Worker，不能用来改变网络模式或升级旧版。整栈启停命令如下：

```bash
# 先停写并排空在途任务；需要时选择一条
bash maintain.sh "$PROJECT" "$CONFIG" stop
bash maintain.sh "$PROJECT" "$CONFIG" start
```

`stop` 停止 App、双 Worker、Valkey、PG，保留容器与六个具名卷；`start` 按依赖顺序启动已有容器，PG/Valkey/App 各等待健康，失败非零退出，不重新运行 `migrate`/`permissions`，不自动重试或重建。

## 3. 轻量同代原地升级与受控回退

同代 `v2.0.x` 补丁升级（例如 `v2.0.1 → v2.0.11`、`v2.0.6 → v2.0.11`、`v2.0.10 → v2.0.11`）保持 PostgreSQL 16.16、Valkey 8.1.13、Compose 链与数据库 Schema 完全兼容，支持免参原地升级与受控回退（从旧版单 Valkey 升级至 `v2.0.11` 时自动补充 `YLREADER_V2_VALKEY_CACHE_IP` 并拉起 `valkey-cache` 容器）。升级前请先完成并验证配对 Format 2 数据备份（见 [BACKUP-RECOVERY.md](BACKUP-RECOVERY.md)）。若未来 PG/Valkey 摘要、Compose 网络合同或 Schema 发生变化，请改走下方第 4 节的独立备份恢复路径。

从官方新版本下载五件资产至独立目录，独立核验 `SHA256SUMS` 后执行：

```bash
cd /tmp/ylreader-v2.0.11
sha256sum -c SHA256SUMS && python3 -B ylreader-install.py --upgrade
```

将下载目录换成实际路径。升级默认创建由可信 ZIP 版本名生成的新安装目录（本版为 `/opt/ylreader-v2.0.11-install`），只读探测本机 App 容器的项目、固定镜像以及 TLS 绑定，精确核对原 0600 配置。唯一匹配时直接采用，多实例按编号选择；外置 TLS 无法定位原配置时询问真实绝对路径，不猜测、不覆盖，无匹配即拒绝。自动化或特殊目录仍可显式传入 `--install-dir`、`--project-name`、`--config-dir`；同时指定项目名及配置目录会跳过自动探测，仍执行全部原安全校验。不要覆盖旧安装目录，不与安装、维护或其他 Compose 操作并发。

确认前不拉镜像、不更改容器或正式配置。确认后仅拉缺失的变更镜像，先做只读 `schema-v2 check`（不迁移），逐字节备份原 `.env` 到同目录 0600 文件，原子切换 App/Worker 镜像配置。重建 App 和需要更新的 Worker。单 Valkey 转双实例时还会重建控制容器 `valkey`，重新挂载原 `cache` 卷，并启动无持久化的 `valkey-cache`。保留 PG 容器与六个具名卷，不修改密码、密钥、证书、网络及端口。控制面和阅读服务会短暂中断。

单转双中断时保留新旧安装目录、原卷、配置备份和 `.upgrade-state.json`。先排除 Docker、端口和磁盘故障，再用同一安装包和原参数续跑。若 App 已缺失，请显式指定原 `--project-name` 与 `--config-dir`。仅在升级记录和原卷身份核验通过后恢复控制容器。原卷缺失、身份漂移或服务持续不健康时停止，按第 4 节核验备份恢复方案。单转双不支持用 `--rollback` 回退到单实例。

升级完成后使用新安装目录的 `maintain.sh` 执行 `diagnose` 自检。仅在双实例之间升级且工具明确输出回退命令时，保留原安装目录及备份，按工具给出的命令回退。例如

```bash
python3 -B /opt/ylreader-v2.0.11-install/upgrade.py \
  --rollback /opt/ylreader-v2-config/.env.pre-upgrade-实际时间.bak \
  --project-name ylreader-v2 --config-dir /opt/ylreader-v2-config
```

回退只恢复固定 App/Worker 镜像与原配置，不进行数据库降级或恢复历史业务数据。若配置、镜像或 Compose 合同不相容则拒绝；不要盲目删除卷或覆盖配置，保留原安装目录及备份文件。

## 4. 跨代迁移、备份与恢复（Format 2）

对于不满足同代轻量原地升级条件的旧实例（或跨宿主迁移/灾备演练），采用保留旧项目的配对 Format 2 备份与独立空目标恢复路径：

**备份/迁出前四步核对（速查，详见 [BACKUP-RECOVERY.md](BACKUP-RECOVERY.md)）**：

- 从原版本匹配的安装目录运行 `diagnose`（或 `status` 并独立核对卷身份），核对项目、Compose 链、服务与受管卷。
- 停止新写入，排空在途任务，停用所有使用同一数据库和书库的 App。
- 按 `BACKUP-RECOVERY.md` 生成同切面配对备份，安全保管 32 字节归档密钥与书源 keyring，完成认证读回与容量核验。
- 保留原项目、配置与卷不动，目标隔离恢复与业务验通后才切换。

1. 从旧版安装目录确认实际固定镜像、项目名、全部有序 Compose 文件、卷和数据库实例身份、配置与证书；停止新写入，排空在途工作，并停止使用该数据库与书库卷的所有 App。
2. **使用旧版匹配的维护/备份入口**，按 `BACKUP-RECOVERY.md` 中的 `/backup v2-id`、`v2-library-seal`、`v2-create`、`v2-inspect` 生成加密 Format 2 应用归档和同切面的独立书库副本/清单，保管 32 字节归档密钥与书源 keyring。默认 4 GiB 明文/分段暂存预算，不是完整书库容量。未经认证读回或容量不足，停在旧版并恢复原服务。
3. 按该文档的恢复步骤建立新项目、新配置、新网络、新目标 PG/Valkey/Worker 与独立书库，迁移目标但**不要启动 App 或执行 seed 初始化**。新配置可使用本包 `compose-chain.sh` 的持久模式选择；不能直接运行会启动 App 的 `install-fresh.sh` 作为恢复入口。从版本匹配的维护环境执行 `/backup v2-restore`，以明确目标 DB UUID、独立书库身份和 Valkey `run_id` 完成恢复；恢复环境的最小权限、密钥挂载、容量和依赖必须先核定。保持目标不对公网开放。
4. 独立核验数据、对象摘要、用户名/密码、书架、进度、书签、合法搜索以及 HTTPS 就绪，确认目标非 `restore_pending` 后才能切换入口。保持原项目/配置/卷及独立备份不动。若恢复、账号、数据或网络异常，保持目标隔离、继续原服务；回执不明不自动重试，不直接切换旧卷。新写入后旧切面不能视为无损回退。

生产 `/backup` 公开入口仅支持 Format 2；历史 Format 1 不直接兼容，请使用与旧归档匹配的旧版工具。

## 5. 卸载：默认保留全部数据

先完成项目身份核对与备份、停写排空。仅在确定要移除该实例的容器和项目网络、并保留卷与私有配置时，运行：

```bash
cd "$INSTALL_DIR"
bash maintain.sh "$PROJECT" "$CONFIG" status
bash maintain.sh "$PROJECT" "$CONFIG" uninstall --confirm-uninstall
```

必须显式传入 `--confirm-uninstall`，保留 `pg`/`cache`/`storage`/`cover_cache`/`ipc1`/`ipc2` 六具名卷。**不加 `--volumes`、不执行 prune、不删除私有配置、证书、备份或原始卷**。卸载不同于日常停止；重建保留数据须事先验证恢复/维护计划，不能用会拒绝现有卷的 `install-fresh.sh` 强行重新初始化。如果确实要永久清除数据，须另行逐卷确认和备份，本包没有自动删除入口。

## 附录：历史版本演进与兼容性说明

- `v2.0.0` 起已兼容与 `v2.0.0-rc.8` 及之后相同的现代 Compose 链（含 65s `stop_grace_period`）、PostgreSQL 16.16、Valkey 8.1.13 与数据库 Schema；`v2.0.0-rc.8–rc.15` 实例可按第 3 节执行同代原地升级。
- `v2.0.0-rc.7` 及更早版本因 Compose 合同不同，不得原地轻量升级，须按第 4 节执行配对备份与独立空目标恢复。
- `v2.0.1` 完成了 V1 历史残留彻底清理与全仓独立审计确认的 14 项缺陷修复，并同步修复群晖 GUI 初始化脚本与兼容模式探测边界。
