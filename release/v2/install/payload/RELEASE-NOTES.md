# YLReader v2.0.0-rc.12 · PWA 与书架体验、书源健康管理预发行

**非 latest Pre-release / NOT_GA_READY。** RC12-BUILD-01 单次离线构建的 26,622,976 字节冻结 OCI 直接晋升，零重建、零重压缩；匿名远端 manifest、config、5+1 DiffIDs 与层摘要等价。PG 16.16、Valkey 8.1.13 固定；latest = v1.1.4，历史 RC.1–RC.11 不变。

## 自 RC.11 以来的更新

PR #69（UX-POLISH-SUITE-01）：PWA 夜间状态栏适配与 iOS 主屏图标（5 主题实时同步 theme-color，夜间 #1d2422，离开阅读器恢复 #fcfbf8；180×180 品牌 PNG apple-touch-icon.png 纳入 SW 预缓存）；全站 UI 风格统一（书源管理、设置、账号、会话、书源编辑、书籍管理与登录页统一 10px 圆角及 #f2f5f0 次按钮表面）；书架支持默认/最近阅读/最近更新/书名四种排序、按账号隔离置顶（左上徽章）、并发 2 可中止目录刷新及右上 +N 新章节角标，打开阅读自动消除；批量书源健康体检基于流式探测区分正常/无命中/失效，仅二次确认后按乐观锁禁用失效源，无命中不代表失效。

## 安装和升级边界（方案 1）

**RC.8 / RC.9 / RC.10 / RC.11 → RC.12：支持符合全部既有门禁的同代免参原地升级与回退。** Compose 链、固定 PostgreSQL 16.16、Valkey 8.1.13 与数据库 Schema 逐字节一致。先完成并验证配对 Format 2 数据归档、独立书库副本，下载本版五件资产并独立核验摘要，再执行 `python3 -B ylreader-install.py --upgrade`；失败或需退回时使用升级工具显示的精确 `upgrade.py --rollback` 命令和原备份配置。回退只恢复 App/Worker 与配置，不回滚业务数据。公开包在线升级/回退、真实 LXC 原地升级/回退与现场恢复尚未运行；不兼容即拒绝。

**RC.7 / 更早版本 → RC.12：不得原地轻量升级。** RC.8 引入 65s `stop_grace_period`，与 RC.7 及以前不同代 Compose 合同不兼容；请用原版本匹配的备份工具、应用归档、独立书库副本和清单，在独立空目标按 BACKUP-RECOVERY.md 恢复并验证后切换，或全新安装。保留原实例、配置、卷和备份。

下载同页五件资产：YLReader-v2.0.0-rc.12-linux-amd64-install.zip、ylreader-install.py、IMAGE-IDENTITIES.json、RELEASE-NOTES.md、SHA256SUMS。独立确认可信 SHA256SUMS 来源与摘要，再执行 `sha256sum -c SHA256SUMS` 和 `python3 -B ylreader-install.py`。详见 INSTALL.md 与 BACKUP-RECOVERY.md。Linux/amd64；默认 App 出网需 API ≥1.48、Compose ≥2.33.1，禁用出网至少 API ≥1.44，仍须通过实际渲染门禁。PG/Valkey 私网，双 Worker 无网络；认证、TLS、Origin 与 SSRF 安全边界保留，不自动配置防火墙、路由器或 CA 信任。

## 实测与未验边界

隔离真实 Chrome 159 及闭网冻结镜像 HTTPS 47/47 静态资源、180×180 图标与 SW 预缓存逐字节核验；真实 TLS API/PG/RFC 5737 合成三源 NDJSON probe/group/done 含命中、无命中、故意 HTTP503 失败，过期版本 PUT409 后仅失败源 PUT200 禁用，另两源保持启用；实际四类封面、810 章目录及冲突/导入回滚、Format 2 独立恢复书籍/封面/进度与书源禁用状态通过。61.30s 混合稳态 209 次 HTTP200（含19次搜索流），零非预期错误/重启/OOM，优雅排空0.33s。真实物理 iPhone/Mobile Safari、主屏 PWA 安装、真实公网书源体检、WAN、公开包在线升级/回退、LXC 新装/升级/回退及现场恢复仍为 NOT_RUN，不是 GA 或现场部署授权。 Format 1 正向 CLI 不属于本版合同，需用旧归档匹配的旧版工具。Format 2 默认明文/暂存预算 4 GiB；书库需独立配对保护；同盘恢复不等于灾备。正式统计 64/60/322/139/406 不变。
