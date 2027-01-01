package auth

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// SecretKeyEnvVar is the name Spring resolves app.jwt.secret-key from. Both Go
// services read the same variable so a rotation is one change, not three.
const SecretKeyEnvVar = "UR_JWT_SECRET_KEY"

// minKeyBytes is the shortest HMAC key jjwt will sign with. Below it
// Keys.hmacShaKeyFor throws WeakKeyException, so the JVM could not have minted
// anything a shorter key would verify.
const minKeyBytes = 32

// SigningMethodForKey returns the one HMAC variant a key of this length signs
// and verifies with. It reproduces jjwt's Keys.hmacShaKeyFor, which the JVM
// hands the decoded secret to and whose choice Jwts.builder().signWith writes
// into the header: 512 bits and over is HS512, 384 up to 511 is HS384, 256 up to
// 383 is HS256, and anything shorter is refused. There is no upper bound; the
// deployed key is 1534 bytes and the JVM signs it HS512.
//
// The variant is derived from the key because the key is the one input an
// attacker cannot choose. Letting the token's header choose instead is the root
// of the algorithm-confusion family — "none", or an asymmetric algorithm whose
// public key is handed to HMAC as a secret — so the header is only ever compared
// against this answer, never consulted for it. jjwt's own parser is looser: it
// verifies any HMAC variant the header names so long as the key is long enough
// for it. Refusing that here costs nothing, because the JVM and the Go minter
// both only ever sign with the variant their key derives.
func SigningMethodForKey(key []byte) (*jwt.SigningMethodHMAC, error) {
	switch bits := len(key) * 8; {
	case bits >= 512:
		return jwt.SigningMethodHS512, nil
	case bits >= 384:
		return jwt.SigningMethodHS384, nil
	case bits >= 256:
		return jwt.SigningMethodHS256, nil
	default:
		return nil, fmt.Errorf("%w: %d bytes, and jjwt refuses any HMAC key under %d", ErrInvalidSecretKey, len(key), minKeyBytes)
	}
}

var (
	ErrMissingSecretKey          = errors.New("jwt secret key is not set")
	ErrMissingExpectedClaims     = errors.New("expected issuer and audience are not configured")
	ErrConflictingExpectedClaims = errors.New("expected issuer or audience is set alongside AllowAnyIssuerAndAudience")
	ErrInvalidSecretKey          = errors.New("jwt secret key is unusable")
	ErrInvalidKeySet             = errors.New("jwt key set is unusable")
	ErrUnknownKeyID              = errors.New("no configured key for the token's key id")
	ErrMissingBearerToken        = errors.New("no bearer token in the authorization header")
	ErrMalformedToken            = errors.New("token is malformed")
	ErrUnexpectedAlgorithm       = errors.New("token is not signed with the algorithm the key derives")
	ErrInvalidSignature          = errors.New("token signature does not verify")
	ErrTokenExpired              = errors.New("token has expired")
	ErrTokenNotYetValid          = errors.New("token is not yet valid")
	ErrMissingClaim              = errors.New("token is missing a required claim")
	ErrInvalidClaim              = errors.New("token claim has the wrong type")
	ErrInvalidIssuer             = errors.New("token issuer is not the expected one")
	ErrInvalidAudience           = errors.New("token audience is not the expected one")
)

// Config configures a Verifier.
type Config struct {
	// SecretKeyBase64 is the base64 of the HMAC key, byte-identical to the JVM's
	// app.jwt.secret-key.
	SecretKeyBase64 string
	// KeySetJSON holds keyed secrets in the form NewKeySet reads. It may be
	// empty, in which case only tokens without a kid verify.
	KeySetJSON string
	// ExpectedIssuer is the full iss claim, which the JVM builds as the issuer
	// origin with /auth/authenticate appended.
	ExpectedIssuer string
	// ExpectedAudience is the issuer origin.
	ExpectedAudience string
	// AllowAnyIssuerAndAudience drops the iss and aud value checks, leaving only
	// the presence checks. It exists because a service that genuinely accepts
	// tokens from several origins needs a way to say so out loud; leaving the
	// two fields empty is not that way, because an unset field is far more often
	// an oversight than a decision, and the failure it causes is silent.
	//
	// It is refused alongside a populated ExpectedIssuer or ExpectedAudience:
	// the two state opposite intentions, and silently honouring one of them
	// would leave the configuration reading as though the other applied.
	AllowAnyIssuerAndAudience bool
	// Leeway absorbs clock skew between the minting and verifying hosts.
	Leeway time.Duration
	Now    func() time.Time
}

