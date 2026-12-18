# V2 A1 本地访问与健康探针合同

**仅独立复审，不是现场安装说明。** A2 必须用最终交付件实证原配置、Format 2、仅 App 升级和回退。此文件不更新现有安装编排，不授权发布或公网开放。

## 配置模型

- 主 TLS 入口维持原 YLREADER_V2_BIND / PORT、YLREADER_V2_ORIGIN、YLREADER_V2_TLS_CERT / KEY、YLREADER_V2_READY_CA 和 READY_URL。对所配置的全部 origin host 与 127.0.0.1 校验 SAN；证书链须由配置的主探针信任根验证。裸 IP 不允许短写/八进制/十六进制、无效端口或模糊 URL。DNS 使用规范小写 A-label；支持既有规范 IPv6 Host 语法，不扩展 IPv6 监听或公网资格。主监听默认仍是回环。
- 模式 S：YLREADER_V2_ADDITIONAL_ORIGINS 可逗号列额外精确 HTTPS origins，无空项或空格、最多八个（含主 origin）。例如原 LAN 入口 https://192.0.2.10:18443，所规划的额外入口 https://198.51.100.20:24443，外部端口独立于内部 PORT。两者使用覆盖全部 IP 及 127.0.0.1 的同一主证书。文中地址是保留示例，非现场值。
- 模式 D：可以设置完整的 YLREADER_V2_PUBLIC_ORIGIN、YLREADER_V2_PUBLIC_PORT、YLREADER_V2_PUBLIC_TLS_CERT、YLREADER_V2_PUBLIC_TLS_KEY；没有配置时不创建第二监听器，半配置拒绝。PUBLIC_PORT 是不同的内部端口，外部端口仍从 PUBLIC_ORIGIN 决定。PUBLIC_TLS_CA 未设置时用系统信任根；可显式指定其他信任根，仅用于受信私有或隔离假设。每个监听器有自己的证书、允许的 Host 和校验集合；重叠 origin 拒绝，无需依赖 IP 客户端发送 SNI。
- 入口都按真正 TLS、实际 Host + 外部端口选中唯一 origin。写入仍需既有 CSRF/Fetch Metadata 与等值 Origin 或原严格 Referer 回退、会话和账号 fence；另一个已配置 origin 也不能授权跨来源写。显式或隐式 443 是同一来源。非 TLS、绝对请求目标、未知 Host、歧义或重复配置拒绝。没有新增 CORS 或反代信任。忽略所有 Forwarded/X-Forwarded/X-Real-IP；LAN/WAN 的真实源地址可能被 Docker 折叠，未擅自信任代理。
- PG opaque session 不改。Cookie 仍为主机关联，与端口不同不是隔离边界。浏览器 origin 隔离本地 UI/PWA 存储，不隔离同一账号的数据库。改密、重置或停用后跨入口由同一 DB 拒绝旧会话，即使标签尚未得到 UI 事件。

## 双入口证书和登录预算

- 以受管理 bind 目录内完整有效的 cert/key 文件或稳定 symlink 组轮换，key 不允许 group 写/执行或 other 任意权限。已载入信任根固定，换根需要独立受控操作，不能把信任根漂移当热轮换。每 2 秒校验完整 key pair、链和 SAN；拒绝更新不卸载旧证书；保留的证书失效后真实握手拒绝。关闭 TLS session ticket 恢复以保证新握手经过当前有效证书，不改变既有连接和浏览器应用会话。两监听独立，不接受无效证书。未实际申请公网 IP 证书或验证运营商转发。
- 同一进程全局限流（突发 12、90 次/分钟、最多 4 个已解析、正在执行认证的登录；单次认证工作 8 秒 deadline，未完整读取的请求不占全局认证槽）；来源读取实际 RemoteAddr，持续 10/分钟、突发 6；账号经 PG 的同一 lower/trim 规则，突发 5、持续 5/分钟。来源和账号各上限 4096；未知键有共享小预算，不淘汰活跃受罚键或清空映射。账号拒绝不延长获取下一次信用的时刻。密码校验已有 service 层 semaphore 保留。状态不落库，重启不声称保留预算；大量不同用户的持续压力仍会争用全局预算，不宣称抗任意洪泛。两入口共享必要安全预算，不根据 HTTP Host 区分网络信任。
- 401 不区分用户不存在、错误或停用；429 可重试；403 核对地址；503 为服务不可用。不回显用户名、token、原始 header、TLS 密钥或内部错误。前端既有诊断保留。

## 探针矩阵

| 入口 | 返回 / 证据 |
|---|---|
| R3 源 App 原 HTTPS | 原健康响应详见 R3 receipts。旧验证器接受真实四项组件状态。 |
| R4 配置的主/次应用入口 | 真实依赖同样评估；成功 HTTP 200/status=ok，失败 HTTP 503/status=degraded。公开 checks 总为空对象，只为保持已冻结 OpenAPI 的 required shape；不提供组件名。 |
| R4 主 listener 的 App 容器内 HTTPS 127.0.0.1 内端口，GET /readyz | 只对真实 source 和 local TCP 都为 127.0.0.1、Host/路径匹配且主监听器启用内部 probe 时返回 postgres、redis、schema、sandbox 四项。仍要求信任根/SAN TLS 验证。现有 /yreader --v2-ready-probe 严查四项有且均为 ok，不直接连接公网。 |
| 外部伪称回环、次监听器、未配置 Host | 不赋予明细；未知入口拒绝。Do not put app operations listener on real interfaces; v2 ops remains loopback. |
| R3 upgrade.py 对新 App 的旧调用 | 不相容且必须拒绝；空 checks 不能证明组件健康。A2 需要实际内部 probe、外部 aggregate 及授权业务见证三方对账，不能删除四项断言、伪造响应或放宽 TLS。 |

数据库维护租约丢失仍按原契约停止 App；恢复 PG 后须依有效运行策略恢复 App，并重新验证，不能声称自动重连绕过保护。Worker/Valkey 恢复读回与受信回环四项同时满足才可报告正常。没有改动 R3 工具、数据库 Schema、依赖锁、备份格式、Worker 或出网配置。仅待独立外审。
