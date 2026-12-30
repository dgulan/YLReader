# YLReader v2.0.2 · 阅读一致性、安全会话与灾备可靠性加固版

**YLReader v2.0.2（Latest）** 为 `v2.0.x` 系列的纯 V2 稳定性维护版本，完整闭环 `v2.0.1` 全仓独立只读审计确认的 **12 项缺陷与契约偏差（AUD-01 至 AUD-12）**，保持数据库 Schema、PostgreSQL 16.16、Valkey 8.1.13、Format 2 加密备份格式及现代/兼容 Compose 编排链 100% 兼容，支持从 `v2.0.0` / `v2.0.1` 零参数原地升级与受控回退。

## 本版核心修复与改进

- **阅读器状态机与离线缓存一致性（AUD-01 / AUD-02 / AUD-03 / AUD-04）**
  - 目录复核失败或复核后仍与正文身份不匹配时，彻底阻断进度采集、本机检查点与远端进度上报，防止错误章节身份落库。
  - 在 `openChapter` 全部异步边界补齐请求代际与取消态校验，消除快速切章或刷新取消时旧请求回写正文与加载状态的问题。
  - 目录复核成功后在同一 Dexie 事务内原子持久化更新后的目录快照（`db.books`）与正文（`db.chapters`），附带 `source_version` 单调保护，修复书源版本升级后断网重开提示未缓存的问题。
  - 启动流程明确区分替换规则版本三态（`confirmed` / `offline_cached` / `unknown`），联网时替换规则接口超时不再复用旧版本读写缓存，彻底杜绝旧规则桶缓存污染。
- **本地书导入两阶段持久化对账与集成回归修复（AUD-05 / AUD-09 / AUD-10 / AUD-11）**
  - 本地书正文落盘前先持久化延迟对账任务（`cleanup_local_book` + `reconcile: true`），成功提交时在同一数据库事务内原子关闭；若发生提交结果不明、探查失败或进程重启，Worker 恢复后先核对 `books` 表——已落库则保留文件，确认未落库才自动清理孤儿目录，零 Schema 变更保障 Format 2 备份清单一致性。
  - 修复 `TestImportPreviewSavepointErrors`（补齐 advisory lock `Exec` 校验）、`TestR2BE05SwitchBookmarks`（统一碰撞拒绝不丢备注策略与架构文档）及 `TestOverrideUpsertTenantAndIdempotentDelete`（补齐真实活跃目录夹具），并隔离 `-race` 下的精确分配次数断言。
- **受保护请求双头强校验（AUD-07 · 选项 B）**
  - 除 `POST /api/v1/auth/login` 与 `GET /api/v1/auth/me` 外，全部受保护请求（含有效 Cookie 的 `POST /api/v1/auth/logout`）强制同时精确匹配 `X-YLReader-Account` 与 `X-YLReader-Session` 单值头，缺失、重复或不匹配统一返回 `409 session_account_changed`；同账号旧标签页无法注销新登录会话，Cookie 缺失/失效时注销仍返回 `204` 并清理 Cookie。
  - 同步更新前端 `BrowserSessionV2` 严格 UUID 回执校验、`docs/openapi-v2-candidate.yaml`（新增 `expectedSession` 及响应头必填）与前后端契约生成物。
- **发布复验、群晖脚本校验与文档清理（AUD-06 / AUD-08 / AUD-12）**
  - `scripts/release/package-install.py` 新增 `verify-release` 子命令（及 `test-install.py --release`），支持直接基于正式双亲合并发布标签提交完成完整资产复验。
  - `deploy/synology/init-synology.sh` 升级为严格十进制 `0–255` RFC1918 IPv4 与 `1–65535` 无前导零端口校验，消除非法段值与 Bash 八进制算术误判。
  - 清理 `INSTALL.md` 主正文中的历史 RC 操作路径与旧状态字样，归档历史兼容性说明至独立附录。

## 固定运行镜像摘要（linux/amd64）

- **App**：`ghcr.io/dgulan/ylreader@sha256:34c92ffbd2ba57484407bb040e04a6bdf57df1ed745c33735a82623cf99eec02`（同时提供 `:v2.0.2` / `:latest` 标签）
- **Worker**：`ghcr.io/dgulan/ylreader-worker@sha256:02cd6a3ae7a54d3c5028bed47880a5d70c0577598940290e8dcc116c3cd8110f`（同时提供 `:v2.0.2` / `:latest` 标签）
- **PostgreSQL 16.16**：`docker.io/library/postgres@sha256:e8a7960781a4aeb21928aa4565124f0e469bd27e0bcc4321d8b9102145312f84`
- **Valkey 8.1.13**：`docker.io/valkey/valkey@sha256:714a930c76d0122f7233ef9a8a86341156e08db5cbeecb3ba8ca745d4e41d7cf`

## 安装与原地升级

- **全新安装（Debian / PVE LXC Debian / 群晖 SSH）**：下载本页五件资产，核对 `sha256sum -c SHA256SUMS` 后运行 `python3 -B ylreader-install.py`。
- **群晖 Container Manager GUI 安装**：按仓库 `deploy/synology/README.md` 准备项目目录并在 Container Manager「项目 → 新增」导入（内置 `:v2.0.2` 镜像，全新建库自动启用改名权限）。
- **从 `v2.0.0` / `v2.0.1` 原地升级至 `v2.0.2`**：保持 PostgreSQL 16.16、Valkey 8.1.13、现代 Compose 链与数据库 Schema 完全不变，核验五件资产后直接运行 `python3 -B ylreader-install.py --upgrade`（支持按提示执行 `upgrade.py --rollback` 受控回退）。
