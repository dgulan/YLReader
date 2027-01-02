# YLReader v2.0.11 · 空机全新安装镜像核验修复版

**YLReader v2.0.11（Latest）** 是基于 `v2.0.10` 的安装器补丁发布，修复在尚未预拉取 `postgres` / `valkey` 镜像的全新 Linux 宿主机上执行一键安装向导时因 Docker 熟悉名剥离导致的误拦截问题，并兼容传统 `overlay2` 存储驱动的镜像核验；应用前后端逻辑、PostgreSQL 16.16、Valkey 8.1.13 与数据库 Schema 均保持与 `v2.0.10` 完全一致，支持同代零参数原地升级。

## 本版核心更新（相对 `v2.0.10`）

- **全新空机一键安装镜像核验修复（PR #144）**：
  - 修复 `preflight.py` 在本地尚未拉取 `docker.io/library/postgres@sha256:...` 与 `docker.io/valkey/valkey@sha256:...` 时，未识别 Docker Engine 剥离默认仓库前缀后的缺失报错（`No such image: postgres@sha256:...` / `valkey/valkey@sha256:...`）而误中止全新安装的问题。
  - 在 Docker Engine API ≥ 1.49 的传统 `overlay2`（非 containerd 镜像存储）主机上，若 `docker image inspect --platform linux/amd64` 报存储驱动不支持 `--platform`，自动回退至无 `--platform` 核验并继续严格校对 `Os`/`Architecture`/`DiffIDs`/`RepoDigests`/`config_digest`。
- **文档与交互式 SSH 体验优化（PR #143–#144）**：
  - 将 `README.md` 下载校验段的 `set -euo pipefail` 收敛至子 Shell，避免在交互式 SSH 终端粘贴执行时因向导取消或校验中止意外断开 SSH 连接；同步补充独立版本下载目录、同机并存测试参数与安装后 `diagnose` 自检步骤。

## 固定运行镜像摘要（linux/amd64）

- **App**：`ghcr.io/dgulan/ylreader@sha256:82f7d7226094cf779198632904fb869dc4fa73eeaac61b5ee4554cd494a8db97`（同时提供 `:v2.0.11` / `:latest` 标签）
- **Worker**：`ghcr.io/dgulan/ylreader-worker@sha256:15534386fd4575fbf5261133c61ac6b6708ea9ba027173d122606719001b7d6d`（同时提供 `:v2.0.11` / `:latest` 标签）
- **PostgreSQL 16.16**：`docker.io/library/postgres@sha256:e8a7960781a4aeb21928aa4565124f0e469bd27e0bcc4321d8b9102145312f84`
- **Valkey 8.1.13**：`docker.io/valkey/valkey@sha256:714a930c76d0122f7233ef9a8a86341156e08db5cbeecb3ba8ca745d4e41d7cf`

## 安装与原地升级

- **全新安装（Debian / PVE LXC Debian / 群晖 SSH）**：下载本页五件资产至全新空目录，核对 `sha256sum -c SHA256SUMS` 后运行 `python3 -B ylreader-install.py`。
- **群晖 Container Manager GUI 安装**：按仓库 `deploy/synology/README.md` 准备项目目录并在 Container Manager「项目 → 新增」导入（内置 `v2.0.11` 固定摘要镜像与双 Valkey 编排，全新建库自动启用改名权限）。
- **从 `v2.0.0`–`v2.0.10` 原地升级至 `v2.0.11`**：保持 PostgreSQL 16.16、Valkey 8.1.13 镜像与数据库 Schema 完全不变，核验五件资产后直接运行 `python3 -B ylreader-install.py --upgrade`（保留全部 6 个数据卷、账号与证书；双实例之间升级支持按提示执行 `upgrade.py --rollback` 受控回退）。