// Verifier parses and verifies tokens. It holds no per-request state and is
// safe for concurrent use.
type Verifier struct {
	keys             *KeySet
	parser           *jwt.Parser
	expectedIssuer   string
	expectedAudience string
}

// SecretKeyFromEnv reads the base64 secret from the environment variable Spring
// reads.
func SecretKeyFromEnv() (string, error) {
	secret := os.Getenv(SecretKeyEnvVar)
	if secret == "" {
		return "", fmt.Errorf("%w: %s is empty or unset", ErrMissingSecretKey, SecretKeyEnvVar)
	}
	return secret, nil
}

// DecodeSecretKey turns the base64 secret into the HMAC key bytes, matching the
// decoder the JVM hands app.jwt.secret-key to.
//
// That decoder is jjwt's Decoders.BASE64, which sizes its output from the count
// of alphabet characters rather than requiring a whole final quantum, so it
// accepts a value whose trailing "=" was stripped. The deployed secret is one:
// its length is 2 more than a multiple of 4. base64.StdEncoding requires the
// padding, which is why the JVM has run on this secret for as long as it has
// existed while every Go service refused to start against it.
//
// Padding and surrounding whitespace are the only tolerances. Anything outside
// the standard alphabet — a URL-safe -/_, interior whitespace, a stray
// character — still fails here, because two decoders that disagree about a
// secret's bytes produce services that verify none of each other's tokens, and
// that failure is silent where this one is not.
//
// Two deliberate divergences, both in the strict direction: jjwt drops
// non-alphabet characters at either end rather than only whitespace, and jjwt
// silently discards a trailing character that leaves a length 1 more than a
// multiple of 4. No base64 encoder emits either, so accepting them would only
// let a corrupted secret through as a shortened key.
func DecodeSecretKey(secret string) ([]byte, error) {
	trimmed := strings.TrimSpace(secret)
	if strings.HasSuffix(trimmed, "=") {
		return base64.StdEncoding.DecodeString(trimmed)
	}
	return base64.RawStdEncoding.DecodeString(trimmed)
}

// NewVerifier validates the configuration and returns a ready Verifier.
func NewVerifier(cfg Config) (*Verifier, error) {
	if cfg.SecretKeyBase64 == "" && strings.TrimSpace(cfg.KeySetJSON) == "" {
		return nil, fmt.Errorf("%w: SecretKeyBase64 is empty", ErrMissingSecretKey)
	}
	keys, err := NewKeySet(cfg.SecretKeyBase64, cfg.KeySetJSON)
	if err != nil {
		return nil, err
	}

	switch {
	case cfg.AllowAnyIssuerAndAudience && (cfg.ExpectedIssuer != "" || cfg.ExpectedAudience != ""):
		return nil, fmt.Errorf("%w: AllowAnyIssuerAndAudience is set alongside an expected value", ErrConflictingExpectedClaims)
	case !cfg.AllowAnyIssuerAndAudience && (cfg.ExpectedIssuer == "" || cfg.ExpectedAudience == ""):
		return nil, fmt.Errorf("%w: set both, or AllowAnyIssuerAndAudience to accept any", ErrMissingExpectedClaims)
	}

	options := []jwt.ParserOption{
		jwt.WithJSONNumber(),
		// A second, independent pin on the algorithm. The key function below is
		// the authoritative one — no key is ever handed to a different
		// algorithm — but a parser option that cannot be reached by a code path
		// that forgets to check is cheap insurance.
		jwt.WithValidMethods(keys.algorithms()),
	}
	if cfg.Leeway > 0 {
		options = append(options, jwt.WithLeeway(cfg.Leeway))
	}
	if cfg.Now != nil {
		options = append(options, jwt.WithTimeFunc(cfg.Now))
	}
	return &Verifier{
		keys:             keys,
		parser:           jwt.NewParser(options...),
		expectedIssuer:   cfg.ExpectedIssuer,
		expectedAudience: cfg.ExpectedAudience,
	}, nil
}

