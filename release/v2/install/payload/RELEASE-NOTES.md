# YLReader v2.0.1 · 稳定性与安全修复版发布说明

**YLReader v2.0.1（Latest）** 为 `v2.0.0` GA 的纯 V2 维护升级版本，完成 V1 历史遗留路径彻底清理与全仓独立审计确认的 **14 项缺陷（YLR-01 至 YLR-14）全量修复**，保持数据库 Schema、PostgreSQL 16.16、Valkey 8.1.13、Format 2 加密备份格式及现代 Compose 编排链 100% 兼容。

## 本版核心修复与改进

- **群晖部署与安装向导可靠性（YLR-01 / YLR-02 / YLR-04 / YLR-05）**
  - 修复 `deploy/synology/bootstrap-postgres.sh` 首次建库脚本语法错误（P1 阻断），并在安装测试套件加入 `sh -n`/`bash -n` 与加载回归验证。
  - 新增 `YLREADER_V2_FRESH_USERNAME_ACL=1` 空库首次迁移列级授权机制，群晖 Container Manager GUI 全新部署自动启用修改用户名权限，且重跑迁移不会覆写管理员显式 `REVOKE`。
  - 修复关闭书源出网时现代模式 Compose 版本门槛遗漏 `healthcheck.start_interval`（要求 ≥ `2.20.2`）导致的误判问题。
  - 修正群晖 GUI 升级说明：明确禁止通过「清理」或 `-v` 升级，改为先验证 Format 2 备份再执行原地 `pull → stop → up -d`。
- **阅读器正文缓存、单章覆盖与标题替换（YLR-06 / YLR-07 / YLR-08 / YLR-09 / YLR-11 / YLR-12）**
  - 统一目录与正文接口的有效覆盖身份字段与书源配置版本号（`source_version`、`override_source_version`），修复活跃单章覆盖的离线缓存失配，以及修改书源正文规则后 IndexedDB 仍命中旧正文的问题。
  - 明确区分 `active` 与 `stale` 单章覆盖：失效覆盖在目录中标注并可在覆盖弹窗直接清除，正文自动回退至活跃源。
  - 单章覆盖试抓成功后复用服务端缓存（不再强制二次抓取上游），并修复本地书读取替换规则失败时误返回原文污染客户端缓存的问题。
  - 完整实现章节标题替换规则（`scope=title|all`，服务端 RE2 有界投影 `display_title`），不改写原始章节标题、书签与换源定位键。
- **本地书导入清理、纯 V2 精简与契约文档对齐（YLR-03 / YLR-10 / YLR-13 / YLR-14）**
  - 本地书导入失败后补偿清理任务改用独立 5 秒上下文，避免文件删除 30 秒超时后无法入队导致遗留文件阻塞 Format 2 备份。
  - 彻底移除 V1 历史迁移、V1 服务端模式与 JWT Bearer 认证路径，移除 `docs/openapi-v2-candidate.yaml` 中不支持的 `source_id`/`prefetch` 查询参数，并对齐 `AGENTS.md` 与 `docs/architecture.md`（WorkerPool 租约、Format 2 归档密钥与纯 V2 架构）。

## 固定运行镜像摘要（linux/amd64）

- **App**：`ghcr.io/dgulan/ylreader@sha256:976105f7c57dba68ae6e466f10edd1638f4cf975b8a173ab08780f4e04dbfe7d`（同时提供 `:v2.0.1` / `:latest` 标签）
- **Worker**：`ghcr.io/dgulan/ylreader-worker@sha256:b0d8f40c3ecd4eb9c0e9673abd2a1aeff65c8c1c3d547258d6c703263d602414`（同时提供 `:v2.0.1` / `:latest` 标签）
- **PostgreSQL 16.16**：`docker.io/library/postgres@sha256:e8a7960781a4aeb21928aa4565124f0e469bd27e0bcc4321d8b9102145312f84`
- **Valkey 8.1.13**：`docker.io/valkey/valkey@sha256:714a930c76d0122f7233ef9a8a86341156e08db5cbeecb3ba8ca745d4e41d7cf`

## 安装与原地升级

- **全新安装（Debian / PVE LXC Debian / 群晖 SSH）**：下载本页五件资产，核对 `sha256sum -c SHA256SUMS` 后运行 `python3 -B ylreader-install.py`。
- **群晖 Container Manager GUI 安装**：按仓库 `deploy/synology/README.md` 准备项目目录并在 Container Manager「项目 → 新增」导入（内置 `:v2.0.1` 镜像，全新建库自动启用改名权限）。
- **从 `v2.0.0` 原地升级至 `v2.0.1`**：保持 PostgreSQL 16.16、Valkey 8.1.13、现代 Compose 链与数据库 Schema 完全不变，核验五件资产后直接运行 `python3 -B ylreader-install.py --upgrade`（支持按提示执行 `upgrade.py --rollback` 受控回退）。
