# YLReader V2 安装与维护（Linux/amd64）

**v2.0.0-rc.3 安装预发行版（非 latest，不是 GA）。** 使用已发布 RC.2 的四个固定镜像及已验收 R1 安装执行文件。不是覆盖升级包；不要将它当作已发布 RC.2 资产，也不要用它替换正在使用的旧实例文件。

## 1. 全新安装：校验、配置、启动

准备 Linux/amd64、官方 Docker Engine 和支持 `gw_priority` 的 Docker Compose、Python 3、Bash、OpenSSL、unzip；在新安装主机先确认可信 LAN、磁盘、网络边界及不会与现有项目/地址/卷冲突。DEBIAN3 实测使用 Engine 29.10.2、Compose 5.8.1。其他环境请以实际预检结果为准。

将 RC.3 ZIP 与同目录的 `IMAGE-IDENTITIES.json`、`RELEASE-NOTES.md`、`SHA256SUMS` 放在一起，从可信渠道独立核对外部 SHA256SUMS 或 ZIP 摘要后，在同一有 Docker 管理权限的管理员 Bash 会话（创建配置与安装维持同一 UID）执行：

```bash
# 在四件资产所在目录的专用 Bash 会话执行；任一步失败立即停止
set -e
sha256sum -c SHA256SUMS
ZIP=$(realpath YLReader-v2.0.0-rc.3-linux-amd64-install.zip)
SHA=$(awk -v n="$(basename "$ZIP")" '$2 == n {print $1}' SHA256SUMS)
PROJECT=ylreader-v2-rc3
INSTALL_DIR=/opt/ylreader-v2-rc3/install
CONFIG=/opt/ylreader-v2-rc3-config/.env
# 必须使用新的空目录，不能覆盖已安装文件
umask 077
test ! -e "$INSTALL_DIR" && test ! -e "$CONFIG" || { echo "已有安装目录或私有配置，停止"; exit 1; }
mkdir -p "$(dirname "$INSTALL_DIR")" "$(dirname "$CONFIG")"
mkdir "$INSTALL_DIR"
unzip "$ZIP" -d "$INSTALL_DIR"
cd "$INSTALL_DIR"
sha256sum -c SHA256SUMS
install -m 600 env.example "$CONFIG"
```

将 `$CONFIG` 中空字段填写完整，保留四只镜像的准确 digest，不使用 latest 或 RC.3 镜像标签。首次安装可按 `IMAGE-IDENTITIES.json` 中 `images` 的四个固定引用执行官方 `docker pull --platform linux/amd64 <ref>`，或从可信离线归档导入并交给预检比对；以下命令仅供需要联网预备镜像的实际安装者执行：

```bash
python3 -c 'import json; print("\n".join(v["ref"] for v in json.load(open("IMAGE-IDENTITIES.json"))["images"].values()))' |
while IFS= read -r ref; do docker pull --platform linux/amd64 "$ref" || exit 1; done
```

所有账号 seed、数据库和 Valkey 密码各自随机且相互不同，至少24个 URL 安全字符；seed 满足至少8位并含大小写与数字。`YLREADER_HEADER_KEY` 是独立随机32字节的 Base64（如 `openssl rand -base64 32`）；仅在可信终端生成、保存，不在聊天或日志粘贴私有配置。TLS、归档密钥及 keyring 与程序目录分离、权限严格。

### 推荐：先局域网使用（默认书源出网开启）

