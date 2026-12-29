# YLReader

YLReader V2 是自托管的私人书房，支持本地 EPUB/TXT、受控在线书源搜索、多账号隔离、书架、阅读进度、书签和移动端阅读。服务由 Go App、Vue 3/TypeScript/PWA、PostgreSQL、Valkey 和两个无网络 Worker 组成。

## v2.0.0-rc.15 · 全仓深度审计整改、封面提速零闪屏与移动端交互精修

[下载 RC.15 安装资产](https://github.com/dgulan/YLReader/releases/tag/v2.0.0-rc.15)：`YLReader-v2.0.0-rc.15-linux-amd64-install.zip`、`IMAGE-IDENTITIES.json`、`RELEASE-NOTES.md`、`ylreader-install.py`、`SHA256SUMS`。非 latest Pre-release，NOT_GA_READY。App/Worker 冻结 OCI 直接晋升，PG 16.16 和 Valkey 8.1.13 固定，latest = v1.1.4，历史 RC.1–RC.14 不变。

### 全新安装 · 中文极速向导

Linux/amd64，默认 App 书源出网需 Docker Engine ≥ 28.0（API ≥ 1.48）及 Compose ≥ 2.33.1；关闭出网至少 Engine ≥ 25.0（API ≥ 1.44）、Compose v2+，均须实际满足原渲染门禁。Python 3、Bash、OpenSSL、iproute2 与可信管理员 Docker 权限（root 或自行 sudo -i）。下载五件同版本资产到新目录，先独立核对官方外层 SHA256SUMS 来源与摘要，再执行：

```bash
set -e
cd /opt/ylreader-v2-download
sha256sum -c SHA256SUMS
python3 -B ylreader-install.py
```

默认 LAN HTTPS 和 App 专用出网，自动准备配置、私有 CA、无冲突网段；多地址/端口冲突需明确选择。最终输入 y/yes 开始，仅拉缺失固定镜像，取消不创建配置、不拉镜像或启动服务（保留已解包目录）。免 unzip；极速 LAN-only、双入口和高级自定义三个模式支持现有证书、独立公网 IPv4+端口转发及关闭出网，不自动修改路由器。客户端独立核对并手动信任 ca.pem，使用中文信息卡片的地址、admin 和私有终端初始密码查看命令登录。不要分享密码或关闭证书验证。

**RC.8 / RC.9 / RC.10 / RC.11 / RC.12 / RC.13 / RC.14 → RC.15：支持符合全部既有门禁的同代免参原地升级与回退。** Compose 链、固定 PostgreSQL 16.16、Valkey 8.1.13 与数据库 Schema 保持一致。先完成并验证配对 Format 2 数据归档、独立书库副本，下载本版五件资产并独立核验摘要，再执行 `python3 -B ylreader-install.py --upgrade`；失败或需退回时使用升级工具显示的精确 `upgrade.py --rollback` 命令和原备份配置。回退只恢复 App/Worker 与配置，不回滚业务数据。前序 RC.12↔RC.13 已在真实 Debian LXC（Docker 29.10.2 / Compose v5.8.1 / containerd image store）完成公开五件资产在线原地升级、幂等重跑、受控回退及独立空目标 Format 2 灾备恢复演练；RC.15 自身现场升级待实测；不兼容即拒绝。

**RC.7 / 更早版本 → RC.15：不得原地轻量升级。** RC.8 引入 65s `stop_grace_period`，与 RC.7 及以前不同代 Compose 合同不兼容；请用原版本匹配的备份工具、应用归档、独立书库副本和清单，在独立空目标按 BACKUP-RECOVERY.md 恢复并验证后切换，或全新安装。保留原实例、配置、卷和备份。

同代兼容补丁仅在按 INSTALL.md 完成配对备份、独立核验新版本五件资产后执行：

```bash
python3 -B ylreader-install.py --upgrade
```

无固定公网 IPv4 时可自行使用 Tailscale/WireGuard 私有组网，沿用既有 LAN HTTPS Origin 与匹配的可信 CA；软件不自动配置组网、防火墙或路由器，真实跨网接入未验证。

RC.15：汇总 PR #82–#89，清零全仓 5 段独立只读审计 44/44 项缺陷（12 P1 + 32 P2，0 P0），合入 PR #45 与 RC.13 审计可靠性修复，落地在线封面缓存键去抖零闪屏、搜索封面代理提速及移动端书架/设置/书源精修，并加固 Format 2 恢复表锁、根目录句柄删书及安装/升级/维护跨进程互斥锁。全部 8 个 PR 通过远程 CI 与离线 OCI 校验；物理 iPhone/Mobile Safari 及 PWA 体验、真实公网书源/WAN 长稳与 RC.15 现场升级待实测。不属于 GA 或现场部署保证。详见包内 INSTALL.md、RELEASE-NOTES.md。

## 历史预发行版：v2.0.0-rc.14

[下载 RC.14 安装资产](https://github.com/dgulan/YLReader/releases/tag/v2.0.0-rc.14)。原件不变，包含搜索封面受控代理与移动端书架/搜索/阅读设置体验精修。

## 历史预发行版：v2.0.0-rc.13

[下载 RC.13 安装资产](https://github.com/dgulan/YLReader/releases/tag/v2.0.0-rc.13)。原件不变，包含集中可靠性修复、跨版本阅读设置保护与 PWA 缓存修复。

## 历史预发行版：v2.0.0-rc.12

[下载 RC.12 安装资产](https://github.com/dgulan/YLReader/releases/tag/v2.0.0-rc.12)。原件不变，包含 PWA 与书架体验、书源健康管理。

## 历史预发行版：v2.0.0-rc.11

[下载 RC.11 安装资产](https://github.com/dgulan/YLReader/releases/tag/v2.0.0-rc.11)。原件不变，包含界面交互精修与封面抓取可靠性修复。

## 历史预发行版：v2.0.0-rc.10

[下载 RC.10 安装资产](https://github.com/dgulan/YLReader/releases/tag/v2.0.0-rc.10)。原件不变，包含移动端界面精修与目录完整性修复。

## 历史预发行版：v2.0.0-rc.9

[下载 RC.9 安装资产](https://github.com/dgulan/YLReader/releases/tag/v2.0.0-rc.9)。原件不变，包含四阶段阅读可靠性与搜索优化。

## 历史预发行版：v2.0.0-rc.8

[下载 RC.8 安装资产](https://github.com/dgulan/YLReader/releases/tag/v2.0.0-rc.8)。原五件资产不变；曾完成七批 44/44 项稳定性与数据可靠性整改和两轮仓库精简。

## 历史预发行版：v2.0.0-rc.7

[下载 RC.7 安装资产](https://github.com/dgulan/YLReader/releases/tag/v2.0.0-rc.7)。原五件资产不变，遵循 RC.7 包内说明。

## 历史预发行版：v2.0.0-rc.6

[下载 RC.6 安装资产](https://github.com/dgulan/YLReader/releases/tag/v2.0.0-rc.6)。原五件资产不变；按 RC.6 包内说明安装，未包含 RC.7 的轻量升级入口。

## 历史预发行版：v2.0.0-rc.5

[下载 RC.5 安装资产](https://github.com/dgulan/YLReader/releases/tag/v2.0.0-rc.5)：`YLReader-v2.0.0-rc.5-linux-amd64-install.zip`、`IMAGE-IDENTITIES.json`、`RELEASE-NOTES.md`、`SHA256SUMS`。原四资产不变，没有单文件引导器，按 RC.5 包内 INSTALL.md/原 setup.py 安装。

### 全新安装 · 三步

准备 Linux/amd64、Docker Engine >= 25.0（Daemon API >= 1.44）、支持 gw_priority 与 healthcheck.start_interval 的 Compose、Python 3、Bash、OpenSSL、unzip。在同一可信管理员 Bash 终端执行（root 或先 `sudo -i`），不覆盖已有实例。

1. 将发布页四件资产下载到新的 `/opt/ylreader-v2-download`，独立核对可信外层 SHA256SUMS 的来源和摘要，再校验：

   ```bash
   set -e
   cd /opt/ylreader-v2-download
   sha256sum -c SHA256SUMS
   ```

2. 解包到新目录，运行向导，不手填 .env：

   ```bash
   umask 077
   mkdir /opt/ylreader-v2-install
   unzip YLReader-v2.0.0-rc.5-linux-amd64-install.zip -d /opt/ylreader-v2-install
   cd /opt/ylreader-v2-install
   python3 -B setup.py --archive /opt/ylreader-v2-download/YLReader-v2.0.0-rc.5-linux-amd64-install.zip --checksums /opt/ylreader-v2-download/SHA256SUMS
   ```

   首次联网安装输入 yes 拉取固定镜像；离线且已导入镜像输入 no。缺少 unzip 时先安装发行版官方 unzip，或依包内 INSTALL.md 的 Python 解包替代方案。不要使用包内清单自证 ZIP。

3. 按提示核对并在客户端信任 `ca.pem`，使用输出的 HTTPS 地址登录 admin。初始密码只在无日志的可信本机终端从私有配置读取；不关闭证书校验、不分享密码。

RC.5 收录 LEAN-01A/02 单源精简、PERF-02 探活降频、READER-UX-01/02 八项阅读体验改进及 WORKER-CONTRACT-01 无 Schema 迁移的任务租约回收。独占 DEBIAN3 实测向导新装 12 秒、Chrome 桌面与模拟 375px 业务和八项 UX、账号隔离及 App 停启重建后的进度/书签精确保持均限定通过；五服务空闲 CPU 6.89%→1.30%（相对下降约81.2%，同 VM 有界采样），平均内存136.88 MiB，OOM=0。单真实书源烟测为历史已验结果；本轮真实书源、真实手机/Safari、Worker 现场崩溃/断电未测。真实公网、完整出网安全矩阵、dual 向导新装、冷启动及通用原地升级未验证，`NOT_GA_READY`。已有实例按对应版本备份、独立恢复后切换；不要裸 compose up 或覆盖现有配置。详细维护与恢复见安装包内 INSTALL.md、BACKUP-RECOVERY.md。

## 历史预发行版：v2.0.0-rc.4

[下载 RC.4](https://github.com/dgulan/YLReader/releases/tag/v2.0.0-rc.4)。原公开资产不变，使用 RC.2 固定运行镜像及简化安装向导。

## 历史预发行版：v2.0.0-rc.3

[下载 RC.3](https://github.com/dgulan/YLReader/releases/tag/v2.0.0-rc.3)。原资产不变，遵循其包内 INSTALL.md；RC.3 未包含本次新向导。

## 历史预发行版：v2.0.0-rc.2

[下载 RC.2](https://github.com/dgulan/YLReader/releases/tag/v2.0.0-rc.2)。下载 Linux/amd64 安装 ZIP 及同页镜像身份、发布说明和 SHA256 清单，按该 ZIP 内的 `INSTALL.md` 校验并安装。RC.2 是非 latest 预发行版，**不是 GA**；其原公开安装包默认仅回环 HTTPS，未随开发成果自动更新。

## 开发与维护

- [统一安装工程维护说明](docs/v2/INSTALL-ENGINEERING-MAINTENANCE.md)
- [V2 开发需求与技术契约](docs/v2/requirements.md)
- [已知问题](docs/v2/known-issues.md)
- [维护说明](docs/v2/maintenance.md)
- [V2 OpenAPI 候选契约](docs/openapi-v2-candidate.yaml)
- [安全策略](SECURITY.md) · [MIT License](LICENSE)

历史 V1、旧版 API/DDL 和部署材料仅用于追溯。不要用 V1 latest、旧 JWT 或历史 Compose 安装 V2。固定镜像身份与对应已获准安装 ZIP 为实际安装依据。
