# YLReader v2.0.0-rc.6 · 搜书、阅读与极速安装预发行

**非 latest Pre-release / NOT_GA_READY。** 推荐新的 Linux/amd64 实例试用，不是通用原地升级包。直接晋升 RC6-BUILD-01 已独立审定的 App/Worker 冻结 OCI 原件（零重建、零重压缩），匿名远端 manifest、config、5+1 DiffIDs 与原件一致。4 个 Go 二进制与 RC.5 逐字节一致；PG 16.16 与 Valkey 8.1.13 固定不变。历史 RC.1–RC.5 和 latest v1.1.4 不变。

## 八组体验改善（九个独立合入批次）

- 阅读（READER-UX-03/04）：可选点击屏幕分区翻屏（默认关闭）、段距与首行缩进、沉浸章节标题与低干扰百分比；去除重复章末导航，保留唯一底部翻章入口。
- 书源管理（SOURCE-UX-01）：当前页分组过滤、失败次数与排序、仅当前可见已启用失败非内置源的安全批量选择。
- 运维（OPS-UX-01）：允许合格 LXC 独立 veth 主网卡，继续拒绝宿主侧 veth；只读 diagnose 显示受管服务、卷和健康，真实 LXC 尚未验证。
- 书架（SHELF-UX-01）：登录保留提示和移动端标题/触点调整。
- 书架（SHELF-UX-02）：紧凑章节/进度显示、完整标题及移动发现布局。
- 设置（SETTINGS-UX-01）：书源编辑与调试操作布局、账号/会话入口，窄屏按钮间距修正。
- 搜索（SEARCH-UX-01）：相关度排序、账号隔离的最近搜索、过滤及快捷阅读。
- 搜索（SEARCH-UX-02）：显式健康/分组/单源搜索范围与原有全源路径区分；不改变后端合同。

## 新装体验（EASY-DEPLOY-02）

下载同页五件资产：YLReader-v2.0.0-rc.6-linux-amd64-install.zip、IMAGE-IDENTITIES.json、RELEASE-NOTES.md、ylreader-install.py、SHA256SUMS。独立核对官方外层 SHA256SUMS 来源与摘要，执行 sha256sum -c SHA256SUMS，然后 python3 -B ylreader-install.py。标准库引导器核验自身与 ZIP/侧件、安全解包并委托向导；免 unzip。中文只读体检、合格单 LAN IP 自动选择、端口冲突明确确认、配置/证书/网段自动准备、最终 y/yes 一次确认，仅拉缺失固定摘要镜像。高级模式保留已有证书、dual 与外部书源禁用选项。

默认 App 出网要求 Docker Engine ≥28.0（API ≥1.48）、Compose ≥2.33.1；disabled 至少 Engine ≥25.0（API ≥1.44）、Compose v2+ 且实际保留探活字段。版本与实际渲染均为硬门禁。不自动升级 Docker，不覆盖旧项目、配置或卷。不自动改路由器、防火墙、客户端信任；用户独立核对公共 ca.pem。五常驻自动重启、PG/Valkey 私网、双 Worker 无网络、认证/TLS/Origin/SSRF/数据契约不变。

## 本次验证与限制

RC6 离线单次构建及 OCI 身份、前端已验产物、原四 Go 二进制匹配；相关前端与安装工程独立审计通过，setup 31/31、installer 16/16、完整 CI、19/19 内层摘要和外部五资产确定性验证。真实 RC.6 从单文件引导器开始的新装、真实 LXC、iPhone/Safari/WebKit、真实书源、WAN、冷启动和通用原地升级仍为 NOT_RUN；不将 RC.5 动态或历史单源烟测冒称 RC.6 验收。历史 RC.5 隔离 VM 实测 LAN 向导新装 12 秒、Chrome 桌面及模拟 375px、精确进度/书签停启重建通过，空闲 CPU 同 VM 有界 6.89%→1.30%，均只适用于历史测量。

保留所有既有风险：高争用域书源/相对 XPath、Firefox 辅助式 PWA 回退、真实公网及完整出网矩阵、现场 Worker 崩溃、冷启动、混合版本升级未验证。早期供应链审查仅限相应历史固定制品，不代表 RC.6 新镜像重新扫描或零风险。Format 2 应用备份默认明文及暂存预算 4 GiB，书库需独立配对保护；同盘恢复不等于灾备。已有实例按对应版本备份、独立恢复、验证后切换，禁止直接覆盖；详见 INSTALL.md 与 BACKUP-RECOVERY.md。

正式统计 64/60/322/139/406 不变，NOT_GA_READY。
