package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"forge.local/gateway"
	"forge.local/worker/internal/preflight"
)

func TestRecordDeadlineDiagnostic(t *testing.T) {
	for _, tc := range []struct {
		name           string
		err            error
		limit          *gateway.Limit
		relay, session bool
	}{
		{"relay", errors.Join(errGatewayCallDeadline, context.Canceled), nil, true, false},
		{"session", errors.Join(errSessionDeadline, context.DeadlineExceeded), nil, false, true},
		{"relay precedence", errors.Join(errGatewayCallDeadline, errSessionDeadline), nil, true, false},
		{"parent only", context.DeadlineExceeded, nil, false, false},
		{"forged text", errors.New("gateway call deadline"), nil, false, false},
		{"actual limit", errGatewayCallDeadline, &gateway.Limit{}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			token := strings.Repeat("a", 32)
			t.Setenv("HOME", home)
			t.Setenv(preflight.TokenEnv, token)
			recordDeadlineDiagnostic(tc.err, tc.limit)
			if preflight.MatchesGatewayCallDeadline(home, token) != tc.relay || preflight.MatchesDeadline(home, token) != tc.session {
				t.Fatal("incorrect deadline classification")
			}
		})
	}
}
