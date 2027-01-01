package auth_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"libs/backend/shared/auth"
	"libs/backend/shared/auth/authtest"
)

func bandSecret(n int) string { return base64.StdEncoding.EncodeToString(parityBandKey(n)) }

func keyEntry(id, secret string) string { return `{"kid":"` + id + `","secret":"` + secret + `"}` }

func keySet(entries ...string) string { return "[" + strings.Join(entries, ",") + "]" }

func keyedVerifier(t *testing.T, secret, keys string) *auth.Verifier {
	t.Helper()
	v, err := auth.NewVerifier(auth.Config{
		SecretKeyBase64:  secret,
		KeySetJSON:       keys,
		ExpectedIssuer:   issuerClaim,
		ExpectedAudience: issuerOrigin,
		Now:              func() time.Time { return mintedAt.Add(time.Minute) },
	})
	if err != nil {
		t.Fatalf("NewVerifier: %v", err)
	}
	return v
}

func mintKeyed(t *testing.T, id, secret string) string {
	t.Helper()
	m := minter()
	m.KeyID, m.SecretKeyBase64 = id, secret
	token, err := m.Mint(authtest.Claims{Subject: "user@jdw.com"})
	if err != nil {
		t.Fatalf("Mint: %v", err)
	}
	return token
}

func TestEachKidSelectsItsOwnKeyAndAlgorithm(t *testing.T) {
	v := keyedVerifier(t, paritySecret, keySet(keyEntry("old", bandSecret(48)), keyEntry("new", bandSecret(64))))

	for name, token := range map[string]string{
		"no kid": mintKeyed(t, "", paritySecret),
		"old":    mintKeyed(t, "old", bandSecret(48)),
		"new":    mintKeyed(t, "new", bandSecret(64)),
	} {
		if _, err := v.Verify(token); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestKeyedTokensAreRefused(t *testing.T) {
	old, current := bandSecret(48), bandSecret(64)
	both := keySet(keyEntry("old", old), keyEntry("new", current))

	for _, tc := range []struct {
		name   string
		secret string
		keys   string
		token  func() string
		want   error
	}{
		{"unknown kid under the unkeyed secret", paritySecret, "",
			func() string { return mintKeyed(t, "nope", paritySecret) }, auth.ErrUnknownKeyID},
		{"unknown kid with a configured secret", paritySecret, both,
			func() string { return mintKeyed(t, "nope", current) }, auth.ErrUnknownKeyID},
		{"empty kid", paritySecret, both, func() string {
			return rawHeader(t, paritySecret, `{"alg":"HS256","kid":""}`)
		}, auth.ErrUnknownKeyID},
		{"numeric kid", paritySecret, both, func() string {
			return rawHeader(t, paritySecret, `{"alg":"HS256","kid":1}`)
		}, auth.ErrUnknownKeyID},
		{"no kid and no unkeyed secret", "", keySet(keyEntry("new", current)),
			func() string { return mintKeyed(t, "", current) }, auth.ErrUnknownKeyID},
		{"keyed secret without its kid", paritySecret, both,
			func() string { return mintKeyed(t, "", current) }, auth.ErrUnexpectedAlgorithm},
		{"kid naming another key", paritySecret, keySet(keyEntry("a", bandSecret(64)), keyEntry("b", bandSecret(65))),
			func() string { return mintKeyed(t, "a", bandSecret(65)) }, auth.ErrInvalidSignature},
		{"retired keyed secret", paritySecret, keySet(keyEntry("new", current)),
			func() string { return mintKeyed(t, "old", old) }, auth.ErrUnknownKeyID},
		{"retired unkeyed secret", "", keySet(keyEntry("new", current)),
			func() string { return mintKeyed(t, "", paritySecret) }, auth.ErrUnknownKeyID},
		{"another key's algorithm", paritySecret, both,
			func() string { return mintKeyed(t, "new", old) }, auth.ErrUnexpectedAlgorithm},
		{"none with a known kid", paritySecret, both, func() string {
			return rawHeader(t, paritySecret, `{"alg":"none","kid":"new"}`)
		}, auth.ErrUnexpectedAlgorithm},
		{"asymmetric algorithm with a known kid", paritySecret, both, func() string {
			return rawHeader(t, paritySecret, `{"alg":"RS256","kid":"new"}`)
		}, auth.ErrUnexpectedAlgorithm},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := keyedVerifier(t, tc.secret, tc.keys).Verify(tc.token())
			if !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestANullKidIsAnAbsentOne(t *testing.T) {
	key, err := auth.DecodeSecretKey(paritySecret)
	if err != nil {
		t.Fatalf("DecodeSecretKey: %v", err)
	}
	encode := base64.RawURLEncoding.EncodeToString
	signed := rawHeader(t, paritySecret, `{"alg":"HS256","kid":null}`)
	signed = signed[:strings.LastIndex(signed, ".")]
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(signed))

	_, err = keyedVerifier(t, paritySecret, "").Verify(signed + "." + encode(mac.Sum(nil)))

	if err != nil {
		t.Errorf("Verify: %v", err)
	}
}

// rawHeader replaces the header of a valid token. The signature no longer
// matches, so only a refusal decided from the header reports anything else.
func rawHeader(t *testing.T, secret, header string) string {
	t.Helper()
	parts := strings.Split(mintKeyed(t, "", secret), ".")
	parts[0] = base64.RawURLEncoding.EncodeToString([]byte(header))
	return strings.Join(parts, ".")
}

func TestUnusableKeyConfigurationIsRefusedWithoutQuotingIt(t *testing.T) {
	good := bandSecret(64)
	short := base64.StdEncoding.EncodeToString(parityBandKey(31))

	for name, keys := range map[string]string{
		"not json":               good,
		"not an array":           keyEntry("a", good),
		"empty array":            "[]",
		"trailing data":          keySet(keyEntry("a", good)) + good,
		"truncated":              "[" + keyEntry("a", good),
		"non-object entry":       `["` + good + `"]`,
		"non-string value":       `[{"kid":1,"secret":"` + good + `"}]`,
		"nested value":           `[{"kid":"a","secret":["` + good + `"]}]`,
		"unknown field":          `[{"kid":"a","secret":"` + good + `","` + good + `":"x"}]`,
		"wrong field case":       `[{"KID":"a","secret":"` + good + `"}]`,
		"repeated field":         `[{"kid":"a","secret":"` + good + `","secret":"` + good + `"}]`,
		"missing kid":            `[{"secret":"` + good + `"}]`,
		"empty kid":              keySet(keyEntry("", good)),
		"secret as kid":          keySet(keyEntry(bandSecret(32), good)),
		"duplicate kid":          keySet(keyEntry("a", good), keyEntry("a", bandSecret(48))),
		"missing secret":         `[{"kid":"a"}]`,
		"empty secret":           keySet(keyEntry("a", "")),
		"short secret":           keySet(keyEntry("a", short)),
		"not base64":             keySet(keyEntry("a", "!"+good)),
		"line break in a secret": keySet(keyEntry("a", good[:10]+`\n`+good[10:])),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := auth.NewKeySet(paritySecret, keys)
			if !errors.Is(err, auth.ErrInvalidKeySet) {
				t.Fatalf("err = %v, want ErrInvalidKeySet", err)
			}
			for _, secret := range []string{good[:8], short[:8], bandSecret(32)[:8]} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("the error quotes the configuration: %v", err)
				}
			}
		})
	}
}