// AcceptedKeys names the keys this verifier accepts, by id only.
func (v *Verifier) AcceptedKeys() string {
	return v.keys.AcceptedKeys()
}

// VerifyAuthorizationHeader verifies the token carried by an Authorization
// header. The "Bearer " prefix is matched case-sensitively, as the JVM filter
// matches it.
func (v *Verifier) VerifyAuthorizationHeader(header string) (*Principal, error) {
	const scheme = "Bearer "
	if !strings.HasPrefix(header, scheme) {
		return nil, ErrMissingBearerToken
	}
	return v.Verify(header[len(scheme):])
}

// Verify checks the signature, the time window and the required claims, and
// returns the principal the claims describe.
func (v *Verifier) Verify(token string) (*Principal, error) {
	claims := jwt.MapClaims{}
	parsed, err := v.parser.ParseWithClaims(token, claims, v.keyFunc)
	if err != nil {
		// WithValidMethods rejects an algorithm no key uses before the key
		// function runs, and reports it as a signature failure. Re-running the
		// key function on the partially parsed token recovers the specific error
		// without matching on the library's message text.
		if parsed != nil && parsed.Method != nil {
			if _, keyErr := v.keyFunc(parsed); keyErr != nil {
				return nil, keyErr
			}
		}
		return nil, translateParseError(err)
	}
	return v.principalFrom(claims)
}

// keyFunc is the authoritative algorithm pin: the kid selects a configured key,
// and that key is handed only to the one variant its length derives, so no
// other algorithm — another HMAC variant, "none", anything asymmetric — can
// reach signature verification even if the parser option above were dropped.
func (v *Verifier) keyFunc(token *jwt.Token) (any, error) {
	key, err := v.keys.verificationKey(token.Header)
	if err != nil {
		return nil, err
	}
	if token.Method.Alg() != key.Method.Alg() {
		return nil, fmt.Errorf("%w: header says %q", ErrUnexpectedAlgorithm, token.Method.Alg())
	}
	return key.Secret, nil
}

func translateParseError(err error) error {
	// Order matters: the algorithm check runs inside the key function, and the
	// parser reports a key function failure as unverifiable, so it has to be
	// recognised before the coarser categories.
	switch {
	case errors.Is(err, ErrUnexpectedAlgorithm), errors.Is(err, ErrUnknownKeyID):
		return err
	case errors.Is(err, jwt.ErrTokenExpired):
		return fmt.Errorf("%w: %w", ErrTokenExpired, err)
	case errors.Is(err, jwt.ErrTokenNotValidYet):
		return fmt.Errorf("%w: %w", ErrTokenNotYetValid, err)
	case errors.Is(err, jwt.ErrTokenSignatureInvalid):
		return fmt.Errorf("%w: %w", ErrInvalidSignature, err)
	default:
		return fmt.Errorf("%w: %w", ErrMalformedToken, err)
	}
}

func (v *Verifier) principalFrom(claims jwt.MapClaims) (*Principal, error) {
	subject, err := requiredString(claims, ClaimSubject)
	if err != nil {
		return nil, err
	}
	issuer, err := requiredString(claims, ClaimIssuer)
	if err != nil {
		return nil, err
	}
	tokenID, err := requiredString(claims, ClaimTokenID)
	if err != nil {
		return nil, err
	}
	audience, err := requiredAudience(claims)
	if err != nil {
		return nil, err
	}
	notBefore, err := requiredTime(claims, ClaimNotBefore)
	if err != nil {
		return nil, err
	}
	expiresAt, err := requiredTime(claims, ClaimExpiresAt)
	if err != nil {
		return nil, err
	}
	issuedAt, err := optionalTime(claims, ClaimIssuedAt)
	if err != nil {
		return nil, err
	}
	roles, err := optionalStrings(claims, ClaimRoles)
	if err != nil {
		return nil, err
	}
	userID, err := optionalInt(claims, ClaimUserID)
	if err != nil {
		return nil, err
	}
	profileID, err := optionalInt(claims, ClaimProfileID)
	if err != nil {
		return nil, err
	}

	if v.expectedIssuer != "" && issuer != v.expectedIssuer { // presence is always required above
		return nil, fmt.Errorf("%w: %q", ErrInvalidIssuer, issuer)
	}
	if v.expectedAudience != "" && !contains(audience, v.expectedAudience) {
		return nil, fmt.Errorf("%w: %v", ErrInvalidAudience, audience)
	}

	return &Principal{
		Subject:   subject,
		Roles:     roles,
		UserID:    userID,
		ProfileID: profileID,
		Issuer:    issuer,
		Audience:  audience,
		TokenID:   tokenID,
		IssuedAt:  issuedAt,
		NotBefore: notBefore,
		ExpiresAt: expiresAt,
	}, nil
}

