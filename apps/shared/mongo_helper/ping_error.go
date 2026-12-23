package mongo_helper

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"go.mongodb.org/mongo-driver/mongo"
)

// FormatPingError classifies a MongoDB ping error into a credential-safe diagnostic
// without exposing URIs, private hosts, usernames, or passwords.
func FormatPingError(err error) error {
	if err == nil {
		return nil
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "authenticationfailed") ||
		strings.Contains(msg, "auth error") ||
		strings.Contains(msg, "scram") ||
		strings.Contains(msg, "unauthorized"):
		return fmt.Errorf("MongoDB ping failed (auth_failed: check username, password, or authSource)")
	case strings.Contains(msg, "connection refused"):
		return fmt.Errorf("MongoDB ping failed (connection_refused: mongod is not running or port is closed)")
	case strings.Contains(msg, "no such host") || strings.Contains(msg, "lookup "):
		return fmt.Errorf("MongoDB ping failed (dns_error: host resolution failed)")
	case strings.Contains(msg, "x509:") || strings.Contains(msg, "tls:") || strings.Contains(msg, "certificate"):
		return fmt.Errorf("MongoDB ping failed (tls_error: TLS handshake or certificate check failed)")
	case errors.Is(err, context.DeadlineExceeded) || mongo.IsTimeout(err) ||
		strings.Contains(msg, "deadline exceeded") || strings.Contains(msg, "i/o timeout") ||
		strings.Contains(msg, "server selection error"):
		return fmt.Errorf("MongoDB ping failed (timeout: server selection or network timeout; check mongod status, firewall, or ?directConnection=true)")
	case mongo.IsNetworkError(err):
		return fmt.Errorf("MongoDB ping failed (network_error: TCP connection interrupted or unreachable)")
	default:
		return fmt.Errorf("MongoDB ping failed (unknown_error)")
	}
}
