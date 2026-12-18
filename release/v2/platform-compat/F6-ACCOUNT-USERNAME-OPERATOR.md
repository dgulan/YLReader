# F6 候选：用户名启用、恢复与回退
状态：本地候选，仅供独立外审，不是现场发布或升级授权。

- 改名入口位于「设置 → 账号与安全 → 修改用户名」。管理员和普通用户只可改自己的用户名，需当前密码。格式与创建普通用户一致，沿用 PostgreSQL 大小写不敏感唯一索引；不能仅改大小写。改名事务不改 UUID、角色、密码摘要或业务行；同一事务撤销该账号所有设备会话。修改后的用户名用于所有入口；旧用户名不可认证。
- F5 的最小权限不含更新 username。F6 不改基准 SQL、迁移账本、表、约束、触发器或备份格式。由部署管理员在已验证配对备份之后，按既有 Compose 文件链使用实际 F6 镜像和原 migrator 环境，先停止 **该项目 App**；这会短暂停止服务且释放运行期共享维护锁。不要停止其他项目或重建 PG/Valkey/Worker。
- 需要从确切的待升级实例读取已核对 UUID。使用现有 Compose 的完整前缀（同一项目、完整文件链及正确 env），运行下列命令。不要把示例 UUID 字段照抄，且不要把包含密码的 Compose 渲染输出发到聊天。
  1. `... stop app`
  2. `... run --rm --no-deps --pull never migrate schema-v2 username-acl-enable --instance=<已核验UUID> --production-confirm-db=ylreader_v2`
  3. 回读应为 `enabled=true` 且 UUID 一致；F6 App 启动后核对两入口和业务数据。`... up -d --no-deps --no-build --pull never --wait app`
- 身份不符、维护锁争用或权限不足须停止。不可临时用数据库超级用户绕过。用户入口在缺少列授权时保持拒绝，现有产品不需要因此停机；启用前不要承诺改名可用。
- 恢复目标仍须遵守 Format 2 新数据库和独立配套书库合同；账号与新用户名随应用备份恢复，旧会话不恢复。列授权属于部署能力，不随备份迁移；需要使用改名时在目标上重新核对 UUID 并授权。
- 回退时先停 F6 App；如不保留改名能力，仍使用 F6 migrator 在同一个 UUID 上执行上述命令的 `username-acl-disable` 变体。回到准确的 F5 App 镜像及原 Compose 文件链。已经成功改过的用户名、密码、UUID 及数据保留；不会自动写回旧用户名。F5 正常使用新用户名登录，但没有改名入口。
- 前端自定义字体只绑定当前浏览器来源及用户 UUID，迁移到 IndexedDB Blob 后不会在 F5 的旧 LocalStorage 字体读取路径中出现；回退到 F5 仍可用系统字体。不要为回退而在 LocalStorage 中写入大字体；重回 F6 会从相同来源的 IndexedDB 恢复该字体。
