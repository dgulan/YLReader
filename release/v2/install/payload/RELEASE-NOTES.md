# YLReader v2.0.0-rc.11 · 界面交互精修与封面抓取可靠性预发行

**非 latest Pre-release / NOT_GA_READY。** RC11-BUILD-01 单次离线构建的 26,614,784 字节冻结 OCI 直接晋升，零重建、零重压缩；匿名远端 manifest、config、5+1 DiffIDs 与层摘要等价。PG 16.16、Valkey 8.1.13 固定；latest = v1.1.4，历史 RC.1–RC.10 不变。

## 自 RC.10 以来的更新

UI 统一与交互精修（PR #66）：按钮/输入框统一圆角与一次按钮表面色，顶栏与标题操作错落层次，书架/发现全高轻滑切换，≥375px 四列移动书架间距优化，横向 28×19 半透明椭圆 ⋯ 菜单与占位封面文字避让；隔离 Chrome 159 实测与视觉终审。封面抓取与自动回填修复（PR #67）：403/404 无 Referer 防盗链回退（仅一次，安全边界不变），搜索多行封面与 coverURL 等别名兼容，GBK 详情页字符集解码；已有空封面书籍目录刷新零额外 HTTP 请求自动回填且不覆盖已有/自定义封面。

## 安装和升级边界（方案 1）

**RC.8 / RC.9 / RC.10 → RC.11：支持符合全部既有门禁的同代免参原地升级与回退。** Compose 链、固定 PostgreSQL 16.16、Valkey 8.1.13 与数据库 Schema 逐字节一致。先完成并验证配对 Format 2 数据归档、独立书库副本，下载本版五件资产并独立核验摘要，再执行 `python3 -B ylreader-install.py --upgrade`；失败或需退回时使用升级工具显示的精确 `upgrade.py --rollback` 命令和原备份配置。回退只恢复 App/Worker 与配置，不回滚业务数据。公开包在线升级/回退、真实 LXC 原地升级/回退与现场恢复尚未运行；不兼容即拒绝。

**RC.7 / 更早版本 → RC.11：不得原地轻量升级。** RC.8 引入 65s `stop_grace_period`，与 RC.7 及以前不同代 Compose 合同不兼容；请用原版本匹配的备份工具、应用归档、独立书库副本和清单，在独立空目标按 BACKUP-RECOVERY.md 恢复并验证后切换，或全新安装。保留原实例、配置、卷和备份。

下载同页五件资产：YLReader-v2.0.0-rc.11-linux-amd64-install.zip、ylreader-install.py、IMAGE-IDENTITIES.json、RELEASE-NOTES.md、SHA256SUMS。独立确认可信 SHA256SUMS 来源与摘要，再执行 `sha256sum -c SHA256SUMS` 和 `python3 -B ylreader-install.py`。详见 INSTALL.md 与 BACKUP-RECOVERY.md。Linux/amd64；默认 App 出网需 API ≥1.48、Compose ≥2.33.1，禁用出网至少 API ≥1.44，仍须通过实际渲染门禁。PG/Valkey 私网，双 Worker 无网络；认证、TLS、Origin 与 SSRF 安全边界保留，不自动配置防火墙、路由器或 CA 信任。

## 实测与未验边界

冻结镜像独立闭网全栈通过真实 HTTPS API/PG/RFC 5737 合成书源四类封面修复，46/46 下发前端资源与构建摘要一致；810 章目录、有界多页、冲突 422 与进度无污染，真实 Format 2 独立恢复本地与在线封面/进度，v2-library-check 错密钥及损坏负例通过；63.46s 混合稳态 200 次 HTTP200、零非预期错误/重启/OOM，在途任务优雅退清 0.36s。真实物理 iPhone/Mobile Safari、真实公网书源封面、WAN、公开包在线升级/回退、LXC 新装/升级/回退及现场恢复仍为 NOT_RUN，不是 GA 或现场部署授权。 Format 1 正向 CLI 不属于本版合同，需用旧归档匹配的旧版工具。Format 2 默认明文/暂存预算 4 GiB；书库需独立配对保护；同盘恢复不等于灾备。正式统计 64/60/322/139/406 不变。
