# YLReader v2.0.6 · 长期稳定加固版（章节覆盖保护、升级续跑、EPUB/离线可靠性与运维打磨）

**YLReader v2.0.6（Latest）** 基于三轮独立深度审计与回归验收，完整闭环 `v2.0.5` 后确认的全部 19 项可靠性、数据一致性、升级续跑与运维细节修复（PR #114、#116、#117），同时保持 PostgreSQL 16.16、Valkey 8.1.13、冻结数据库 Schema 与同代原地升级完全兼容。

## 本版核心修复（相对 `v2.0.5`）

- **单章覆盖防误删与章节身份一致性**：
  - 目录与正文响应新增 `override_revision`，清除单章覆盖支持通过 `X-YLReader-Override-Revision` 在书籍 `FOR UPDATE` 行锁内核对，目录重排或跨设备变更后返回 `409 chapter_identity_mismatch`，保留无记录幂等 204 与旧客户端兼容。
  - 阅读器进度二次校正触发切章失败时保留新版本与目标位置并清除上一章正文，支持直接从目录切章；跨书源离线缓存拒绝旧 `book.version` 回退，单事务核对目录上下文后再写入正文；Dexie 任务与偏好写入统一递归脱壳（`cacheSnapshot`）；虚拟目录搜索恢复后重挂载自动定位选中行与 Tab 入口。
- **目录重定位、正文清洗与 EPUB/TXT 解析加固**：
  - `textnorm` 与目录重定位识别繁体「兩」并兼容历史目录键（如「第兩百章」正确定位，避免移错章节）；CSS 纯文本提取规则跳过二次 HTML 清洗以保留 `a<b且c>d` 类比较符，并自动刷新受影响正文缓存指纹。
  - EPUB 解析在路径反转义前先剥离查询串与锚点（区分编码后的字面 `%3F`），同文件无锚点别名不再重复输出正文，缺失或坏损主阅读文档写入 `warnings`；替换规则按正文/标题各自 256 条有序前缀与指纹一致截断并支持取消；TXT 编码分章评分纳入有界上限与取消检查。
- **双 Valkey 启动隔离、探针韧性与沙箱 503 契约**：
  - 生产环境严格拒绝纯空白 `VALKEY_URL`；双 Valkey 同时配置时启动前实测两端 `INFO server` `run_id` 与 `standalone` 模式，防止别名配置导致控制面与缓存面混用。
  - `/readyz` 探针在依赖 panic 时释放所有等待者并允许下次重建探测；规则调试接口在沙箱排队超时（`ErrSandboxQueueTimeout`）时透传 HTTP `503 service_unavailable`（保留普通规则错误返回 200 逐步 trace）。
- **单→双 Valkey 原地升级续跑与维护体验打磨**：
  - 加固 `upgrade.py` 单转双中断续跑：经校验升级记录与原 `cache` 卷身份后可恢复缺失/`created`/`exited`/`starting` 状态的控制与缓存容器；通过冻结历史基础摘要放行保留的 PG/Worker 链（修复成功后重跑误报漂移）并拒绝真实漂移。
  - 对齐 `INSTALL.md` 与 `upgrade.py` 的单转双重建提示；修复 `maintain.sh diagnose` 在新版 Compose 下表格列头显示 `<no value>` 的问题（统一输出 `SERVICE / STATE / STATUS` 及逐容器明细）。

## 固定运行镜像摘要（linux/amd64）

- **App**：`ghcr.io/dgulan/ylreader@sha256:768323e176698bd1b5e3fd580504eb4c664255222fa679ee8bb90ff603c8b929`（同时提供 `:v2.0.6` / `:latest` 标签）
- **Worker**：`ghcr.io/dgulan/ylreader-worker@sha256:36a4a9b54c45bafc3a79205637a56040025e8e434bc23d8dba147bbd2afef94f`（同时提供 `:v2.0.6` / `:latest` 标签）
- **PostgreSQL 16.16**：`docker.io/library/postgres@sha256:e8a7960781a4aeb21928aa4565124f0e469bd27e0bcc4321d8b9102145312f84`
- **Valkey 8.1.13**：`docker.io/valkey/valkey@sha256:714a930c76d0122f7233ef9a8a86341156e08db5cbeecb3ba8ca745d4e41d7cf`

## 安装与原地升级

- **全新安装（Debian / PVE LXC Debian / 群晖 SSH）**：下载本页五件资产，核对 `sha256sum -c SHA256SUMS` 后运行 `python3 -B ylreader-install.py`。
- **群晖 Container Manager GUI 安装**：按仓库 `deploy/synology/README.md` 准备项目目录并在 Container Manager「项目 → 新增」导入（内置 `:v2.0.6` 镜像与双 Valkey 编排，全新建库自动启用改名权限）。
- **从 `v2.0.0`–`v2.0.5` 原地升级至 `v2.0.6`**：保持 PostgreSQL 16.16、Valkey 8.1.13 镜像与数据库 Schema 完全不变，核验五件资产后直接运行 `python3 -B ylreader-install.py --upgrade`（保留全部 6 个数据卷、账号与证书；双实例之间升级支持按提示执行 `upgrade.py --rollback` 受控回退）。
