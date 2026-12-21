# v2 Schema 与浏览器会话候选接口

这份文档说明阶段 B 可本机运行的候选，不是新的正式 OpenAPI 冻结。v1 API 文件及 v1 migration 001 不改，不合并 002。暂不支持 v1 数据迁移、混跑或降级。

- v2 安装：管理员仅负责专用空数据库和两个角色；数据库 owner 是非特权 ylreader_migrator，应用是独立 ylreader_app。只授予实际表操作，应用无 DDL、账本或身份写权限。移除 PUBLIC 的临时/CREATE 权限。运行候选 migrator schema-v2 up 后，候选 server --browser-v2 只在本地 HTTPS 环境验证。旧 v1 作业入口保持原样，v2 HTTP 不接受 bearer，不支持 refresh，不建议将两种入口用于同一个库。
- 追加迁移唯一来源为嵌入、有序、带名称和 SHA256 的序列。当前只包含真实 v2 baseline；未来增量夹具仅在测试。锁等待5秒、单语句45秒、总2分钟；锁内重读，错误整次回滚。未知非空目标及 v1 迁移账本拒绝；app 启动只读确认新账本、业务投影和 restore_pending 状态。此候选不定义真实备份恢复。
- GET /api/v1/auth/me 仅取当前公开账号。POST /api/v1/auth/login 接受 username、password 和可选 remember（缺省 false），成功返回公开账号而非令牌。服务端 24 小时临时，持久默认30天（配置1–90天），绝对过期且不会滑动。GET /api/v1/auth/sessions 以 after UUID 分页返回本账号设备会话公开元数据。DELETE /api/v1/auth/sessions 或 /sessions/{id} 为当前账号全部/指定撤销。POST /api/v1/auth/logout 为当前 cookie 注销，可重复。Referer 仅在 Origin 缺席时作为严格的同源后备。
- Secure、HttpOnly、SameSite=Lax、Path=/ 的 __Host-ylreader_sid 不发给前端 JS，不设 Domain。B 的 HTTPS 直接终止于 Go；不信任客户端转发标头，C 合格的可信反代拓扑尚未接入。所有写入含预登录必须同源并带 X-YLReader-CSRF: 1。已确认凭据有效但请求 owner 与 cookie 不同，返回 409 session_account_changed；此值不等同业务版本冲突。除用于探测当前账号的 /auth/me 外，已认证请求需要 X-YLReader-Account（非秘密），防止跨标签在更换 cookie 后继续处理旧账号状态。出站的在途请求以入站认证快照为界，不承诺撤回已发送流或字节。
- 密码变更与禁用同步撤销会话，登录在验证密码后对账号加锁并重查。会话数据库仅存摘要；列表无凭据。旧 bearer 消费的仓内见证/脚本还没有 v2 产品迁移。实际支持模式、非认证 OpenAPI 全差异、Trusted Proxy、真实 Safari 及 v2 恢复不在本候选的通过范围。
- 浏览器传输模块可从 me 确认内存身份、不持久保存凭据、区分 401、业务409及会话409、保留普通网络故障和未知注销回执。该模块尚未切换 Vue 登录/路由、PWA 和现有读取/上传/流式消费端；不能把模块测试或独立后端启动解释为 B_READY。