func requiredString(claims jwt.MapClaims, name string) (string, error) {
	raw, present := claims[name]
	if !present || raw == nil {
		return "", fmt.Errorf("%w: %s", ErrMissingClaim, name)
	}
	value, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("%w: %s is not a string", ErrInvalidClaim, name)
	}
	if value == "" {
		return "", fmt.Errorf("%w: %s is empty", ErrMissingClaim, name)
	}
	return value, nil
}

func requiredAudience(claims jwt.MapClaims) ([]string, error) {
	raw, present := claims[ClaimAudience]
	if !present || raw == nil {
		return nil, fmt.Errorf("%w: %s", ErrMissingClaim, ClaimAudience)
	}
	// The JVM writes a bare string; the specification also allows an array, and
	// a token that took a detour through another library may carry one.
	switch value := raw.(type) {
	case string:
		if value == "" {
			return nil, fmt.Errorf("%w: %s is empty", ErrMissingClaim, ClaimAudience)
		}
		return []string{value}, nil
	case []any:
		audience := make([]string, 0, len(value))
		for _, entry := range value {
			text, ok := entry.(string)
			if !ok {
				return nil, fmt.Errorf("%w: %s holds a non-string", ErrInvalidClaim, ClaimAudience)
			}
			audience = append(audience, text)
		}
		if len(audience) == 0 {
			return nil, fmt.Errorf("%w: %s is empty", ErrMissingClaim, ClaimAudience)
		}
		return audience, nil
	default:
		return nil, fmt.Errorf("%w: %s is neither a string nor an array", ErrInvalidClaim, ClaimAudience)
	}
}

func requiredTime(claims jwt.MapClaims, name string) (time.Time, error) {
	if raw, present := claims[name]; !present || raw == nil {
		return time.Time{}, fmt.Errorf("%w: %s", ErrMissingClaim, name)
	}
	return optionalTime(claims, name)
}

func optionalTime(claims jwt.MapClaims, name string) (time.Time, error) {
	raw, present := claims[name]
	if !present || raw == nil {
		return time.Time{}, nil
	}
	seconds, err := toInt64(raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: %s is not a numeric date: %w", ErrInvalidClaim, name, err)
	}
	return time.Unix(seconds, 0).UTC(), nil
}

func optionalInt(claims jwt.MapClaims, name string) (*int64, error) {
	raw, present := claims[name]
	if !present || raw == nil {
		return nil, nil
	}
	value, err := toInt64(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %s is not an integer: %w", ErrInvalidClaim, name, err)
	}
	return &value, nil
}

func optionalStrings(claims jwt.MapClaims, name string) ([]string, error) {
	raw, present := claims[name]
	if !present || raw == nil {
		return nil, nil
	}
	entries, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("%w: %s is not an array", ErrInvalidClaim, name)
	}
	values := make([]string, 0, len(entries))
	for _, entry := range entries {
		text, ok := entry.(string)
		if !ok {
			return nil, fmt.Errorf("%w: %s holds a non-string", ErrInvalidClaim, name)
		}
		values = append(values, text)
	}
	return values, nil
}

// toInt64 handles both number representations the parser can produce: a
// json.Number under WithJSONNumber, and a float64 for claims built in memory.
func toInt64(raw any) (int64, error) {
	switch value := raw.(type) {
	case json.Number:
		return value.Int64()
	case float64:
		return int64(value), nil
	case int64:
		return value, nil
	case int:
		return int64(value), nil
	default:
		return 0, fmt.Errorf("unexpected type %T", raw)
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
