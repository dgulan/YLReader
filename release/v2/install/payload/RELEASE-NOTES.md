# YLReader v2.0.0-rc.14 · 搜索封面受控代理与移动端书架/搜索/阅读设置体验精修

**非 latest Pre-release / NOT_GA_READY。** 已验证的 linux/amd64 App/Worker 冻结镜像经 `skopeo --preserve-digests` 直接晋升，零重建、零重压缩。PG 16.16、Valkey 8.1.13 固定；latest = v1.1.4，历史 RC.1–RC.13 不变。

## 更新内容

新增受登录态与所属启用书源约束的搜索封面预览代理（`GET /api/v1/search/cover`）及前端多源聚合封面回退，解决 HTTPS 站点搜索结果因混合内容拦截或外站防盗链导致的封面裂图；恢复手机端书架紧凑 4 列（375–650px）、小胶囊卡片菜单与书架首页紧凑按钮比例，增强「我的书架 / 发现新书」Tab 辨识度；搜索结果页将「加入书架 / 已放入书架」移至书名最右侧，合并状态与失败提示、收敛排序/来源筛选条并将最近搜索改为单行横向滑动；恢复紧凑阅读器设置抽屉（手机 44dvh / 桌面 60dvh、分组卡片与 30–34px 按钮），同时保留 3 秒底部浮动加入提醒与沉浸阅读顶部半透明悬浮章名。

## 安装与升级

**RC.8 / RC.9 / RC.10 / RC.11 / RC.12 / RC.13 → RC.14：支持符合全部既有门禁的同代免参原地升级与回退。** Compose 链、固定 PostgreSQL 16.16、Valkey 8.1.13 与数据库 Schema 保持一致。先完成并验证配对 Format 2 数据归档、独立书库副本，下载本版五件资产并独立核验摘要，再执行 `python3 -B ylreader-install.py --upgrade`；失败或需退回时使用升级工具显示的精确 `upgrade.py --rollback` 命令和原备份配置。回退只恢复 App/Worker 与配置，不回滚业务数据。前序 RC.12↔RC.13 已在真实 Debian LXC（Docker 29.10.2 / Compose v5.8.1 / containerd image store）完成公开五件资产在线原地升级、幂等重跑、受控回退及独立空目标 Format 2 灾备恢复演练；RC.14 自身现场升级待实测；不兼容即拒绝。

**RC.7 / 更早版本 → RC.14：不得原地轻量升级。** RC.8 引入 65s `stop_grace_period`，与 RC.7 及以前不同代 Compose 合同不兼容；请用原版本匹配的备份工具、应用归档、独立书库副本和清单，在独立空目标按 BACKUP-RECOVERY.md 恢复并验证后切换，或全新安装。保留原实例、配置、卷和备份。

下载同页五件资产：YLReader-v2.0.0-rc.14-linux-amd64-install.zip、ylreader-install.py、IMAGE-IDENTITIES.json、RELEASE-NOTES.md、SHA256SUMS。独立确认可信 SHA256SUMS 来源与摘要，再执行 `sha256sum -c SHA256SUMS` 和 `python3 -B ylreader-install.py`。详见 INSTALL.md 与 BACKUP-RECOVERY.md。Linux/amd64；默认 App 出网要求 Docker API ≥1.48、Compose ≥2.33.1，禁用出网至少 API ≥1.44，仍须通过实际渲染门禁。PG/Valkey 私网，双 Worker 无网络；认证、TLS、Origin 与 SSRF 安全边界保持，不自动配置防火墙、路由器或 CA 信任。

## 实测与未验证边界

本版通过 PR #80 远程 CI（后端单元测试、竞态与集成测试含 `FetchSearchCover` 所属源/禁用源/SSRF/403 无 Referer 重试、前端 Vitest 973/973、`vue-tsc` 与生产构建）及官方离线构建/OCI 严格校验。RC.14 尚待真机 iPhone/Mobile Safari（含主屏幕 PWA）、真实外部书源/WAN 弱网长时间运行及 LXC 现场升级体验验收。不属于 GA 或现场部署保证。Format 1 正向 CLI 不属于本版合同，旧归档需使用匹配旧版工具。Format 2 默认明文/暂存预算 4 GiB；书库须独立配对保护；同盘恢复不等于灾备。
