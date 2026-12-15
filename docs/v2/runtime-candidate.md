# v2 统一运行候选（不是正式安装包）

使用 compose.v2.yaml；保留原 docker-compose.prod.yml 与以前的业务卷。独立 PostgreSQL 16 和 Valkey 8，两个 YLReader 自有镜像：App（Go+Vue）和 Sandbox Worker（默认两实例）。初始化是一次性容器，非新业务依赖。只面向新卷：不得将 v1 数据库、Redis、卷或备份改挂到本配方中。

1. 用独立项目名和私有 env 文件。将 deploy/v2/.env.example 复制到新位置并填写。校验镜像 ID/digest、平台、TLS 和封闭网络 CIDR，不运行隐式 build/pull。保留现有环境及其备份。
2. App 容器必须从可信 TLS 起步：fullchain.pem、key.pem 和用于健康检查的 ca.pem 放在专属只读路径。公钥证书应含浏览器访问 SAN 及探针使用的 127.0.0.1 SAN；私钥只让 App 的 10001 用户可读，生产不要照搬一次性测试的文件权限。主应用不从任意 X-Forwarded-* 获得 TLS 或主体，固定 Origin/Host，仅在本机发布。受控可信反代环境须另行验收，不应通过关闭 TLS/Cookie/CSRF 取得可达。
3. PostgreSQL bootstrap 管理员只初始化两个受限产品角色。migrator 专门维护有序账本，App 以不同角色只读验证并正常操作产品表；不要将 bootstrap 或 migrator 凭据提供给 Worker。Valkey 与 PG 均无宿主端口，禁止由于 AOF/noeviction 闸门失败回退到不安全内存准入。
4. 执行 compose config --quiet 后用 --no-build --pull never 启动并检查 HTTPS readiness，核对真实 App、迁移、缓存和两独立 Worker，而不是只看容器运行状态。C 候选使用封闭内部网络；产品真实书源外联策略必须独立核定，不能将“本机合成书源”理解为已验外联。
5. 停止和清理命令必须带唯一项目名。测试卷可按本轮授权清理；产品卷及旧数据不得用测试清除命令删除。候选镜像不是正式仓库制品。

离线构建分离编译与封装：复用阶段 B 通过的 Vue dist 及冻结 nginx 外的本机 Node/npm，使用冻结 Go 以 CGO_ENABLED=0 构建 cmd/server、cmd/migrator、cmd/sandboxworker。App scratch 上下文仅包含 yreader、migrator、dist/ 和来自已核验本地基础镜像的系统 CA；Worker scratch 上下文仅包含 worker。分别使用 deploy/v2/Dockerfile.app / Dockerfile.worker，以 --network=none --pull=false 构建并记录真实镜像 ID。缓存中没有的材料不尝试联网获得。
