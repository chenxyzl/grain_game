package internal

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"

	"golang.org/x/crypto/argon2"
)

// Argon2Params defines Argon2id password hashing parameters.
type Argon2Params struct {
	Memory  uint32 // KiB
	Time    uint32
	Threads uint8
	KeyLen  uint32
	SaltLen uint32
}

// DefaultArgon2Params follows OWASP Argon2id guidance for interactive logins.
func DefaultArgon2Params() Argon2Params {
	return Argon2Params{
		Memory:  64 * 1024,
		Time:    1,
		Threads: 4,
		KeyLen:  32,
		SaltLen: 16,
	}
}

// ValidatePassword 校验管理员密码强度：长度 10~128 位，且至少包含大写、小写、数字、符号中的 3 类。
func ValidatePassword(password string) error {
	if len(password) < 10 {
		return errors.New("password must be at least 10 characters")
	}
	if len(password) > 128 {
		return errors.New("password must not exceed 128 characters")
	}
	var hasUpper, hasLower, hasDigit, hasSymbol bool
	for _, r := range password {
		switch {
		case unicode.IsUpper(r):
			hasUpper = true
		case unicode.IsLower(r):
			hasLower = true
		case unicode.IsDigit(r):
			hasDigit = true
		case unicode.IsPunct(r) || unicode.IsSymbol(r):
			hasSymbol = true
		}
	}
	classes := 0
	for _, b := range []bool{hasUpper, hasLower, hasDigit, hasSymbol} {
		if b {
			classes++
		}
	}
	if classes < 3 {
		return errors.New("password must include at least 3 of: uppercase, lowercase, digits, symbols")
	}
	return nil
}

// HashPassword 使用随机盐与 Argon2id 计算密码哈希，并编码为标准 PHC 字符串。
func HashPassword(password string, p Argon2Params) (string, error) {
	if p.Memory == 0 || p.Time == 0 || p.Threads == 0 || p.KeyLen == 0 || p.SaltLen == 0 {
		p = DefaultArgon2Params()
	}
	salt := make([]byte, p.SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	sum := argon2.IDKey([]byte(password), salt, p.Time, p.Memory, p.Threads, p.KeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		p.Memory,
		p.Time,
		p.Threads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(sum),
	), nil
}

// VerifyPassword 使用恒定时间比对校验明文密码与 PHC 编码的 Argon2id 哈希是否一致。
func VerifyPassword(password, encoded string) (bool, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return false, errors.New("unsupported password hash format")
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, errors.New("unsupported argon2 version")
	}
	var memory, iterations uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &iterations, &threads); err != nil {
		return false, errors.New("invalid argon2 parameters")
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false, errors.New("invalid argon2 salt")
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false, errors.New("invalid argon2 digest")
	}
	actual := argon2.IDKey([]byte(password), salt, iterations, memory, threads, uint32(len(expected)))
	return subtle.ConstantTimeCompare(actual, expected) == 1, nil
}