- `YLREADER_V2_LAN_BIND_IP` 为宿主上明确选定的 RFC1918 IPv4；`YLREADER_V2_HTTPS_PORT` 为未占用端口；`YLREADER_V2_ORIGIN` 为相同 IP 或唯一解析到该 IP 的域名及 HTTPS 端口。端口443省略。仅回环发布用于就绪探针，不构成第二认证 Origin。
- `YLREADER_V2_TLS_DIR` 绝对路径含 `fullchain.pem`、`key.pem`、`ca.pem`。叶证书包含该 IP 或精确域名 SAN，以及内部探针 `127.0.0.1` IP SAN；客户端须信任 CA。目录仅向管理员与 App UID/GID 10001 开放（例如 root:10001、0750，key.pem 0640），私钥不可给组写/执行或其他人访问。不要关闭证书校验、使用 HTTP 登录或跳过 Origin。
- `YLREADER_V2_SUBNET`、`YLREADER_V2_PG_IP`、`YLREADER_V2_VALKEY_IP` 与 `YLREADER_V2_EGRESS_SUBNET` 均填写明确、互不冲突的私有网络参数；PG、Valkey 无宿主发布端口，双 Worker 无网络。
- 外部书源搜索默认启用，App 专用 NAT 网络 `source_egress`，默认路由采用 `gw_priority: 100`；无需手工额外 overlay。用户登录并导入合法书源后才主动搜索，不自动导入或抓取。若要完全关闭，明确设 `YLREADER_V2_SOURCE_MODE=disabled` 并删除 EGRESS_SUBNET 行。
- 如没有公网转发计划，明确加入 `YLREADER_V2_ACCESS_MODE=lan-only`，删除全部四项 `YLREADER_V2_PUBLIC_*` 行。LAN 与出网两项仍开启。安装器 **默认 dual**，未选择 LAN-only 时四项 PUBLIC 配置必须全部有效，不能留空；不会静默降级。
- 私有 IP 绑定不是来源 ACL。先核对 LAN 路由、防火墙、Docker direct routing，确认只允许所需入口；确实核验后才填写 `YLREADER_V2_LAN_BOUNDARY=confirmed`，不能将它视作自动检测。

### 可选：公网 IP + 路由器端口转发

默认 dual 模式支持两个独立 HTTPS 入口。若按此模式配置，在上述 LAN/出网配置基础上填写：

| 配置 | 含义 |
| --- | --- |
| `YLREADER_V2_PUBLIC_ORIGIN` | 公网 IPv4 + 外部 HTTPS 端口，如 `https://<public-ip>:24443` |
| `YLREADER_V2_PUBLIC_HOST_PORT` | 指定 LAN IP 的宿主转发目标端口，不能与 LAN HTTPS 端口相同 |
| `YLREADER_V2_PUBLIC_TLS_DIR` | 独立证书目录，叶证书含准确公网 IP SAN，信任链及权限符合要求 |
| `YLREADER_V2_PUBLIC_BOUNDARY` | 实际核对路由与隔离后才填写 `confirmed` |

由用户亲自配置路由器，将公网 TCP 外部端口**仅**转发到所选 LAN IP 上的 PUBLIC_HOST_PORT（容器内部 9443）；不要转发 LAN 登录入口、ops、数据库、Valkey 或 Worker。LAN 入口对应容器8443。两个 Origin 独立登录，Cookie 不跨 Origin。先核验真实外部客户端的证书及登录、阅读；安装器不会修改路由器、UPnP、NAT、防火墙或 Docker daemon，也不会承诺公网实际可用。当前真实公网入站尚未验证，保留 `WAN_E2E_NOT_RUN`。

### 启动与确认

```bash
cd "$INSTALL_DIR"
python3 preflight.py --project-name "$PROJECT" --env-file "$CONFIG" --archive "$ZIP" --sha256 "$SHA" --check-loaded
YLREADER_INSTALL_SHA256="$SHA" bash install-fresh.sh "$PROJECT" "$CONFIG" "$ZIP"
bash maintain.sh "$PROJECT" "$CONFIG" status
```

预检拒绝已存在项目、未知资源、无效证书或不匹配镜像；错误时不要删除已有数据、反复初始化、清数据库锁或使用其他项目名绕过冲突。使用配置中的 HTTPS Origin 登录，首次 seed 只用于初始化；之后改密码/用户名保存在 PostgreSQL，不要抄回 `.env`。书架、阅读进度、书签、书源及账号等持久化；封面缓存独立且可重建。五个常驻服务均 `restart: unless-stopped`；迁移、权限初始化是一次性任务，不需要自动重启。安装完成后使用实际证书验证 `/readyz`，再登录、导入书源、搜索及阅读。未进行整机冷启动、实际公网入站或全书源资格验收。

## 2. 统一维护入口（同一项目、私有配置和有序 Compose 链）

始终从本版本同一固定解包目录操作，不临时拼 overlay，不更换配置路径或项目名：

```bash
cd "$INSTALL_DIR"
bash maintain.sh "$PROJECT" "$CONFIG" status
# App-only 操作，需要时选用一条：
bash maintain.sh "$PROJECT" "$CONFIG" stop-app
bash maintain.sh "$PROJECT" "$CONFIG" start-app
bash maintain.sh "$PROJECT" "$CONFIG" recreate-app
```

