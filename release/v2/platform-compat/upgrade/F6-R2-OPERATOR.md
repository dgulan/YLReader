# F6 R2 本地维护资格（不是公开版）
仅用于已经按 F6 R1 验收的 F6 双 HTTPS、App-only 出网形态，不适用于 F5 或 RC.1。不改现场路由、防火墙、证书、Watchtower、Worker、PG 或 Valkey。外审和项目方启动指令之前不要在现场运行。

从当前 App 的 Compose 标签 `com.docker.compose.project.config_files` 读取全套配置的原顺序，**包括**已生效的 F6 App overlay；以旧实例准确 UUID 和现有双 HTTPS 配置填写 config.example.json。使用新独占目标项目、子网、端口及私有状态目录；保留过去的备份及失败目标。与 F6 相比不做数据库权限变更，原 `users.username` 精确列授权必须存在；不接受 role 或表级 UPDATE。

核验 ZIP 字节数、SHA256 及成员，使用随包 extract_install.py，核对 APP-ARCHIVE-IDENTITY.json 对应的 App tar。按 `plan → backup → restore → upgrade` 运行同一个解包入口；写入步骤必须指定实例 UUID 并确认维护窗口。请勿跳过独立恢复验证。升级后关闭旧浏览器/PWA 窗口，重新打开并核对 App 版本；不要清理站点数据。出现不确定创建结果时，应先刷新用户列表，不要重试创建。

使用同一份配置与状态执行 `rollback`，只恢复准确 F6 App，不撤销原有用户名列授权、不回写旧数据库、不清除业务数据。若业务快照、入口身份或权限不符合工具限定条件，按报告停止，不人工删除卷或重置权限。凭据仅放权限 0600 的见证文件，不复制到复审材料。
