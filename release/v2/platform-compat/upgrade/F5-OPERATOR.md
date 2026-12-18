# F6 R1：仅供独立外审的 F5 双 HTTPS 升级候选

适用：冻结 F5 镜像，已有双 HTTPS（LAN 8443、独立公网入口 9443）及 App-only egress。保留完整实际 Compose 叠层、原证书和信任链、Watchtower 排除及原迁移服务。此工具拒绝 LAN-only、其他版本及旧恢复目标。不要拼接示例路径代替容器标签给出的实际有序路径。LAN-only 要用另行验证的流程；不要为了通过此工具临时打开公网。

未经独立外审及项目方现场授权，不得执行现场操作。若现场另行批准，先由项目方在路由设备关闭 WAN 转发及安排维护窗口，核对 LAN 可达；工具不写路由、证书或防火墙。公网侧就绪检测连接原 Docker 私网绑定，保留原公网 URL、Host/Origin 和 TLS IP SAN 校验，不依赖公网转发。这个检查不验证外网链路。原 WAN 入口在现场后续窗口另验，不可关闭 TLS 校验。

1. 使用独立发布的 ZIP 大小及 SHA256 校验全包；用已核验的 `extract_install.py` 解包到新的管理员专属 0700 目录。保留已有失败目标。Bootstrap 0644，其余文件 0600。先把 F6 App tar 放到管理员专属路径，核对相邻身份 JSON（SHA256、字节数、OCI）；程序不拉取或构建镜像。冻结 F5 本地标签必须仍可核验。
2. 在可信终端按 `config.example.json` 建立 0600 配置和新的 0700 state。复制源 App 容器标签 `com.docker.compose.project.config_files` 的实际有序路径，不复制或发送证书私钥、真实用户凭据。业务见证沿用 `BACKUP-RECOVERY.md` v2 JSON 格式，由项目方本地填入同一 UUID 的账号、实际非空书库样本、近期有效 LAN 会话。文件必须 0600。恢复目标必须是新独立项目/网段/回环端口。
3. 先运行 `sudo python3 upgrade.py --config <配置> plan`；确认 UUID、两个 HTTPS 检查、数据库实例与活动任务 0。后续写入命令均加 `--confirm <plan核验的源UUID> --confirm-downtime`。依序执行 `backup`、`restore`、`upgrade`。从 backup 起原 App 停止以保留一致切面；其他服务保持不动。保护备份及配对书库，独立恢复不覆盖现有数据。续接前执行 `status`。
4. 升级只添加私有 App 镜像叠层。一次性 F6 migrator 仅授予 `ylreader_app UPDATE(users.username)`，不改 Schema、不升级持久 migrate 服务、不授予角色列或表级更新。应长期保留原实例备份及叠层。不会替换证书、修改 Origin 或开启 WAN。
5. 停机前后或授权后中断，可在核对 `status` 后用相同配置重跑 `upgrade` 或执行 `rollback`。若仍在备份/恢复阶段且要先恢复服务，用 `recover-source` 启动原 F5；该切面随即作废，另选新恢复目标。未知镜像、挂载、ACL、活动任务或数据差异停止，不覆盖或删除。计划性演练可使用 `upgrade --checkpoint stopped` 和 `upgrade --checkpoint authorized`；均为有意维持停机的真实阶段，不用于日常安装。
6. 回退停止 F6、撤销本次列授权、以原 Compose 文件链启动原 F5。已改用户名、修改过的密码及数据不回退。有改名或改密时，先在可信终端更新同一见证 UUID 的现用用户名/密码，不改变 UUID 或其他指向，确保双入口回退登录可核验。F5 使用系统字体；F6 的本机 IndexedDB Blob 不写回旧 LocalStorage。F5 期间的字体选择不自动覆盖已存 F6 Blob；重新启用 F6 时可手动更换/移除。
7. 现场独立外审结案前不恢复公网转发。现场 iPhone Safari/PWA、真实证书续期、2/4GiB 容量和群晖资格不在本包验证范围内。