此入口验证安装时 Compose 链与 App 配置哈希，只维护 App，不重复迁移、不拉取/构建、不重建 PG、Valkey、Worker。不能用来改变网络模式或升级旧版；如需停止整个本实例，先确认项目和数据、停写并排空任务，使用同一 `compose-chain.sh`（见下方卸载的括号子 shell）执行 `c stop`。日常 App 启停使用上面的维护入口。

## 3. 已有实例的升级、备份和恢复

**镜像运行时仍是 RC.2，RC.3 升级的是安装网络和运维交付。** 已验收 R1 实例无需重复部署或换镜像，也无需复制本 ZIP 覆盖现有程序目录。公开 RC.2、私有 fix、旧 F6/COVER 现场的实际配置链与 RC.3 安装包可能不同，不能拿 `install-fresh.sh` 直接覆盖。没有经 RC.3 安装包验收的一键原地升级；既有实例采用保留旧项目的配对备份及独立恢复路径：

1. 从旧版安装目录确认实际固定镜像、项目名、全部有序 Compose 文件、卷和数据库实例身份、配置与证书；停止新写入，排空在途工作，并停止使用该数据库与书库卷的所有 App。
2. **使用旧版匹配的维护/备份入口**，按 `BACKUP-RECOVERY.md` 中的实际 `/backup v2-id`、`v2-library-seal`、`v2-create`、`v2-inspect` 生成加密 Format 2 应用归档和同切面的独立书库副本/清单，保管32字节归档密钥与书源 keyring。默认4 GiB 明文/分段暂存预算，不是完整书库容量。未经认证读回或容量不足，停在旧版，恢复原服务。
3. 按该文档的恢复步骤建立新项目、新配置、新网络、新目标 PG/Valkey/Worker 与独立书库，迁移目标但**不要启动 App 或执行 seed 初始化**。新配置可使用本包 `compose-chain.sh` 的持久模式选择；不能直接运行会启动 App 的 `install-fresh.sh` 作为恢复入口。从版本匹配的维护环境执行 `/backup v2-restore`，以明确目标 DB UUID、独立书库身份和 Valkey run_id 完成恢复；恢复环境的最小权限、密钥挂载、容量和依赖必须先核定。保持目标不对公网开放。
4. 独立核验数据、对象摘要、用户名/密码、书架、进度、书签、合法搜索以及 HTTPS 就绪，确认目标非 pending 后才能切换入口。保持原项目/配置/卷及独立备份不动。若恢复、账号、数据或网络异常，保持目标隔离、继续原服务；回执不明不自动重试，不直接切换旧卷。新写入后旧切面不能视为无损回退。

这是沿用已经存在的 Format 2 版本化备份/恢复和迁移原则，不是RC.3 已取得所有旧版/现场原地升级资格；实际旧版切换仍须逐实例独立验证。历史 App-only 工具只针对其明确合格的版本及 Compose 链，不拿来改变安装网络。V1/Format 1 不直接兼容。

## 4. 卸载：默认保留全部数据

先完成项目身份核对与备份、停写排空。仅在确定要移除该实例的容器和项目网络、并保留卷与私有配置时，运行：

```bash
cd "$INSTALL_DIR"
bash maintain.sh "$PROJECT" "$CONFIG" status
(
  set -e
  source ./compose-chain.sh
  chain_init "$PROJECT" "$CONFIG"
  c down
)
```

这是同一配置链上的官方 Compose 卸载，**不加 `--volumes`、不执行 prune、不删除私有配置、证书、备份或原始卷**。卸载不同于日常停止；重建保留数据须事先验证恢复/维护计划，不能用会拒绝现有卷的 `install-fresh.sh` 强行重新初始化。如果确实要永久清除数据，须另行逐卷确认和备份，本包没有自动删除入口。

## 5. 资格边界

冻结 R1 已通过独立隔离新装、LAN 登录/阅读、账号持久性、分阶段维护及 App 停启/重建网关持久性。EGRESS-SMOKE-01（单书源）实测速读谷指定书名精确命中，642章目录及非缓存正文通过；不是全书源或完整 G3 安全矩阵通过。RC.3 安装发行版只修订交付文档，镜像、安装脚本、Compose、配置模板、备份恢复合同逐字节继承 R1。真实公网入站、冷启动及通用原地升级未验证；非 GA；限定预发行资格不等于真实公网入站或旧实例通用升级资格。
