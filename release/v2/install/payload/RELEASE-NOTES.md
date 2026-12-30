# YLReader v2.0.3 · 阅读状态机、导入对账、并发会话与契约闭环加固版

**YLReader v2.0.3（Latest）** 为 `v2.0.x` 系列的纯 V2 稳定性维护版本，完整闭环 `v2.0.2` 全仓独立只读审计确认的全部 **11 项边界问题（NEW-01 至 NEW-11）**，保持数据库 Schema、PostgreSQL 16.16、Valkey 8.1.13、Format 2 加密备份格式及现代/兼容 Compose 编排链 100% 兼容，支持从 `v2.0.0` / `v2.0.1` / `v2.0.2` 零参数原地升级与受控回退。

## 本版核心修复与改进

- **前端阅读器身份校验、Dexie 事务回滚与离线规则隔离（NEW-01 / NEW-02 / NEW-05 / NEW-06 / NEW-07）**
  - 严格区分无目录/合成目录与权威目录缺行；目录复核（`requireRow: true`）缺行或混合离线场景下正文失配一律阻断本机检查点与远端进度上报。
  - 统一 `canSyncProgress()` 远端同步许可判断，修复 `leave()` 独立 PUT 绕过 `needsLiveDirectoryVerify` 的遗漏。
  - 将目录持久化收口至统一的 `persistCachedBook()`（`source_version` 单调保护 + 事务中途取消自动抛错回滚），消除慢启动降级目录与取消请求残留写入。
  - `offline_cached` 仅允许读取既有离线缓存、禁止写入实时正文；网络恢复（`online()`）重新确认替换规则后同步持久化 `rulesVersion` 至 `db.books`。
- **后端导入对账竞争、并发注销幂等、耗尽任务自愈与书签批处理（NEW-03 / NEW-04 / NEW-08 / NEW-09）**
  - 本地书导入事务改用 `CompleteUnusedReconcileJob`（严格要求 `status='queued' AND attempts=0` 且 `RowsAffected()==1`），若对账 Worker 已提前介入或认领，立即回滚事务避免生成缺章书籍。
  - `POST /api/v1/auth/logout` 改用幂等 `RevokeSelf`，同一有效会话并发注销均返回 `204` 且不误清共享 Cookie，同时保持 `lockActor` / `Revoke` 对其他接口的严格 `401` 校验。
  - 本地书清理重试新增有界指数退避（封顶 15 分钟），并在 `WorkerPool.reapOnce` 中自动通过 `RolloverExhaustedCleanups` 将 `attempts>=32767` 的耗尽任务原子滚动为新的 `reconcile=true` 可认领任务（保留旧审计记录，完成后自动解除 Format 2 备份阻塞）。
  - 换源书签重定位在事务内复用章节统计、批量预取原源章节并使用单条 `unnest` 批量 `INSERT`，消除书籍行锁内的 N+1 查询与逐条写入，同时完整保留碰撞拒绝与整体回滚语义。
- **OpenAPI `409` 全量契约覆盖与安装准入口径对齐（NEW-10 / NEW-11）**
  - 在 `docs/openapi-v2-candidate.yaml` 中新增可复用 `SessionAccountChanged` 响应，补齐全部 24 个缺失 `409` 声明的受保护操作（48/48 全覆盖），同步重新生成前后端契约并在 `ci-v2.sh api` 中加入强制校验。
  - 统一 `INSTALL.md`、`preflight.py` 与 `setup.py` 的兼容模式口径：实际以 Daemon API ≥ 1.43 / Compose ≥ 2.20.0 能力为准入，Docker 24.0.2（群晖 SA6400 DSM 7.4.1）为已实测基线。

## 固定运行镜像摘要（linux/amd64）

- **App**：`ghcr.io/dgulan/ylreader@sha256:1a66cca2e68e00de80ea1fe3225fc666a933c536f0604dc344eb9252bec96eff`（同时提供 `:v2.0.3` / `:latest` 标签）
- **Worker**：`ghcr.io/dgulan/ylreader-worker@sha256:a088170efedfcaaf4a4e12d5eee06f4c97b039c418d8d8081afde3595056fca7`（同时提供 `:v2.0.3` / `:latest` 标签）
- **PostgreSQL 16.16**：`docker.io/library/postgres@sha256:e8a7960781a4aeb21928aa4565124f0e469bd27e0bcc4321d8b9102145312f84`
- **Valkey 8.1.13**：`docker.io/valkey/valkey@sha256:714a930c76d0122f7233ef9a8a86341156e08db5cbeecb3ba8ca745d4e41d7cf`

## 安装与原地升级

- **全新安装（Debian / PVE LXC Debian / 群晖 SSH）**：下载本页五件资产，核对 `sha256sum -c SHA256SUMS` 后运行 `python3 -B ylreader-install.py`。
- **群晖 Container Manager GUI 安装**：按仓库 `deploy/synology/README.md` 准备项目目录并在 Container Manager「项目 → 新增」导入（内置 `:v2.0.3` 镜像，全新建库自动启用改名权限）。
- **从 `v2.0.0` / `v2.0.1` / `v2.0.2` 原地升级至 `v2.0.3`**：保持 PostgreSQL 16.16、Valkey 8.1.13、现代 Compose 链与数据库 Schema 完全不变，核验五件资产后直接运行 `python3 -B ylreader-install.py --upgrade`（支持按提示执行 `upgrade.py --rollback` 受控回退）。