// RandomHex returns n cryptographically random bytes encoded as lowercase hex.
func RandomHex(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// NewEntityID generates a unique, URL-safe ID with the given prefix (e.g. "usr_", "apr_", "key_").
func NewEntityID(prefix string) (string, error) {
	raw, err := RandomHex(12)
	if err != nil {
		return "", err
	}
	return prefix + raw, nil
}

// GenerateAPIKey 生成受限机器 API Key：返回仅展示一次的明文（gak_ 前缀）、列表展示前缀与落库用 SHA-256 哈希。
func GenerateAPIKey() (rawKey, prefix, hash string, err error) {
	tok, err := RandomHex(24)
	if err != nil {
		return "", "", "", err
	}
	rawKey = "gak_" + tok
	prefix = rawKey[:12]
	hash = HashSHA256Hex(rawKey)
	return rawKey, prefix, hash, nil
}

// HashSHA256Hex computes a lowercase hex SHA-256 digest for storing API keys and tokens safely.
func HashSHA256Hex(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// EqualConstantTime compares two strings in constant time (returns false when either is empty).
func EqualConstantTime(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// SignSessionID 使用 sessionSecret 对会话 ID 附加 HMAC-SHA256 签名，拦截伪造 Cookie 避免穿透访问 Redis。
func SignSessionID(secret, sid string) string {
	if secret == "" {
		return sid
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(sid))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return sid + "." + sig
}

// VerifySessionID 校验带签名的会话 Cookie 并提取原始会话 ID。
func VerifySessionID(secret, cookieVal string) (string, bool) {
	cookieVal = strings.TrimSpace(cookieVal)
	if cookieVal == "" {
		return "", false
	}
	if secret == "" {
		return cookieVal, true
	}
	sid, sig, ok := strings.Cut(cookieVal, ".")
	if !ok || sid == "" || sig == "" {
		return "", false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(sid))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(sig), []byte(expected)) != 1 {
		return "", false
	}
	return sid, true
}

// --- RFC 6238 TOTP 动态口令实现（兼容 Google Authenticator / 飞书 / 1Password，零第三方依赖） ---

var totpEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// GenerateTOTPSecret 生成 160 位 Base32 编码的 TOTP 密钥。
func GenerateTOTPSecret() (string, error) {
	buf := make([]byte, 20)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return totpEncoding.EncodeToString(buf), nil
}

// TOTPProvisioningURI builds an otpauth://totp/... URI for QR / authenticator enrollment.
func TOTPProvisioningURI(issuer, account, secret string) string {
	label := url.PathEscape(issuer + ":" + account)
	q := url.Values{}
	q.Set("secret", secret)
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", "6")
	q.Set("period", "30")
	return fmt.Sprintf("otpauth://totp/%s?%s", label, q.Encode())
}

// GenerateTOTPCode calculates the 6-digit RFC 6238 TOTP code for secret at timestamp now.
func GenerateTOTPCode(secret string, now time.Time) (string, error) {
	clean := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(secret), " ", ""))
	key, err := totpEncoding.DecodeString(clean)
	if err != nil {
		return "", errors.New("invalid TOTP secret")
	}
	counter := uint64(now.UTC().Unix() / 30)
	return hotp(key, counter), nil
}

// VerifyTOTPCode 校验 6 位动态验证码，允许前后 ±1 个 30 秒时间窗以容忍客户端时钟轻微漂移。
func VerifyTOTPCode(secret, code string, now time.Time) bool {
	code = strings.TrimSpace(code)
	if len(code) != 6 {
		return false
	}
	clean := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(secret), " ", ""))
	key, err := totpEncoding.DecodeString(clean)
	if err != nil {
		return false
	}
	step := now.UTC().Unix() / 30
	for delta := int64(-1); delta <= 1; delta++ {
		if step+delta < 0 {
			continue
		}
		candidate := hotp(key, uint64(step+delta))
		if subtle.ConstantTimeCompare([]byte(code), []byte(candidate)) == 1 {
			return true
		}
	}
	return false
}

func hotp(key []byte, counter uint64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	mac := hmac.New(sha1.New, key)
	_, _ = mac.Write(msg[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	truncated := (uint32(sum[offset]&0x7f) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])
	return fmt.Sprintf("%06d", truncated%1000000)
}

// IdentityProvider 抽象人类管理员的认证源，后续接入企业 OIDC/SAML SSO 时无需改动 RBAC 与会话系统。
type IdentityProvider interface {
	Name() string
	Authenticate(ctx context.Context, username, password, totpCode string, now time.Time) (*AdminUser, error)
}

// LocalIdentityProvider 基于本地 MongoDB 管理员表完成 Argon2id 密码与 TOTP 动态口令校验。
type LocalIdentityProvider struct {
	store AdminStore
}

func NewLocalIdentityProvider(store AdminStore) *LocalIdentityProvider {
	return &LocalIdentityProvider{store: store}
}

func (p *LocalIdentityProvider) Name() string { return "local" }

func (p *LocalIdentityProvider) Authenticate(ctx context.Context, username, password, totpCode string, now time.Time) (*AdminUser, error) {
	if p.store == nil {
		return nil, ErrStoreUnavailable
	}
	u, err := p.store.GetUserByUsername(ctx, username)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrInvalidCredentials
		}
		return nil, err
	}
	if !u.Enabled {
		return nil, ErrAccountDisabled
	}
	ok, err := VerifyPassword(password, u.PasswordHash)
	if err != nil || !ok {
		return nil, ErrInvalidCredentials
	}
	if u.TOTPEnabled {
		if strings.TrimSpace(totpCode) == "" {
			return nil, ErrMFARequired
		}
		if !VerifyTOTPCode(u.TOTPSecret, totpCode, now) {
			return nil, ErrInvalidTOTP
		}
	}
	return u, nil
}
