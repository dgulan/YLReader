// Package service 承载业务逻辑（浏览器会话认证、书源管理、规则调试、多源搜索等）。
// 遵循 Handler -> Service -> Repository/Engine 分层：本包不感知 HTTP。
package service

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Auth 相关哨兵错误。HTTP 层统一映射为 401 unauthorized。
var (
	ErrInvalidCredentials = errors.New("auth: invalid credentials")
	ErrUnauthorized       = errors.New("auth: unauthorized")
)

// 密码哈希参数（严格锁定，见 architecture.md 安全规范）。
const (
	argonMemory              = 64 * 1024 // 64 MiB
	argonIterations          = 3
	argonParallelism         = 2
	argonSaltLength          = 16
	argonKeyLength           = 32
	maxConcurrentArgonVerify = 4
)

// HashPassword 生成 argon2id PHC 字符串（m=65536,t=3,p=2，16 字节盐，32 字节 key）。
func HashPassword(password string) (string, error) {
	salt := make([]byte, argonSaltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonIterations, argonMemory, argonParallelism, argonKeyLength)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s",
		argonMemory, argonIterations, argonParallelism,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key)), nil
}

// VerifyPassword 校验明文密码与 PHC 字符串是否匹配（恒定时间比较）。
func VerifyPassword(encoded, password string) (bool, error) {
	if len(encoded) > 512 {
		return false, errors.New("auth: password hash too long")
	}
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return false, errors.New("auth: invalid password hash format")
	}
	var memory uint32
	var iterations uint32
	var parallelism uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &iterations, &parallelism); err != nil {
		return false, fmt.Errorf("auth: parse password hash params: %w", err)
	}
	if parts[2] != "v=19" || parts[3] != fmt.Sprintf("m=%d,t=%d,p=%d", memory, iterations, parallelism) || parallelism < 1 || parallelism > 4 || iterations < 1 || iterations > 6 || memory < 8*uint32(parallelism) || memory > 128*1024 {
		return false, errors.New("auth: unsupported password hash parameters")
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false, fmt.Errorf("auth: decode salt: %w", err)
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false, fmt.Errorf("auth: decode key: %w", err)
	}
	if len(salt) < 8 || len(salt) > 64 || len(want) < 16 || len(want) > 64 {
		return false, errors.New("auth: invalid password hash dimensions")
	}
	got := argon2.IDKey([]byte(password), salt, iterations, memory, parallelism, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// Public dummy PHC: no account or secret is associated with these bytes.
// Every absent-user login still performs one full default-cost verification;
// avoid a second Argon2 calculation and entropy-dependent fallback on first use.
const dummyHash = "$argon2id$v=19$m=65536,t=3,p=2$AAECAwQFBgcICQoLDA0ODw$AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
