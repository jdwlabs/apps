package main

import (
	"encoding/base64"
	"strings"
	"testing"
)

// The keyed secret differs from the unkeyed one, so a token signed with it
// verifies only if the key set reached the verifier.
func TestAConfiguredSigningKeyIsMintedWithAndAccepted(t *testing.T) {
	keyed := base64.StdEncoding.EncodeToString([]byte("another-secret-of-thirty-two-bytes"))
	t.Setenv("UR_JWT_SECRET_KEY", paritySecret)
	t.Setenv("UR_JWT_KEYS", `[{"kid":"next","secret":"`+keyed+`"}]`)
	t.Setenv("UR_JWT_SIGNING_KEY_ID", "next")
	t.Setenv("UR_PG_DATASOURCE_URL", "jdbc:postgresql://localhost:5432/jdw")
	t.Setenv("ID_JWT_ISSUER_ORIGIN", parityIssuerOrigin)
	config, err := configFromEnvironment()
	if err != nil {
		t.Fatalf("configFromEnvironment: %v", err)
	}

	verifier, tokens, err := newTokenAuth(config)
	if err != nil {
		t.Fatalf("newTokenAuth: %v", err)
	}
	token, err := tokens.Mint(Credential{UserID: selfUserID, EmailAddress: selfEmail})
	if err != nil {
		t.Fatalf("Mint: %v", err)
	}

	if kid := decodeSegment(t, strings.Split(token, ".")[0])["kid"]; kid != "next" {
		t.Errorf("kid = %v, want next", kid)
	}
	if _, err := verifier.Verify(token); err != nil {
		t.Errorf("Verify: %v", err)
	}
}
