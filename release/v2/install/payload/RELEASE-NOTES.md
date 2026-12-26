# YLReader v2.0.0-rc.8 · 稳定性与数据可靠性预发行

**非 latest Pre-release / NOT_GA_READY。** RC8-BUILD-01 单次离线构建冻结 OCI 直接晋升，零重建、零重压缩；26.59 MB（较 RC.7 缩减约 14.8%）。匿名远端 manifest、config、5+1 DiffIDs 与压缩层摘要等价。PG 16.16、Valkey 8.1.13 固定；latest = v1.1.4，历史 RC.1–RC.7 不变。

## 自 RC.7 以来

- PR #40：免参同代升级探测和交互；既有备份、镜像、Compose、Schema 与回退门禁不放宽。
- PR #41–#48：七批 44/44 项集中稳定性与数据可靠性整改，涵盖 EPUB/TXT 导入、配对备份与恢复、任务租约回收、65s 优雅停机、双 Worker 独立探活、阅读进度与多标签会话、Legado 规则兼容、并发与热缓存，以及 Docker API 1.44/1.48/1.49/现行四档兼容（低版本拒绝）。
- PR #49–#50：两轮仓库精简，剥离旧 v1 备份控制面及 age/hpke 未用依赖。公开 /backup 仅支持 Format 2；Format 1 归档请用匹配旧工具。只读 v2-library-check 不删除历史对象。

## 安装和升级边界（方案 1）

**RC.7 → RC.8：不得原地轻量升级。** RC.8 的 Compose 新增 65s `stop_grace_period`，不符合旧版 Compose 一致性门禁；请用原版本匹配的 Format 2 应用归档、独立书库副本和清单，在独立空目标按 BACKUP-RECOVERY.md 恢复并验证后切换，或全新安装。保留原实例、配置、卷和备份。自 RC.8 起，同代补丁仅在 Compose 链、PG/Valkey、Schema、资源身份及全部既有安全门禁满足时，才可使用免参 `python3 -B ylreader-install.py --upgrade`；不兼容即拒绝。真实 LXC 升级和回退尚未验收。

下载同页五件资产：YLReader-v2.0.0-rc.8-linux-amd64-install.zip、ylreader-install.py、IMAGE-IDENTITIES.json、RELEASE-NOTES.md、SHA256SUMS。独立确认可信 SHA256SUMS 来源与摘要，再执行 `sha256sum -c SHA256SUMS` 和 `python3 -B ylreader-install.py`。详见 INSTALL.md 与 BACKUP-RECOVERY.md。Linux/amd64；默认 App 出网需 API ≥1.48、Compose ≥2.33.1，禁用出网至少 API ≥1.44，仍须通过实际渲染门禁。PG/Valkey 私网，双 Worker 无网络；认证、TLS、Origin 与 SSRF 安全边界保留，不自动配置防火墙、路由器或 CA 信任。

## 实测与未验边界

冻结镜像独立闭网全栈限定通过，真实 Format 2 创建、检查、独立恢复、v2-library-check 及负例通过；在途任务优雅停止 0.282s；610.526s SOAK 中 1728 次业务 HTTP 200，零意外 5xx、OOM、重启，32 个刻意离线不可达的任务终态失败。Format 1 兼容 CLI 正向与 RC.7→RC.8 原地升级不属于本版合同；同代真实升级/回退尚未运行。真实 LXC 新装/升级/回退、iPhone/Mobile Safari、公网、全量真实书源均 NOT_RUN / PENDING_FIELD_TEST。不是 GA 或现场部署授权。Format 2 默认明文/暂存预算 4 GiB；书库需独立配对保护；同盘恢复不等于灾备。正式统计 64/60/322/139/406 不变。
