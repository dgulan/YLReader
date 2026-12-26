# YLReader v2.0.0-rc.9 · 阅读体验、可靠性与搜索优化预发行

**非 latest Pre-release / NOT_GA_READY。** RC9-BUILD-01 单次离线构建的 26,606,592 字节冻结 OCI 直接晋升，零重建、零重压缩；匿名远端 manifest、config、5+1 DiffIDs 与层摘要等价。PG 16.16、Valkey 8.1.13 固定；latest = v1.1.4，历史 RC.1–RC.8 不变。

## 自 RC.8 以来的四阶段更新

- 阶段 1：弱网缓存优先、会话与后台进度保护；TOC 内容变化版本 +1、相同刷新 +0；导入预览摘要防竞态、EPUB 多锚点、大整数精度及封面资源可靠性。
- 阶段 2：TXT 与正则热点优化、阅读器 CSS 精简。
- 阶段 3：阅读器与 Shell 移动端 UX 精简，保持已有认证、数据与访问合同。
- 阶段 4：后端书源健康优先调度与前端聚合优选。

## 安装和升级边界（方案 1）

**RC.8 → RC.9：支持符合全部既有门禁的同代免参原地升级与回退。** Compose 链、固定 PostgreSQL 16.16、Valkey 8.1.13 与数据库 Schema 逐字节一致。先完成并验证配对 Format 2 数据归档、独立书库副本，下载本版五件资产并独立核验摘要，再执行 `python3 -B ylreader-install.py --upgrade`；失败或需退回时使用升级工具显示的精确 `upgrade.py --rollback` 命令和原备份配置。回退只恢复 App/Worker 与配置，不回滚业务数据。真实 LXC 原地升级/回退与现场恢复尚未运行；不兼容即拒绝。

**RC.7 → RC.8 / RC.9：不得原地轻量升级。** RC.8 的 Compose 新增 65s `stop_grace_period`，不符合旧版 Compose 一致性门禁；请用原版本匹配的 Format 2 应用归档、独立书库副本和清单，在独立空目标按 BACKUP-RECOVERY.md 恢复并验证后切换，或全新安装。保留原实例、配置、卷和备份。

下载同页五件资产：YLReader-v2.0.0-rc.9-linux-amd64-install.zip、ylreader-install.py、IMAGE-IDENTITIES.json、RELEASE-NOTES.md、SHA256SUMS。独立确认可信 SHA256SUMS 来源与摘要，再执行 `sha256sum -c SHA256SUMS` 和 `python3 -B ylreader-install.py`。详见 INSTALL.md 与 BACKUP-RECOVERY.md。Linux/amd64；默认 App 出网需 API ≥1.48、Compose ≥2.33.1，禁用出网至少 API ≥1.44，仍须通过实际渲染门禁。PG/Valkey 私网，双 Worker 无网络；认证、TLS、Origin 与 SSRF 安全边界保留，不自动配置防火墙、路由器或 CA 信任。

## 实测与未验边界

冻结镜像独立闭网全栈、TLS/账号/SSRF、真实 Format 2 创建、检查、独立恢复、v2-library-check 及负例限定通过；A07 多锚点、A08 精确 JSON、A02 URL 导入摘要、TOC 版本与冻结前端资源实测通过。实际在途任务优雅停止 0.284s；310.008s SOAK 中 909 次业务 HTTP 200，零非预期5xx、OOM、重启，16 个刻意离线不可达的任务终态失败。Format 1 兼容 CLI 正向与 RC.7→RC.8/RC.9 原地升级不属于本版合同；同代真实升级/回退、现场 Format 2 恢复、真实 LXC 新装、iPhone/Mobile Safari、5G、公网及全量真实书源均 NOT_RUN / PENDING_FIELD_TEST。不是 GA 或现场部署授权。Format 2 默认明文/暂存预算 4 GiB；书库需独立配对保护；同盘恢复不等于灾备。正式统计 64/60/322/139/406 不变。
