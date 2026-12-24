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

// ValidatePassword enforces minimum administrative password complexity:
// at least 10 characters and at least 3 character classes (upper, lower, digit, symbol).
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

// HashPassword hashes plaintext with a random salt using Argon2id and encodes it in PHC format.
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

// VerifyPassword compares plaintext against a PHC-encoded Argon2id hash in constant time.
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

// GenerateAPIKey creates a new scoped API key (raw plaintext shown once, prefix for display, SHA-256 hash for storage).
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

// SignSessionID binds a session ID with an HMAC-SHA256 tag using sessionSecret so forged cookies
// are rejected before hitting Redis.
func SignSessionID(secret, sid string) string {
	if secret == "" {
		return sid
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(sid))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return sid + "." + sig
}

// VerifySessionID validates an HMAC-signed session cookie and extracts the raw session ID.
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

// --- RFC 6238 TOTP (Google Authenticator / Feishu / 1Password compatible) ---

var totpEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// GenerateTOTPSecret generates a 160-bit Base32 secret suitable for RFC 6238 TOTP.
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

// VerifyTOTPCode checks a 6-digit user-provided code against ±1 30s time steps in constant time.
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

// IdentityProvider abstracts human credential verification so enterprise OIDC/SAML SSO
// providers can be plugged in alongside local Argon2id + TOTP accounts without changing RBAC/sessions.
type IdentityProvider interface {
	Name() string
	Authenticate(ctx context.Context, username, password, totpCode string, now time.Time) (*AdminUser, error)
}

// LocalIdentityProvider authenticates real-name admin accounts stored in AdminStore.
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
