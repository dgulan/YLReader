# v2 浏览器切换与消费方边界（候选）

Vue 主入口改走 Cookie，正式 v1 Web Storage 的旧令牌只删除、不读取。私有封面、正文、导出和流式客户端继续统一经过同源请求，不把会话值传入导航 URL。API 的账号与已知设备 UUID 是附加护栏，不是授权凭据；非秘密设备 ID 由登录／me 的独立响应头提供。普通网络异常不等于注销，未知注销只可通过已知目标重试，应用不擅自恢复该请求。原业务 CAS 的 409 不作为认证失败。Safari 实机及跨版本长时测试等仍需独立 D 验收。

## 仓内消费者

| 消费者 | 本候选处理 |
|---|---|
| Vue 登录／路由／设置／书架／阅读／流式／书源导出 | 使用同源 Cookie 及统一账号/设备、CSRF 护栏；导出原有受保护 JSON + Blob 链保留原始数字与取消边界；PWA 不缓存 API/private/no-store。 |
| scripts/verify-v2-browser-session.py | v2 独占测试专用；只允许回环 TLS、显式 CA，不代理、不跟随重定向，使用合成专用账号。 |
| scripts/verify-stage3-reading.py、verify-stage3-worker-reading.py、verify-backup-db.py、verify-frontend-image.py、verify-web-proxy.py 及 WebKit 原型 | v1 历史见证／旧部署合同，保留原件；不能对 v2 直接运行或把其结果作为新证据。v2 实际运行与 Worker/制品验证另按 C 的正式范围；备份恢复仍留 D。 |
| backend/internal/backup/behavior_http.go 与关联 v1 恢复见证 | v1 保留；v2 恢复动作/会话失效与专属见证留 D；尚未实现，不混用新旧 Schema。 |
| migrator schema-v2 / server --browser-v2 | 显式 v2；新产品运行不得以 v1 启动方式绕过门禁。直接 TLS 回环实测不代表 C 容器/可信代理。外部实际客户端要求仍未知，不承诺旧 Bearer/refresh。 |

旧 v1 token 轮换相关断言的原样文件随 R1 证据包保存，稳定祖先可再次读回。与当前 v2 相关的取消、未知回执、旧会话写入、数据隔离及数字原样导出使用 v2 新夹具持续跑。不会将旧协议不适用等同其历史风险全部关闭。
