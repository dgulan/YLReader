# YLReader v2.0.4 · 双 Valkey 物理隔离、Legado 生态对齐、章节身份核对与 EPUB 目录加固版

**YLReader v2.0.4（Latest）** 为 `v2.0.x` 系列的纯 V2 稳定性与生态兼容性重大维护版本，完整修复多模型交叉深度审计确认的全部 **17 项问题（6 个 P1 + 11 个 P2）**。本版保持数据库 Schema、PostgreSQL 16.16、Valkey 8.1.13 及 Format 2 加密备份格式 100% 兼容，并将正文缓存拆分至独立低占用 `valkey-cache` 容器，支持从 `v2.0.0` / `v2.0.1` / `v2.0.2` / `v2.0.3` 零参数原地升级（自动平滑补充 `valkey-cache` 实例并清理旧 Valkey 中的正文缓存键）与受控回退。

## 本版核心修复与改进

- **双 Valkey 8 实例物理隔离与资源/安全加固（#1 / #13 / #15 / #16）**
  - 将出网限流/准入实例 `valkey`（`16mb / noeviction / AOF`）与正文缓存实例 `valkey-cache`（`64mb / allkeys-lru / 无持久化`，复用既有 `YLREADER_VALKEY_IMAGE`）物理拆分，彻底根除正文缓存写满导致全站出网限流 OOM 失败的问题；App 启动自动安全清理旧单 Valkey 中的 `chapter:content:*` 键而不影响 V2 实例绑定。
  - 备份与恢复（`cmd/backup`）的 PostgreSQL `statement_timeout` 改为随 `--timeout` / `ctx` 剩余时长动态派生，消除大书库或机械盘 NAS 90 秒硬超时。
  - 为 XPath / JSONPath 规则补齐输出字节预算，TXT 章节正则扫描封顶 `20001` 条，正文替换规则增加 256 条上限与 `ctx` 取消检查；`GET /readyz` 增加并发合并（singleflight）与 1 秒结果缓存防刷。
  - 登录限速维度收口至 `(entrance, ip, account)`，内外网入口隔离计数并防止单个外部 IP 耗尽管理员登录配额。
- **Legado 书源生态兼容、目录刷新韧性与沙箱排队隔离（#4 / #8 / #3 / #11）**
  - 对齐 Legado `concurrentRate` 语义：`"0"` 或空表示不限，纯数字 `N` 等价于 `1/N` 毫秒访问间隔，非法值安全降级并记录告警而不令整条书源失效。
  - 目录解析跳过空白标题占位节点，同 URL 重复章节保留末尾完整条目，避免单节点异常导致整本目录失败。
  - 目录刷新时对 URL 变化（如换域名、`http→https`）回退至归一化标题重定位；单条失效书签或单章覆盖不再阻塞整本目录更新。
  - JS 沙箱排队等待超时拆分为独立 `ErrSandboxQueueTimeout`（`503 service_unavailable`），不计入书源故障率，避免两书源慢网络引发全局误降权。
- **章节身份写保护、离线续读重定位与首章失败恢复（#6 / #7）**
  - OpenAPI 契约新增 `409 chapter_identity_mismatch` 及进度、书签、单章换源的可选章节身份字段（`source_id` / `chapter_url` / `active_source_id` / `active_chapter_url`），服务端在书籍 `FOR UPDATE` 行锁内核对，阻断目录变动或跨设备换源后的错章覆盖。
  - 修复离线打开草稿后滚动清空 `preservedDraftChapter` 的回归，重定位后同步刷新正文上下章索引；首章抓取失败时仍保留 `baseProgress`，可直接从目录切换其他可读章节。
- **换源/书签/替换规则/书架排序/EPUB 目录解析修复（#2 / #5 / #9 / #10 / #12 / #14 / #17）**
  - 修复比例换源命中 memo 残留 `pgx.ErrNoRows` 导致 500、单章换源写 Dexie 触发 Vue Proxy `DataCloneError`、删旧源后换源书签被比例误改、`$1章` 捕获组吞字、书架「最近更新」排序退化、禁用书源仍触发简介抓取等问题。
  - 修复 EPUB 首项无锚点与后续锚点同文件切分（`c.xhtml` + `c.xhtml#b`）以及父子节点指向同一文件导致正文重复导入的问题（父节点自动转为卷名）。

## 固定运行镜像摘要（linux/amd64）

- **App**：`ghcr.io/dgulan/ylreader@sha256:287a365d1243fff1632d07bdf6e77e64bb79d3c89a829a6e648a41b68f554ecf`（同时提供 `:v2.0.4` / `:latest` 标签）
- **Worker**：`ghcr.io/dgulan/ylreader-worker@sha256:d53ad2219ce9f1dec5f5917a1107f330ccaa974e78caa8bd93787cc216303f42`（同时提供 `:v2.0.4` / `:latest` 标签）
- **PostgreSQL 16.16**：`docker.io/library/postgres@sha256:e8a7960781a4aeb21928aa4565124f0e469bd27e0bcc4321d8b9102145312f84`
- **Valkey 8.1.13**：`docker.io/valkey/valkey@sha256:714a930c76d0122f7233ef9a8a86341156e08db5cbeecb3ba8ca745d4e41d7cf`

## 安装与原地升级

- **全新安装（Debian / PVE LXC Debian / 群晖 SSH）**：下载本页五件资产，核对 `sha256sum -c SHA256SUMS` 后运行 `python3 -B ylreader-install.py`。
- **群晖 Container Manager GUI 安装**：按仓库 `deploy/synology/README.md` 准备项目目录并在 Container Manager「项目 → 新增」导入（内置 `:v2.0.4` 镜像与双 Valkey 编排，全新建库自动启用改名权限）。
- **从 `v2.0.0` / `v2.0.1` / `v2.0.2` / `v2.0.3` 原地升级至 `v2.0.4`**：保持 PostgreSQL 16.16、Valkey 8.1.13 镜像与数据库 Schema 完全不变，核验五件资产后直接运行 `python3 -B ylreader-install.py --upgrade`（自动写入 `YLREADER_V2_VALKEY_CACHE_IP` 并启动独立 `valkey-cache` 容器，保留全部数据卷与证书，支持按提示执行 `upgrade.py --rollback` 受控回退）。