func TestSigningKeyIsTheNamedOneOrTheUnkeyedSecret(t *testing.T) {
	both, err := auth.NewKeySet(paritySecret, keySet(keyEntry("new", bandSecret(64))))
	if err != nil {
		t.Fatalf("NewKeySet: %v", err)
	}
	if key, err := both.SigningKey(""); err != nil || key.ID != "" || key.Method.Alg() != "HS256" {
		t.Errorf("SigningKey(\"\") = %q, %v; want the unkeyed secret", key.ID, err)
	}
	if key, err := both.SigningKey("new"); err != nil || key.ID != "new" || key.Method.Alg() != "HS512" {
		t.Errorf("SigningKey(new) = %q, %v", key.ID, err)
	}
	if _, err := both.SigningKey("nope"); !errors.Is(err, auth.ErrInvalidKeySet) {
		t.Errorf("SigningKey(nope) err = %v, want ErrInvalidKeySet", err)
	}

	keyedOnly, err := auth.NewKeySet("", keySet(keyEntry("new", bandSecret(64))))
	if err != nil {
		t.Fatalf("NewKeySet: %v", err)
	}
	if _, err := keyedOnly.SigningKey(""); !errors.Is(err, auth.ErrMissingSecretKey) {
		t.Errorf("SigningKey(\"\") err = %v, want ErrMissingSecretKey", err)
	}
}

func TestKeyMaterialFromEnvNeedsOneOfTheTwo(t *testing.T) {
	t.Setenv(auth.SecretKeyEnvVar, "")
	t.Setenv(auth.KeySetEnvVar, " ")
	if _, _, err := auth.KeyMaterialFromEnv(); !errors.Is(err, auth.ErrMissingSecretKey) {
		t.Errorf("err = %v, want ErrMissingSecretKey", err)
	}

	t.Setenv(auth.KeySetEnvVar, keySet(keyEntry("new", bandSecret(64))))
	if _, _, err := auth.KeyMaterialFromEnv(); err != nil {
		t.Errorf("a key set alone was refused: %v", err)
	}
}

