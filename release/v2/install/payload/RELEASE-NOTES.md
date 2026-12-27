# YLReader v2.0.0-rc.10 · 移动端界面精修与目录完整性修复预发行

**非 latest Pre-release / NOT_GA_READY。** RC10-BUILD-01 单次离线构建的 26,612,736 字节冻结 OCI 直接晋升，零重建、零重压缩；匿名远端 manifest、config、5+1 DiffIDs 与层摘要等价。PG 16.16、Valkey 8.1.13 固定；latest = v1.1.4，历史 RC.1–RC.9 不变。

## 自 RC.9 以来的更新

移动端顶栏胶囊导航、紧凑右对齐书房操作、“我的书架/发现新书”分段按钮、≥375px 四列无框轻卡片及 26px 浅色圆形磨砂 ⋯、44dvh 阅读设置抽屉；“书签与进度”置顶，第 1 行换源/单章换源、第 2 行刷新本章/书签/保存进度。隔离合成 Chrome 五主题对比度 ≥7.28:1。后端保末次去重，修复顶部最新章节块倒挂及末尾缺章，支持 -/+ 目录前缀、bookInfo.tocUrl 独立目录跳转、nextTocUrl 多页队列（100 页/30s 有界预算）与 Legado CSS 多项排除、闭区间切片。

## 安装和升级边界（方案 1）

**RC.8 / RC.9 → RC.10：支持符合全部既有门禁的同代免参原地升级与回退。** Compose 链、固定 PostgreSQL 16.16、Valkey 8.1.13 与数据库 Schema 逐字节一致。先完成并验证配对 Format 2 数据归档、独立书库副本，下载本版五件资产并独立核验摘要，再执行 `python3 -B ylreader-install.py --upgrade`；失败或需退回时使用升级工具显示的精确 `upgrade.py --rollback` 命令和原备份配置。回退只恢复 App/Worker 与配置，不回滚业务数据。真实 LXC 原地升级/回退与现场恢复尚未运行；不兼容即拒绝。

**RC.7 / 更早版本 → RC.10：不得原地轻量升级。** RC.8 引入 65s `stop_grace_period`，与 RC.7 及以前不同代 Compose 合同不兼容；请用原版本匹配的备份工具、应用归档、独立书库副本和清单，在独立空目标按 BACKUP-RECOVERY.md 恢复并验证后切换，或全新安装。保留原实例、配置、卷和备份。

下载同页五件资产：YLReader-v2.0.0-rc.10-linux-amd64-install.zip、ylreader-install.py、IMAGE-IDENTITIES.json、RELEASE-NOTES.md、SHA256SUMS。独立确认可信 SHA256SUMS 来源与摘要，再执行 `sha256sum -c SHA256SUMS` 和 `python3 -B ylreader-install.py`。详见 INSTALL.md 与 BACKUP-RECOVERY.md。Linux/amd64；默认 App 出网需 API ≥1.48、Compose ≥2.33.1，禁用出网至少 API ≥1.44，仍须通过实际渲染门禁。PG/Valkey 私网，双 Worker 无网络；认证、TLS、Origin 与 SSRF 安全边界保留，不自动配置防火墙、路由器或 CA 信任。

## 实测与未验边界

冻结镜像独立闭网全栈通过真实 HTTPS API/PG 的 810 章目录顺序、倒序与 CSS、目录跳转、多页队列、冲突 422 且进度与目录零污染；46/46 下发前端资源与构建摘要一致；Format 2 独立恢复、只读 v2-library-check 和错密钥负例通过；61.97s 混合稳态 180 次 HTTP200，零非预期错误/重启/OOM，在途任务优雅退清 0.295s。真实 iPhone/Mobile Safari、真实外网书源、WAN、LXC 新装/升级/回退与现场恢复仍待验收（NOT_RUN），不是 GA 或现场部署授权。 Format 1 正向 CLI 不属于本版合同，需用旧归档匹配的旧版工具。Format 2 默认明文/暂存预算 4 GiB；书库需独立配对保护；同盘恢复不等于灾备。正式统计 64/60/322/139/406 不变。
