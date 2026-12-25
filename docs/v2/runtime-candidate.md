# v2 统一运行候选（不是正式安装包）

compose.v2.yaml 保留为回环绑定的历史/CI 模型，并非正式首装入口；正式安装使用 release/v2/install/ 统一安装源及对应公开安装包。保留原 docker-compose.prod.yml 与以前的业务卷。独立 PostgreSQL 16 和 Valkey 8，两个 YLReader 自有镜像：App（Go+Vue）和 Sandbox Worker（默认两实例）。初始化是一次性容器，非新业务依赖。只面向新卷：不得将 v1 数据库、Redis、卷或备份改挂到本配方中。

1. 用独立项目名和私有 env 文件。现行安装配置模板为 release/v2/install/payload/env.example，正式安装按同目录 INSTALL.md/向导操作；不要将公开安装包的配置或网络层直接叠加到根目录历史模型。校验镜像 ID/digest、平台、TLS 和封闭网络 CIDR，不运行隐式 build/pull。保留现有环境及其备份。
2. App 容器必须从可信 TLS 起步：fullchain.pem、key.pem 和用于健康检查的 ca.pem 放在专属只读路径。公钥证书应含浏览器访问 SAN 及探针使用的 127.0.0.1 SAN；私钥只让 App 的 10001 用户可读，生产不要照搬一次性测试的文件权限。主应用不从任意 X-Forwarded-* 获得 TLS 或主体，固定 Origin/Host，仅在本机发布。受控可信反代环境须另行验收，不应通过关闭 TLS/Cookie/CSRF 取得可达。
3. PostgreSQL bootstrap 管理员只初始化两个受限产品角色。migrator 专门维护有序账本，App 以不同角色只读验证并正常操作产品表；不要将 bootstrap 或 migrator 凭据提供给 Worker。Valkey 与 PG 均无宿主端口，禁止由于 AOF/noeviction 闸门失败回退到不安全内存准入。
4. 执行 compose config --quiet 后用 --no-build --pull never 启动并检查 HTTPS readiness，核对真实 App、迁移、缓存和两独立 Worker，而不是只看容器运行状态。C 候选使用封闭内部网络；产品真实书源外联策略必须独立核定，不能将“本机合成书源”理解为已验外联。
5. 停止和清理命令必须带唯一项目名。测试卷可按本轮授权清理；产品卷及旧数据不得用测试清除命令删除。候选镜像不是正式仓库制品。

离线构建分离编译与封装：复用阶段 B 通过的 Vue dist 及冻结 nginx 外的本机 Node/npm，使用冻结 Go 以 CGO_ENABLED=0 构建 cmd/server、cmd/migrator、cmd/sandboxworker。App scratch 上下文仅包含 yreader、migrator、dist/ 和来自已核验本地基础镜像的系统 CA；Worker scratch 上下文仅包含 worker。分别使用 scripts/release/Dockerfile.v2.app 与 scripts/release/Dockerfile.v2.worker，以 --network=none --pull=false 构建并记录真实镜像 ID。缓存中没有的材料不尝试联网获得。

## R2：缓存故障与恢复边界

v2 生产准入要求 Valkey AOF + appendfsync always、noeviction，正文等普通缓存有 TTL，缓存写失败不授权抓取绕过准入。域名状态与源租约分别维护同到期点的见证；读到部分缺失或不一致，则锁闭本实例的准入与 readiness。进程恢复、原有效租约从 AOF 恢复，不是重建租约；常规重启后只有原 token 能释放，迟到 token 不扩大准入。若同一状态及其全部见证同时消失，或整套 AOF 回滚到一致的旧切面，候选不声称能识别一切不可观测的损坏；禁止在这类故障后仅因 PING 成功而人工宣布就绪。

缺失、隔离态或身份不符时不得 FLUSH、重置绑定、抢先清理活跃租约或在有用户的普通实例上用空卷重新绑定。先停止新流量并排空旧 App/JobPool。保守等待取实际最大抓取/租约/作业时限的上界，不能只看单个租约 TTL；仍有未确认的作业须按任务合同保留证据并作人工裁定。不要自动把存疑任务重新入队。独立备用环境不得复用旧实例 UUID、会话、AOF 或 IPC。