// The id both halves of the parity suite use for the keyed fixtures.
const parityKeyID = "parity-1"

func TestPrintGoMintedKeyedToken(t *testing.T) {
	if os.Getenv("AUTH_PARITY_PRINT_TOKEN") != "1" {
		t.Skip("set AUTH_PARITY_PRINT_TOKEN=1 to print a replacement for the JVM side's keyed fixture")
	}
	userID, profileID := int64(42), int64(7)
	token, err := authtest.Minter{
		SecretKeyBase64: paritySecret,
		KeyID:           parityKeyID,
		IssuerOrigin:    issuerOrigin,
		TTL:             goFixtureLifetime,
		Now:             func() time.Time { return goFixtureIssuedAt },
		TokenID:         func() string { return goFixtureTokenID },
	}.Mint(authtest.Claims{
		Subject: "parity@jdw.com", Roles: []string{"ADMIN"}, UserID: &userID, ProfileID: &profileID,
	})
	if err != nil {
		t.Fatalf("Mint: %v", err)
	}
	t.Logf("paste into JwtKeyRotationTests.GO_MINTED_KEYED_TOKEN:\n%s", token)
}

// Minted by JwtService.generateToken under paritySecret with kid parity-1. The
// JVM side prints a replacement from generateToken_keyedFixtureForTheGoSide.
const jvmMintedKeyedToken = "eyJraWQiOiJwYXJpdHktMSIsImFsZyI6IkhTMjU2In0.eyJhdWQiOiJodHRwOi8vbG9jYWxob3N0OjgwODAiLCJuYmYiOjE3OTgxMDEyNTUsInVzZXJfaWQiOjAsInByb2ZpbGVfaWQiOjAsInJvbGVzIjpbXSwiaXNzIjoiaHR0cDovL2xvY2FsaG9zdDo4MDgwL2F1dGgvYXV0aGVudGljYXRlIiwianRpIjoiZTkxMGM5YmQtMGU0Ni00Y2ZhLWFhOWEtZDJjMzllMzdkMzU3Iiwic3ViIjoicGFyaXR5QGpkdy5jb20iLCJpYXQiOjE3OTgxMDEyNTUsImV4cCI6MTc5ODEwODQ1NX0.YOFjGTtH10Fqv1eGVjg9ytqUw7Er6IQoQ1ca-HMHQok" // gitleaks:allow

func TestAKeyedTokenMintedByTheJvmVerifiesHere(t *testing.T) {
	v, err := auth.NewVerifier(auth.Config{
		KeySetJSON:       keySet(keyEntry(parityKeyID, paritySecret)),
		ExpectedIssuer:   issuerClaim,
		ExpectedAudience: issuerOrigin,
		Now:              func() time.Time { return time.Unix(1798101255, 0).Add(time.Minute) },
	})
	if err != nil {
		t.Fatalf("NewVerifier: %v", err)
	}

	p, err := v.Verify(jvmMintedKeyedToken)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if p.Subject != "parity@jdw.com" {
		t.Errorf("Subject = %q, want parity@jdw.com", p.Subject)
	}
}

func TestOneSecretUnderTwoNamesIsRefusedNamingOnlyTheIds(t *testing.T) {
	shared := bandSecret(64)
	for want, set := range map[string]struct{ secret, keys string }{
		"kid a holds the same secret as the unnamed key": {shared, keySet(keyEntry("a", shared))},
		"kids a and b hold the same secret":              {paritySecret, keySet(keyEntry("a", shared), keyEntry("b", shared))},
	} {
		_, err := auth.NewKeySet(set.secret, set.keys)

		if !errors.Is(err, auth.ErrInvalidKeySet) || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		} else if strings.Contains(err.Error(), shared[:8]) {
			t.Errorf("the error quotes the configuration: %v", err)
		}
	}
}

func TestAcceptedKeysAreNamedByIdInAFixedOrder(t *testing.T) {
	named := keySet(keyEntry("b", bandSecret(64)), keyEntry("a", bandSecret(48)))
	for want, set := range map[string]struct{ secret, keys string }{
		"unnamed key only":  {paritySecret, ""},
		"unnamed key, a, b": {paritySecret, named},
		"a, b":              {"", named},
	} {
		if got := keyedVerifier(t, set.secret, set.keys).AcceptedKeys(); got != want {
			t.Errorf("AcceptedKeys() = %q, want %q", got, want)
		}
	}
}
