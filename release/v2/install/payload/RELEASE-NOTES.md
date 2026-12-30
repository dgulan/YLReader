# YLReader v2.0.5 · 单→双 Valkey 原地升级修复与 v2.0.4 全量加固版

**YLReader v2.0.5（Latest）** 为 `v2.0.4` 的紧急升级器补丁版本，包含 `v2.0.4` 的全部 17 项深度审计修复（双 Valkey 8 物理隔离、Legado 生态对齐、章节身份核对、EPUB 目录解析加固等），并专门修复了从 `v2.0.0`–`v2.0.3` 单 Valkey 实例执行 `ylreader-install.py --upgrade` 原地升级至双 Valkey 时的前置变量插值报错。

## 本版新增修复（相对 `v2.0.4`）

- **修复单 Valkey → 双 Valkey 原地升级报错（`upgrade.py`）**：
  - 修复 `observed(final=False)` 在替换 `.env` 之前误用旧 `.env`（尚未写入 `YLREADER_V2_VALKEY_CACHE_IP`）调用新版 `compose.yaml` 执行 `docker compose ps`，导致 Docker Compose 报缺少必填变量并中止的问题；现统一在切换前使用含候选配置的 `nc`，切换后使用正式 `c`。
  - 加固单→双 Valkey 升级中断后的续跑逻辑，保留历史单 Valkey 识别状态并避免重复重建已就绪的 `valkey` / `valkey-cache`。
  - 在 `scripts/release/test-upgrade.py` 中补充缺变量强拒绝校验与中断续跑回归测试。

## 包含的 `v2.0.4` 核心能力与修复摘要

- **双 Valkey 8 物理隔离与资源/安全加固**：`valkey`（`16mb / noeviction / AOF`）与 `valkey-cache`（`64mb / allkeys-lru / 无持久化`）拆分，App 启动自动清理旧 Valkey 正文缓存键；动态派生备份/恢复 `statement_timeout`；XPath/JSONPath/TXT/替换规则内存与超时边界；`/readyz` 并发合并与 1s 缓存；登录限速按 `(entrance, ip, account)` 隔离。
- **Legado 书源兼容、目录刷新韧性与沙箱排队隔离**：对齐 Legado `concurrentRate` 语义；目录跳过空白标题占位与同 URL 保留末条；目录刷新回退归一化标题匹配且单条失效不阻断整本更新；JS 沙箱排队超时（`503`）不计入书源故障率。
- **章节身份写保护与阅读/EPUB 体验修复**：新增 `409 chapter_identity_mismatch` 与行锁内章节身份核对；修复离线滚动保草稿身份、重定位刷新上下章索引、首章抓取失败仍可从目录切章、比例换源 500、Dexie Proxy `DataCloneError`、删旧源后书签误改、`$1章` 吞字、书架最近更新排序、禁用书源简介抓取，以及 EPUB 首项无锚点切分与父子同文件去重。

## 固定运行镜像摘要（linux/amd64）

- **App**：`ghcr.io/dgulan/ylreader@sha256:c952112aa0a0e808a2ad9e3f878a0a8724e85a2300c698cc87edc67a901a4bbc`（同时提供 `:v2.0.5` / `:latest` 标签）
- **Worker**：`ghcr.io/dgulan/ylreader-worker@sha256:0c7e9820091d4b14ae2cb589001cc8b33efa2e34cdc5b3b72c8362b90fa9b83a`（同时提供 `:v2.0.5` / `:latest` 标签）
- **PostgreSQL 16.16**：`docker.io/library/postgres@sha256:e8a7960781a4aeb21928aa4565124f0e469bd27e0bcc4321d8b9102145312f84`
- **Valkey 8.1.13**：`docker.io/valkey/valkey@sha256:714a930c76d0122f7233ef9a8a86341156e08db5cbeecb3ba8ca745d4e41d7cf`

## 安装与原地升级

- **全新安装（Debian / PVE LXC Debian / 群晖 SSH）**：下载本页五件资产，核对 `sha256sum -c SHA256SUMS` 后运行 `python3 -B ylreader-install.py`。
- **群晖 Container Manager GUI 安装**：按仓库 `deploy/synology/README.md` 准备项目目录并在 Container Manager「项目 → 新增」导入（内置 `:v2.0.5` 镜像与双 Valkey 编排，全新建库自动启用改名权限）。
- **从 `v2.0.0` / `v2.0.1` / `v2.0.2` / `v2.0.3` / `v2.0.4` 原地升级至 `v2.0.5`**：保持 PostgreSQL 16.16、Valkey 8.1.13 镜像与数据库 Schema 完全不变，核验五件资产后直接运行 `python3 -B ylreader-install.py --upgrade`（从旧版单 Valkey 升级时自动写入 `YLREADER_V2_VALKEY_CACHE_IP` 并启动独立 `valkey-cache` 容器，保留全部数据卷、账号与证书）。
