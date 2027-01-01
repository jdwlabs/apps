package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"libs/backend/shared/auth"
)

func keyedSet(t *testing.T) *auth.KeySet {
	t.Helper()
	next := base64.StdEncoding.EncodeToString([]byte("another-secret-of-thirty-two-bytes"))
	keys, err := auth.NewKeySet(paritySecret, `[{"kid":"next","secret":"`+next+`"}]`)
	if err != nil {
		t.Fatalf("NewKeySet: %v", err)
	}
	return keys
}

func TestTheMinterStampsAKidOnlyWhenASigningKeyIsNamed(t *testing.T) {
	for id, want := range map[string]any{"": nil, "next": "next"} {
		made, err := newKeyedMinter(keyedSet(t), id, parityIssuerOrigin, defaultTokenTTL)
		if err != nil {
			t.Fatalf("newKeyedMinter(%q): %v", id, err)
		}
		token, err := made.Mint(Credential{UserID: selfUserID, EmailAddress: selfEmail})
		if err != nil {
			t.Fatalf("Mint: %v", err)
		}

		header := decodeSegment(t, strings.Split(token, ".")[0])

		if header["kid"] != want {
			t.Errorf("signing key %q wrote kid %v, want %v", id, header["kid"], want)
		}
	}
}

func TestAMinterRefusesASigningKeyIdNamingNoKey(t *testing.T) {
	_, err := newKeyedMinter(keyedSet(t), "nope", parityIssuerOrigin, defaultTokenTTL)

	if !errors.Is(err, ErrNoSigningKey) {
		t.Errorf("err = %v, want ErrNoSigningKey", err)
	}
}

func TestTheSigningKeyIdIsReadFromTheEnvironment(t *testing.T) {
	t.Setenv("UR_JWT_SECRET_KEY", "")
	t.Setenv("UR_JWT_KEYS", `[{"kid":"next","secret":"`+paritySecret+`"}]`)
	t.Setenv("UR_JWT_SIGNING_KEY_ID", "next\n")
	t.Setenv("UR_PG_DATASOURCE_URL", "jdbc:postgresql://localhost:5432/jdw")
	t.Setenv("ID_JWT_ISSUER_ORIGIN", parityIssuerOrigin)

	config, err := configFromEnvironment()

	if err != nil {
		t.Fatalf("configFromEnvironment: %v", err)
	}
	if config.SigningKeyID != "next" || config.KeySetJSON == "" {
		t.Errorf("SigningKeyID = %q, key set present = %t", config.SigningKeyID, config.KeySetJSON != "")
	}
}

func TestTheKeyIdsInUseAreLoggedAtStart(t *testing.T) {
	next := base64.StdEncoding.EncodeToString([]byte("another-secret-of-thirty-two-bytes"))
	both := `[{"kid":"next","secret":"` + next + `"}]`
	for want, set := range map[string]struct{ keys, signingKeyID string }{
		"jwt keys: accepts unnamed key only; signs with unnamed key":  {"", ""},
		"jwt keys: accepts unnamed key, next; signs with unnamed key": {both, ""},
		"jwt keys: accepts unnamed key, next; signs with next":        {both, "next"},
	} {
		var logged bytes.Buffer
		previous := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
		_, _, err := newTokenAuth(Config{
			SecretKeyBase64: paritySecret, KeySetJSON: set.keys, SigningKeyID: set.signingKeyID,
			IssuerOrigin: parityIssuerOrigin, AllowAnyIssuerAndAudience: true,
		})
		slog.SetDefault(previous)

		if err != nil {
			t.Fatalf("newTokenAuth: %v", err)
		}
		if !strings.Contains(logged.String(), want) {
			t.Errorf("logged %q, want %q", logged.String(), want)
		}
		if strings.Contains(logged.String(), next[:8]) || strings.Contains(logged.String(), paritySecret[:8]) {
			t.Errorf("the log holds key material: %q", logged.String())
		}
	}
}
