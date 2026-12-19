# YLReader v2.0.0-rc.2 修正版安装（独立测试候选）

只适用于 Linux/amd64 **全新安装**。继续运行现有的 18443 实例；不要在其 Compose 工程、数据库、卷或 TLS 目录上运行本候选。此分支不替换已发布的 RC.2。原有四个固定镜像不变。

1. 下载本目录的 `YLReader-RC2-LOCAL-INSTALL-FIX-CANDIDATE.zip` 和 `SHA256SUMS` 到同一个新目录。只使用本目录的校验清单，不要混用原 Release 的清单。
2. 在下载目录校验并解包：
   ```sh
   ASSET_DIR="$(pwd -P)"
   ZIP="$ASSET_DIR/YLReader-RC2-LOCAL-INSTALL-FIX-CANDIDATE.zip"
   sha256sum -c "$ASSET_DIR/SHA256SUMS" &&
     mkdir rc2-fix-install &&
     unzip -q "$ZIP" -d rc2-fix-install &&
     cd rc2-fix-install &&
     sha256sum -c SHA256SUMS
   ```
3. 依包内 `INSTALL.md` 的配置与固定镜像要求准备环境。把 `env.example` 复制至包外新私有目录，例如 `/opt/ylreader-rc2-fix-cfg/.env`，权限 `0600`。在该文件设置未占用的独立子网、PG/Valkey 私网 IP、5 个不同的 URL 安全密码和独立头部密钥。与 18443 共用宿主时，可选空闲回环端口 18444，Origin 则用 `https://127.0.0.1:18444`。配置独立 TLS 目录，叶证书须匹配访问地址并包含 `127.0.0.1` IP SAN（探针），校验 CA 和私钥权限。运行 `chmod 0644 bootstrap-postgres.sh`；按包内指南拉取四个固定 Linux/amd64 镜像。
4. 设置 `CONFIG`，从解包目录运行首装入口（不要替换为一次性整套 `compose up`）：
   ```sh
   CONFIG=/opt/ylreader-rc2-fix-cfg/.env
   sha=$(awk '$2=="YLReader-RC2-LOCAL-INSTALL-FIX-CANDIDATE.zip" {print $1}' "$ASSET_DIR/SHA256SUMS")
   YLREADER_INSTALL_SHA256="$sha" bash install-fresh.sh ylreader-v2-rc2-fix "$CONFIG" "$ZIP"
   ```
5. 用配置对应的 CA 验证 `/readyz`，随后用初始管理员登录、改名，并重新用新用户名及原密码登录。旧用户名和旧会话应失效。`.env` 的 Seed 值只用于第一次建账号，不是当前密码。正常启停用同一项目及配置的 Compose `start` / `stop`，不要重新执行首装入口或手工重跑迁移。

实测：新包改名成功、旧会话被撤销，数据库仍无表级 UPDATE；五个常驻服务使用 `unless-stopped`，两项一次性初始化任务不自动重启。已验证测试 App 进程自动拉起；整机冷启动未验证。明确手动停止的容器不会被 `unless-stopped` 自动启动。不支持用本包原地修复或升级已有实例。
