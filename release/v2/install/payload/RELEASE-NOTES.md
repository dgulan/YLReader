# YLReader v2.0.0-rc.13 · 集中可靠性修复与跨版本阅读体验预发行

**非 latest Pre-release / NOT_GA_READY。** 已验收的 linux/amd64 App/Worker 冻结镜像直接晋升，零重建、零重压缩。PG 16.16、Valkey 8.1.13 固定；latest = v1.1.4，历史 RC.1–RC.12 不变。

## 更新内容

集中修复书源解析、导入、阅读进度、缓存任务、备份恢复及安装维护的可靠性；改进跨标签页和跨版本阅读设置同步，保护未确认设置，避免旧版本自动覆盖云端；修复 PWA 升级和回退缓存，避免字号重复提交、书籍备用源绑定与异常网络下的重复操作；保留书架菜单、筛选、浮动加入提醒与沉浸阅读体验。

## 安装与升级

**RC.8 / RC.9 / RC.10 / RC.11 / RC.12 → RC.13：支持符合全部既有门禁的同代免参原地升级与回退。** Compose 链、固定 PostgreSQL 16.16、Valkey 8.1.13 与数据库 Schema 保持一致。先完成并验证配对 Format 2 数据归档、独立书库副本，下载本版五件资产并独立核验摘要，再执行 `python3 -B ylreader-install.py --upgrade`；失败或需退回时使用升级工具显示的精确 `upgrade.py --rollback` 命令和原备份配置。回退只恢复 App/Worker 与配置，不回滚业务数据。实际隔离环境 RC.12 与 RC.13 同卷版本切换通过；公开包在线升级/回退、真实 LXC 原地升级/回退与现场恢复尚未运行；不兼容即拒绝。

**RC.7 / 更早版本 → RC.13：不得原地轻量升级。** RC.8 引入 65s `stop_grace_period`，与 RC.7 及以前不同代 Compose 合同不兼容；请用原版本匹配的备份工具、应用归档、独立书库副本和清单，在独立空目标按 BACKUP-RECOVERY.md 恢复并验证后切换，或全新安装。保留原实例、配置、卷和备份。

下载同页五件资产：YLReader-v2.0.0-rc.13-linux-amd64-install.zip、ylreader-install.py、IMAGE-IDENTITIES.json、RELEASE-NOTES.md、SHA256SUMS。独立确认可信 SHA256SUMS 来源与摘要，再执行 `sha256sum -c SHA256SUMS` 和 `python3 -B ylreader-install.py`。详见 INSTALL.md 与 BACKUP-RECOVERY.md。Linux/amd64；默认 App 出网要求 Docker API ≥1.48、Compose ≥2.33.1，禁用出网至少 API ≥1.44，仍须通过实际渲染门禁。PG/Valkey 私网，双 Worker 无网络；认证、TLS、Origin 与 SSRF 安全边界保持，不自动配置防火墙、路由器或 CA 信任。

## 实测与未验证边界

隔离真实 Chrome 与冻结镜像完成核心业务、跨版本设置保护及同卷升级/回退、PWA 正常关闭旧页后激活、真实键盘输入与异常网络下书源操作、阅读和书架体验、Format 2 恢复及恢复后加密 Header 实际业务使用的限定验收。在线公开安装器升级/回退、真实 LXC、现场恢复、真实公网书源/WAN、物理 iPhone/Mobile Safari 及 PWA 安装等仍有未验证边界。不属于 GA 或现场部署保证。 Format 1 正向 CLI 不属于本版合同，旧归档需使用匹配旧版工具。Format 2 默认明文/暂存预算 4 GiB；书库须独立配对保护；同盘恢复不等于灾备。
