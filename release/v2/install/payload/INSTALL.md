# YLReader V2 默认网络安装候选（Linux/amd64）

**仅供独立复审和已获准的隔离验收。不是公开 RC.2 资产，不是升级包，不是现场安装建议。**

## 准备

核对独立取得的 SHA-256 后，用 `unzip` 解压到新的固定目录，执行 `sha256sum -c SHA256SUMS`。安装、预检和维护从这一个目录执行，配置和证书全部放在目录外。以管理员身份在测试节点使用官方 Docker Linux Engine/Compose，并提前备齐 IMAGE-IDENTITIES.json 固定的四只 linux/amd64 镜像；不使用 latest。预检按实际 Compose 渲染检查 `gw_priority`；不认识该字段的 Compose 不得安装。

复制 env.example 到独立的 .env（归当前操作者所有，权限 0600）。填齐镜像、不同的随机秘密、可信证书和互不冲突的网段；默认模式不要留下任何空字段。请勿复用真实账号、历史项目名、卷、数据库或配置。样例中的名称不代表实际网络地址。

## 配置默认的三项功能

- **LAN HTTPS**：设 `YLREADER_V2_LAN_BIND_IP` 为本机可信 LAN 上明确选择的 RFC1918 IPv4。设 HTTPS 宿主端口和规范 Origin。Origin 可填该 IPv4 或唯一解析至该地址的已配置 LAN 域名；443 省略端口号。证书须包含所用 IP 或精确 DNS SAN，以及内部探针的 127.0.0.1 IP SAN。证书目录含 fullchain.pem、key.pem、ca.pem，客户端必须信任相应 CA。回环发布用于本机就绪，不是任意第二个认证 Origin。LAN 域名只做了静态验证，未获得真实客户端资格。
- **书源搜索出网**：默认由 App 独享有 NAT 的 source_egress 桥接网络；填写独立的 `YLREADER_V2_EGRESS_SUBNET`。只有登录后导入合法书源并主动搜索才会发起书源请求。本候选不会自动导入或抓取。PG、Valkey、双 Worker、原 Fetcher 安全规则不变。
- **公网 HTTPS 阅读**：默认使用冻结 App 的独立监听（模式 D，容器 9443）。填写规范 `YLREADER_V2_PUBLIC_ORIGIN`（公网 IPv4 和**外部**端口），`YLREADER_V2_PUBLIC_HOST_PORT`（所选 LAN IP 上的**转发目标**，不得与 LAN 入口同端口），以及独立的 `YLREADER_V2_PUBLIC_TLS_DIR`（fullchain.pem、key.pem、ca.pem，服务证书包含精确公网 IP SAN，并被实际外部客户端信任）。外部端口、目标端口和容器端口不是同一个概念。两份 TLS 目录及文件只能向必要的 App UID/GID 10001 和管理员开放，key.pem 不可给组写/执行或其他人访问。不得跳过证书检查、使用 HTTP 登录或放宽 Host/Origin。
- **确认网络边界后才安装**：绑定私有 IPv4 不等于来源 ACL。必须先确认 LAN 路由、防火墙以及 Docker direct routing 不会暴露其他入口，同时确认公网只映射到单一 App HTTPS 目标，不能转发 LAN 登录入口、ops、PG、Valkey 或 Worker。只有在这些检查完成后才分别填 `YLREADER_V2_LAN_BOUNDARY=confirmed` 和 `YLREADER_V2_PUBLIC_BOUNDARY=confirmed`。这是操作者见证，不是自动证明。安装器不新增或修改路由器、UPnP、NAT、防火墙、Docker daemon。无可信边界则不安装。
- **显式替代方案**：无公网条件时设 `YLREADER_V2_ACCESS_MODE=lan-only`，删除全部四项 PUBLIC 配置；LAN 和书源出网仍默认开启。若选择关闭出网，设 `YLREADER_V2_SOURCE_MODE=disabled`，删除 EGRESS_SUBNET。两选项独立。公网配置缺项、重复、矛盾或证书不明均拒绝，不会静默降级。新配置不再接受临时 `--source-egress` CLI 开关。

## 使用同一配置链

```bash
python3 preflight.py --project-name ylr-netdefault-lab --env-file "$CONFIG" --archive "$ZIP" --sha256 "$SHA" --check-loaded
YLREADER_INSTALL_SHA256="$SHA" bash install-fresh.sh ylr-netdefault-lab "$CONFIG" "$ZIP"
bash maintain.sh ylr-netdefault-lab "$CONFIG" status
```

CONFIG 与 ZIP 使用实际绝对路径；SHA 为独立核验的完整摘要。不要手动加 Compose 覆写，也不要更改项目或配置目录名称。维护入口通过 Compose 文件链及 App config hash 读回固定原项目，支持 `stop-app`、`start-app`、`recreate-app`；只处理 App，不重新运行迁移，不执行 pull/build，不操作 PG、Valkey、Worker。**不能用它改变既有项目模式**；关闭出网验证使用另一个独占新项目。改变现场模式、升级和迁移需要另行资格与授权。LAN 和公网分别登录；Cookie 和浏览器缓存不跨 Origin 共享。

仍未验证最终包真实 LAN、书源 HTTPS 及重启重建、隔离 WAN NAT、公网端到端；不得对外宣称可投用。详细门禁见私有复审。
