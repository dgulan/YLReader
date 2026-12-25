# YLReader v2.0.0-rc.7 · 轻量升级、移动阅读与简易安装预发行

**非 latest Pre-release / NOT_GA_READY。** 本版直接晋升 RC7-BUILD-01 单次离线构建并独立审定的冻结 OCI，零重建、零重压缩。匿名远端 manifest、config、5+1 DiffIDs 及压缩层摘要与原件一致。PG 16.16 与 Valkey 8.1.13 保持固定，历史 RC.1–RC.6 及 latest = v1.1.4 不变。

## 自 RC.6 以来的主要改善（PR #26–#38）

- 运维：整栈安全启停、保留六具名卷的显式卸载、状态自检，以及备份/恢复指引。
- 账号：用户名与密码统一确认及原子更新，失败不部分提交，保留账号/会话隔离与安全门禁。
- 阅读与设置：阅读页、书签、目录章节检索、设置与会话操作的定向细节优化；弱网等待有界、可复用已缓存章节，避免无谓重复请求。
- 移动端：书源管理与书架紧凑布局、关键操作与窄屏触点改善，防止过期弹窗操作；合成 Chrome 几何验证通过，尚非真实手机弱网验收。
- 安装：同版本已校验的私有解包目录安全续跑，中文默认值与确认提示，极速 LAN-only、双入口与高级自定义三档向导；按原 TLS/Origin 合同校验证书，拒绝覆盖既有配置和项目。
- 同代轻量升级与回退：新增 `--upgrade` 入口及 `upgrade.py --rollback`。严格核对原 Compose 链和资源身份、固定 PG/Valkey 摘要与只读 schema-v2 check；只更新 App/Worker，原子备份并切换 0600 .env，保留密码、网络、证书和六具名卷。需要数据库迁移、网络合同变化或不兼容时拒绝，改走 Format 2 配对备份及独立恢复。**不是所有版本的通用原地升级保证。**

## 使用与资格边界

下载同页五件资产：YLReader-v2.0.0-rc.7-linux-amd64-install.zip、ylreader-install.py、IMAGE-IDENTITIES.json、RELEASE-NOTES.md、SHA256SUMS。独立核对可信 SHA256SUMS 的来源和摘要，再执行 `sha256sum -c SHA256SUMS`、`python3 -B ylreader-install.py`。同代升级请先完成备份，严格按 INSTALL.md 以新安装目录、实际原项目名及原配置目录执行 `--upgrade`。不使用裸 compose up 覆盖旧实例。

Linux/amd64；默认 App 出网需 Docker Engine ≥28.0（API ≥1.48）、Compose ≥2.33.1；disabled 至少 API ≥1.44、Compose v2+。两种模式均须通过实际渲染门禁。五常驻自动重启、PG/Valkey 私网、双 Worker 无网络、认证/TLS/Origin/SSRF 不变。不会自动配置防火墙、路由器或客户端 CA 信任。

本轮离线升级测试 16/16、向导 46/46、安装包定向测试 21/21。历史隔离 VM、LAN/Chrome、单源实测仍仅作其原限定版本证据。真实 RC.7 LXC 新装/升级与回退、真实 iPhone 弱网/Safari、公网、全量真实书源及冷启动未完成正式验收（NOT_RUN）。不将合成或离线测试冒称实机通过。保留既有风险；Format 2 默认明文/暂存预算 4 GiB，书库需独立配对保护；同盘恢复不等于灾备。正式统计 64/60/322/139/406 不变。
