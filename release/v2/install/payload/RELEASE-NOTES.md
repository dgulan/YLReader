# YLReader v2.0.8 · 书源恢复体验、并发一致性与安装包摘要校验加固版

**YLReader v2.0.8（Latest）** 取代 `v2.0.7`，包含完整「删源重导 → 重新选源」恢复链路、跨标签页离线草稿事务保护、发现页与换源弹窗并发一致性加固（PR #119–#124、#126），并修复 `v2.0.7` 安装包锁文件 `IMAGE-IDENTITIES.json` 中 PostgreSQL 层摘要截断一位导致原地升级体检拒绝的问题，同时保持 PostgreSQL 16.16、Valkey 8.1.13、冻结数据库 Schema 与同代原地升级完全兼容。

## 本版核心修复（相对 `v2.0.6`）

- **安装包镜像锁修复与校验门禁（相对 `v2.0.7`，PR #126）**：
  - 恢复 `IMAGE-IDENTITIES.json` 中 `images.pg.diff_ids[2]` 完整 64 位 SHA-256 摘要（与 `v2.0.6` 逐字节一致），修复从 `v2.0.0`–`v2.0.6` 执行 `ylreader-install.py --upgrade` 时因已拉取 PostgreSQL 16.16 镜像层校验不通过而停止的问题。
  - 在 `scripts/release/test-setup.py` 新增 `test_image_identities_canonical_digests` 自动化门禁，强制校验所有固定镜像摘要与层 `diff_ids` 为规范 64 位十六进制 SHA-256。

- **删源重导与重新选源全链路闭环（PR #120–#122、#124）**：
  - 换源弹窗（`SourceSwitcher`）在发起搜索前清理外层书名号与不可见字符，候选匹配采用「精确优先 → 对齐后端 `textnorm` 的规范化兜底」三级匹配，解决旧源作者带 `作者：` / `（著）` / 空格 / 零宽字符时搜不到新源的问题，同时避免同源同时返回精确项与装饰项引发的同源多址误锁。
  - 发现页支持直接识别待选源书籍（含第 2 页或被筛选隐藏的书，后端 `toAPIBook()` 统一输出 `needs_source`），提供「重新选源」入口并直达阅读器预选预览（零 `422 no_matching_source` 报错），保留进度版本校验与手动确认；`SourceSwitcher` 遇到 `addMapping` `409` 时自动权威重载映射并在唯一绑定时直接继续预览。
  - 后端 `BookService.addOnlineBook` 与 `MappingService.Add` 在 `source → book` 锁序事务内校验同源书址并保留锁前 `needs_source` 状态，彻底阻断隐藏分页合并或与 `Switch` 并发交错制造同源双址，并在并发改名时回滚重试避免错绑到已改名书籍。
- **跨标签页草稿、操作围栏与前后端归一化一致性（PR #122–#124）**：
  - 阅读器自动重选与手动选源统一执行未同步离线草稿（`local.dirty`）守卫；用户确认「放弃本机草稿并继续选源」在单个 Dexie 读写事务内复用 `samePosition` + 章节身份比对，另一标签页写入更新草稿时拒绝误删并刷新提示重新确认，已同步记录保留不删。
  - 发现页 `addMapping` 与 `addBook` 均接入模块级共享 `mutationFence` 与 `withDeadline`（即使 `sessionStorage` 配额失败仍跨组件共享保护），未知回执后拒绝盲重试直至权威读取核实；按卡片同步追踪有效变体变化（覆盖下拉切换、来源筛选往返与流式抢占），取消过期旧源导航。
  - 前端 `canonicalBookKey` / `canonicalAuthorKey` 与 Go `textnorm` 逐字节对齐（含 RE2 ASCII `[:space:]`、逐码点小写与 UAX #15 30 非起始字符 `U+034F` 流安全语义），并修正 5 项既有集成测试夹具。
- **文档与展示优化（PR #119）**：
  - `README.md` 补充桌面端与移动端 PWA 界面展示截图并精简结构。

## 固定运行镜像摘要（linux/amd64）

- **App**：`ghcr.io/dgulan/ylreader@sha256:7d60a2b31f4acf214dd95c4ce0afd70d1cfff69388f2e0ec8dff4e0ddd5a8b80`（同时提供 `:v2.0.8` / `:latest` 标签）
- **Worker**：`ghcr.io/dgulan/ylreader-worker@sha256:715edfea7a67032014ecdbe05fe44a3a7704f4f666ace4cb7e349af8a0fb43a8`（同时提供 `:v2.0.8` / `:latest` 标签）
- **PostgreSQL 16.16**：`docker.io/library/postgres@sha256:e8a7960781a4aeb21928aa4565124f0e469bd27e0bcc4321d8b9102145312f84`
- **Valkey 8.1.13**：`docker.io/valkey/valkey@sha256:714a930c76d0122f7233ef9a8a86341156e08db5cbeecb3ba8ca745d4e41d7cf`

## 安装与原地升级

- **全新安装（Debian / PVE LXC Debian / 群晖 SSH）**：下载本页五件资产，核对 `sha256sum -c SHA256SUMS` 后运行 `python3 -B ylreader-install.py`。
- **群晖 Container Manager GUI 安装**：按仓库 `deploy/synology/README.md` 准备项目目录并在 Container Manager「项目 → 新增」导入（内置 `:v2.0.8` 镜像与双 Valkey 编排，全新建库自动启用改名权限）。
- **从 `v2.0.0`–`v2.0.6` 原地升级至 `v2.0.8`**：保持 PostgreSQL 16.16、Valkey 8.1.13 镜像与数据库 Schema 完全不变，核验五件资产后直接运行 `python3 -B ylreader-install.py --upgrade`（保留全部 6 个数据卷、账号与证书；双实例之间升级支持按提示执行 `upgrade.py --rollback` 受控回退）。
