package mongo_helper

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestFormatPingErrorSanitizesCredentialsAndClassifiesCause(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"auth", errors.New("connection() error occurred during connection handshake: auth error: sasl conversation error: (AuthenticationFailed) secretPass123"), "auth_failed"},
		{"refused", errors.New("server selection error: dial tcp 10.20.30.40:27017: connect: connection refused"), "connection_refused"},
		{"dns", errors.New("lookup secret-mongo.internal: no such host"), "dns_error"},
		{"tls", errors.New("x509: certificate signed by unknown authority for secret.internal"), "tls_error"},
		{"timeout", context.DeadlineExceeded, "timeout"},
		{"unknown", errors.New("mongodb://admin:supersecret@10.0.0.5:27017 weird failure"), "unknown_error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := FormatPingError(tc.err).Error()
			if !strings.Contains(got, tc.want) {
				t.Fatalf("expected %q in %q", tc.want, got)
			}
			for _, secret := range []string{"secretPass123", "10.20.30.40", "secret-mongo.internal", "supersecret", "10.0.0.5"} {
				if strings.Contains(got, secret) {
					t.Fatalf("sanitized error leaked sensitive token %q: %q", secret, got)
				}
			}
		})
	}
}