未来 v2 恢复（D 待批准）：独占新 PostgreSQL 实例及新数据库 UUID，可信 migrator 在恢复完成前写入与目标指纹、恢复标识及空 Valkey 卷身份绑定的 restore_pending，不以已有用户数、普通环境变量或可配置 URL 当作恢复授权。恢复包及目标校验通过、旧会话和准入租约不导入、后台任务明确分流、排空条件满足后，受限 bootstrap 在同一恢复状态机下创建新身份并读回，再转换至 ready。中途失败保持闭锁与幂等可验，不能撤销旧实例或继续处理旧世代。现有运行入口对有用户的数据库+空缓存实际拒绝；本轮只保留恢复合同，不执行恢复、不开放恢复例外。

## R2：书源出口与上传

远程源导入专用读取 32 MiB，和普通抓取共享同一已校验传输、重定向和域准入，普通 16 MiB 不变。超限失败在解析和写库前返回 413；原 5000 条、dry_run 和账户隔离不变。闭网验证采用明确标示的本机夹具和真实 API/PG 对照，不能据此授予实际互联网书源可达资格。

当前 App edge 无伪装转发且 DB/Valkey 在 internal 网络，独立 Worker 无网络。可部署外联须为 App 单独提供批准的出口，不给 PG/Valkey/Worker 新路径：接入时核验 App 默认路由、可信解析与每次 DNS/IP/重定向校验、HTTPS TLS、目的地址与端口策略，以及禁止借代理绕过应用校验。候选不隐式打开互联网出口；现场外站验证留明确后续授权。无已核定出口的部署不得宣称支持真实外部书源。

100 MiB 为本地上传 HTTP 上限，TXT 仍有其 64 MiB 解析上限。v2 暂存一次只接纳一个上传，忙时返回 503/import_busy 及 Retry-After，表示本次导入未开始。读取阶段有5分钟上限，取消、失败与成功均释放暂存及槽位。99 MiB 左右的合法 EPUB 使用独占暂存，独立单条目解压与总预算保持原值。

现行唯一出口叠加文件为 release/v2/install/payload/compose.source-egress.yaml，仅与同目录的统一安装 Compose 链及其配置模式配套使用，不叠加到根目录历史模型。正式 RC.4 的 App 专用 source_egress 默认启用，使用 gw_priority: 100 与 NAT；PG/Valkey 仍为私网，双 Worker 无网络。根目录历史模型依旧仅回环发布且自身不配置出口。任何环境实际出网、LAN/WAN 安全边界须依据正式安装说明与已授权测试核定；不改变现有受检 DNS/IP/重定向合同。


## R3：AOF 不完整尾部

部署明确设置 appendfsync always、no-appendfsync-on-rewrite no、aof-load-truncated no 和 noeviction。正常可读 AOF 恢复不变；检测到截断时 Valkey 不启动，App 不应绕过就绪/准入。先停止流量并封存损坏的独占 AOF、保留既有 PostgreSQL/作业状态，按已验证的恢复流程处置；不执行自动截尾、FLUSH、重建 marker 或误重放作业。

此项只收紧可观测截断，不识别完整但陈旧的一致快照回滚或所有成对见证同时消失。若有快照回退、磁盘/持久化故障或不明重启证据，暂停新流量，确认握手与未确认任务、排空有界在途工作，并用经批准的有身份的新目标处置；不能把 PING、正常 Docker 状态或 marker 存在当作储存世代证明。

R3 App 从 scratch 创建系统 CA 目录时，使用目录可遍历、普通证书只读的符号权限，不能用数字 0444 同时塑造父目录。非 root 10001 必须可遍历 /etc、/etc/ssl、/etc/ssl/certs 并读取 Docker 注入的 resolv.conf 和 CA 文件；不提升 UID、不关 TLS、不改受检地址策略。隔离环境仅使用独占网络的权威测试域，试验根证书只挂在试验 App。

v2 独占作业认领并不证明副作用是否成功。App 被非正常终止后不得按年龄自动重放或给出成功结论。超过对应 JobPool 实际执行预算加 2 分钟的缓冲时，拥有者通过现有作业状态接口（以及已有的缓存任务错误提示区）看见“结果尚未确认”和人工取消/核对提示。此提示只在输出投影，不写作业、不修改状态、认领、尝试次数或结果；取消原记录不能撤销先前已生效的副作用。当前预算为 full_cache/chapter_prefetch 60 分钟、toc_refresh 2 分钟、source_health 15 秒；未知类型不推定预算。其他账号依然无法获取该任务。
