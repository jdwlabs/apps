package main

import (
	"bytes"
	"encoding/base64"
	"log/slog"
	"strings"
	"testing"

	"libs/backend/shared/auth/authtest"
)

// The keyed secret differs from the unkeyed one, so its token verifies only if
// the key set reached the verifier.
func TestATokenUnderAConfiguredKeyIsAccepted(t *testing.T) {
	keyed := base64.StdEncoding.EncodeToString([]byte("another-secret-of-thirty-two-bytes"))
	t.Setenv("UR_JWT_SECRET_KEY", paritySecret)
	t.Setenv("UR_JWT_KEYS", `[{"kid":"next","secret":"`+keyed+`"}]`)
	t.Setenv("UR_PG_DATASOURCE_URL", "jdbc:postgresql://localhost:5432/jdw")
	t.Setenv("PS_JWT_ISSUER_ORIGIN", parityIssuerOrigin)
	config, err := configFromEnvironment()
	if err != nil {
		t.Fatalf("configFromEnvironment: %v", err)
	}
	verifier, err := newVerifier(config)
	if err != nil {
		t.Fatalf("newVerifier: %v", err)
	}
	token, err := authtest.Minter{SecretKeyBase64: keyed, KeyID: "next", IssuerOrigin: parityIssuerOrigin}.
		Mint(authtest.Claims{Subject: "keyed@jdw.com"})
	if err != nil {
		t.Fatalf("Mint: %v", err)
	}

	if _, err := verifier.Verify(token); err != nil {
		t.Errorf("Verify: %v", err)
	}
}

func TestTheKeyIdsAcceptedAreLoggedAtStart(t *testing.T) {
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	_, err := newVerifier(Config{SecretKeyBase64: paritySecret, AllowAnyIssuerAndAudience: true})

	if err != nil {
		t.Fatalf("newVerifier: %v", err)
	}
	if want := "jwt keys: accepts unnamed key only; signs nothing"; !strings.Contains(logged.String(), want) {
		t.Errorf("logged %q, want %q", logged.String(), want)
	}
	if strings.Contains(logged.String(), paritySecret[:8]) {
		t.Errorf("the log holds key material: %q", logged.String())
	}
}
