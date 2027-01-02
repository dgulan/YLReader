#!/usr/bin/env bash
# YLReader V2 — 群晖 Container Manager GUI 项目目录初始化脚本
# 用法：sudo bash init-synology.sh <NAS局域网IP> [HTTPS端口，默认18443] [项目目录，默认当前目录]
set -euo pipefail
umask 077

if [[ $# -lt 1 || $# -gt 3 ]]; then
  echo "用法：sudo bash $0 <NAS局域网IP> [HTTPS端口，默认18443] [项目目录，默认当前目录]" >&2
  exit 2
fi

LAN_IP="$1"
PORT="${2:-18443}"
TARGET_DIR="${3:-$(pwd -P)}"
SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)"

validate_rfc1918_ipv4() {
  local ip="$1"
  local octet='(0|[1-9][0-9]?|1[0-9]{2}|2[0-4][0-9]|25[0-5])'
  if ! [[ $ip =~ ^${octet}\.${octet}\.${octet}\.${octet}$ ]]; then
    return 1
  fi
  local o1 o2 o3 o4
  IFS='.' read -r o1 o2 o3 o4 <<<"$ip"
  if (( 10#$o1 == 10 )); then
    return 0
  fi
  if (( 10#$o1 == 172 && 10#$o2 >= 16 && 10#$o2 <= 31 )); then
    return 0
  fi
  if (( 10#$o1 == 192 && 10#$o2 == 168 )); then
    return 0
  fi
  return 1
}

validate_port() {
  local p="$1"
  if ! [[ $p =~ ^[1-9][0-9]{0,4}$ ]]; then
    return 1
  fi
  (( 10#$p >= 1 && 10#$p <= 65535 ))
}

if ! validate_rfc1918_ipv4 "$LAN_IP"; then
  echo "错误：请提供合法的局域网 RFC1918 IPv4 地址（每段 0–255、不含前导零，例如 192.168.1.10 或 172.16.1.5）。" >&2
  exit 1
fi

if ! validate_port "$PORT"; then
  echo "错误：端口必须为 1–65535 的十进制整数（不含前导零）。" >&2
  exit 1
fi

if [[ $EUID -ne 0 ]]; then
  echo "请使用 root / sudo 执行（需要为容器 UID/GID 10001 设置 TLS 证书权限）。" >&2
  exit 1
fi

mkdir -p "$TARGET_DIR"
TARGET_DIR="$(cd -- "$TARGET_DIR" && pwd -P)"

if [[ -e "$TARGET_DIR/.env" ]]; then
  echo "拒绝覆盖：目标目录已存在 $TARGET_DIR/.env。请先备份或更换空目录。" >&2
  exit 1
fi

if [[ "$SCRIPT_DIR" != "$TARGET_DIR" ]]; then
  cp "$SCRIPT_DIR/docker-compose.yml" "$TARGET_DIR/docker-compose.yml"
  cp "$SCRIPT_DIR/bootstrap-postgres.sh" "$TARGET_DIR/bootstrap-postgres.sh"
fi
chmod 0644 "$TARGET_DIR/bootstrap-postgres.sh"

OPENSSL_BIN="$(command -v openssl || echo /usr/bin/openssl)"
if [[ ! -x "$OPENSSL_BIN" ]]; then
  echo "错误：未找到 openssl 命令。" >&2
  exit 1
fi

CA_DIR="$TARGET_DIR/private-ca"
TLS_DIR="$TARGET_DIR/tls"
mkdir -p -m 0700 "$CA_DIR"
mkdir -p -m 0750 "$TLS_DIR"

if [[ ! -f "$TLS_DIR/fullchain.pem" ]]; then
  "$OPENSSL_BIN" req -x509 -newkey rsa:3072 -nodes -days 3650 \
    -subj "/CN=YLReader Private LAN CA" \
    -addext "basicConstraints=critical,CA:TRUE" \
    -addext "keyUsage=critical,keyCertSign,cRLSign" \
    -keyout "$CA_DIR/ca.key" -out "$TLS_DIR/ca.pem" >/dev/null 2>&1

  "$OPENSSL_BIN" req -new -newkey rsa:2048 -nodes \
    -subj "/CN=YLReader LAN" \
    -keyout "$TLS_DIR/key.pem" -out "$CA_DIR/leaf.csr" >/dev/null 2>&1

  cat >"$CA_DIR/leaf.ext" <<EOF
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature,keyEncipherment
extendedKeyUsage=serverAuth
subjectAltName=IP:${LAN_IP},IP:127.0.0.1
EOF

  "$OPENSSL_BIN" x509 -req -in "$CA_DIR/leaf.csr" \
    -CA "$TLS_DIR/ca.pem" -CAkey "$CA_DIR/ca.key" \
    -set_serial "0x$("$OPENSSL_BIN" rand -hex 16)" -days 825 -sha256 \
    -extfile "$CA_DIR/leaf.ext" -out "$TLS_DIR/fullchain.pem" >/dev/null 2>&1

  chmod 0600 "$CA_DIR/ca.key"
else
  if [[ ! -f "$TLS_DIR/ca.pem" || ! -f "$TLS_DIR/key.pem" ]]; then
    echo "错误：已存在 $TLS_DIR/fullchain.pem，但缺少配套的 ca.pem 或 key.pem；拒绝复用不完整证书目录。请更换空目录或清理 ${TLS_DIR} 后重试。" >&2
    exit 1
  fi
  if ! "$OPENSSL_BIN" verify -purpose sslserver -CAfile "$TLS_DIR/ca.pem" -verify_ip "$LAN_IP" "$TLS_DIR/fullchain.pem" >/dev/null 2>&1 \
    || ! "$OPENSSL_BIN" verify -purpose sslserver -CAfile "$TLS_DIR/ca.pem" -verify_ip 127.0.0.1 "$TLS_DIR/fullchain.pem" >/dev/null 2>&1; then
    echo "错误：已有证书 $TLS_DIR/fullchain.pem 未通过服务端用途（serverAuth）、当前局域网 IP（${LAN_IP}）与回环地址（127.0.0.1）SAN 或 CA 链校验，拒绝复用。请更换空目录，或在确认无旧客户端依赖后清理 ${TLS_DIR} 与 ${CA_DIR} 后重新初始化。" >&2
    exit 1
  fi
  if grep -Eq -- '-----BEGIN ENCRYPTED PRIVATE KEY-----|Proc-Type:.*ENCRYPTED' "$TLS_DIR/key.pem"; then
    echo "错误：已有私钥 $TLS_DIR/key.pem 为加密 PEM 私钥，服务端仅支持无口令 PEM 私钥，拒绝复用。请更换空目录，或在确认无旧客户端依赖后提供无口令私钥或清理 ${TLS_DIR} 与 ${CA_DIR} 后重新初始化。" >&2
    exit 1
  fi
  CERT_PUB="$("$OPENSSL_BIN" x509 -in "$TLS_DIR/fullchain.pem" -pubkey -noout 2>/dev/null || true)"
  KEY_PUB="$("$OPENSSL_BIN" pkey -in "$TLS_DIR/key.pem" -passin pass: -pubout </dev/null 2>/dev/null || true)"
  if [[ -z "$CERT_PUB" || "$CERT_PUB" != "$KEY_PUB" ]]; then
    echo "错误：已有证书 $TLS_DIR/fullchain.pem 与无口令私钥 $TLS_DIR/key.pem 不匹配或私钥无法无交互解析，拒绝复用。" >&2
    exit 1
  fi
fi

chown :10001 "$TLS_DIR" "$TLS_DIR/key.pem" "$TLS_DIR/fullchain.pem" "$TLS_DIR/ca.pem"
chmod 0750 "$TLS_DIR"
chmod 0640 "$TLS_DIR/key.pem" "$TLS_DIR/fullchain.pem" "$TLS_DIR/ca.pem"

gen_secret() {
  "$OPENSSL_BIN" rand -base64 36 | tr '+/' '-_' | tr -d '=\n' | head -c 36
}

gen_seed_password() {
  local raw
  while true; do
    raw="$(gen_secret)"
    if [[ "$raw" =~ [A-Z] && "$raw" =~ [a-z] && "$raw" =~ [0-9] ]]; then
      printf '%s\n' "$raw"
      return
    fi
  done
}

ORIGIN="https://${LAN_IP}"
if [[ "$PORT" != "443" ]]; then
  ORIGIN="https://${LAN_IP}:${PORT}"
fi

PG_PASS="$(gen_secret)"
MIG_PASS="$(gen_secret)"
APP_PASS="$(gen_secret)"
VALKEY_PASS="$(gen_secret)"
HEADER_KEY="$("$OPENSSL_BIN" rand -base64 32)"
SEED_PASS="$(gen_seed_password)"

ENV_TMP="$(mktemp "$TARGET_DIR/.env.tmp.XXXXXX")"
cleanup_env_tmp() {
  if [[ -n "${ENV_TMP:-}" && -e "$ENV_TMP" ]]; then
    rm -f -- "$ENV_TMP"
  fi
}
trap cleanup_env_tmp EXIT

chmod 0600 "$ENV_TMP"
cat >"$ENV_TMP" <<EOF
YLREADER_APP_IMAGE=ghcr.io/dgulan/ylreader@sha256:165c65e85add7df44427e89a32dcc80a3000caa393cd66382dcd75b4cb496f8a
YLREADER_WORKER_IMAGE=ghcr.io/dgulan/ylreader-worker@sha256:6261b7b39571357bfb5f494cdb5adba8efb49234786548d760e5650bd6014b93
YLREADER_PG_IMAGE=docker.io/library/postgres@sha256:e8a7960781a4aeb21928aa4565124f0e469bd27e0bcc4321d8b9102145312f84
YLREADER_VALKEY_IMAGE=docker.io/valkey/valkey@sha256:714a930c76d0122f7233ef9a8a86341156e08db5cbeecb3ba8ca745d4e41d7cf
YLREADER_V2_LAN_BIND_IP=${LAN_IP}
YLREADER_V2_HTTPS_PORT=${PORT}
YLREADER_V2_ORIGIN=${ORIGIN}
YLREADER_V2_TLS_DIR=./tls
YLREADER_V2_SUBNET=172.30.88.0/24
YLREADER_V2_PG_IP=172.30.88.10
YLREADER_V2_VALKEY_IP=172.30.88.11
YLREADER_V2_VALKEY_CACHE_IP=172.30.88.12
YLREADER_V2_EGRESS_SUBNET=172.30.89.0/24
YLREADER_SEED_USER=admin
YLREADER_PG_BOOTSTRAP_PASSWORD=${PG_PASS}
YLREADER_MIGRATOR_PASSWORD=${MIG_PASS}
YLREADER_APP_PASSWORD=${APP_PASS}
YLREADER_VALKEY_PASSWORD=${VALKEY_PASS}
YLREADER_HEADER_KEY=${HEADER_KEY}
YLREADER_SEED_PASSWORD=${SEED_PASS}
EOF
if [[ ! -s "$ENV_TMP" ]]; then
  echo "错误：生成的临时配置文件为空。" >&2
  exit 1
fi
if command -v sync >/dev/null 2>&1; then
  sync "$ENV_TMP" 2>/dev/null || sync
fi
ln "$ENV_TMP" "$TARGET_DIR/.env"
rm -f -- "$ENV_TMP"
ENV_TMP=""
if command -v sync >/dev/null 2>&1; then
  sync "$TARGET_DIR" 2>/dev/null || true
fi

cat <<EOF

初始化完成！
- 项目目录：${TARGET_DIR}
- 访问地址：${ORIGIN}
- 初始管理员：admin
- 查看初始密码（请勿外泄）：grep '^YLREADER_SEED_PASSWORD=' ${TARGET_DIR}/.env
- 客户端待信任 CA 证书：${TLS_DIR}/ca.pem

下一步（群晖 Container Manager GUI 导入）：
1. 打开 DSM「Container Manager」→「项目」→「新增」；
2. 项目名称填：ylreader-v2；
3. 路径选择：${TARGET_DIR}（会自动识别现有的 docker-compose.yml）；
4. 一路下一步并点击「完成」，等待镜像拉取与服务启动完成（约 1–2 分钟）；
5. 将 ${TLS_DIR}/ca.pem 传到手机/电脑并开启信任，打开 ${ORIGIN} 登录。
EOF
