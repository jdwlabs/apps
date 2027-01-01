package auth

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/golang-jwt/jwt/v5"
)

// The variables that configure keyed secrets, resolved by Spring as
// app.jwt.key-set and app.jwt.signing-key-id.
const (
	KeySetEnvVar       = "UR_JWT_KEYS"
	SigningKeyIDEnvVar = "UR_JWT_SIGNING_KEY_ID"
)

const (
	headerKeyID = "kid"
	fieldSecret = "secret"
)

// A key id is published in every token header. The length limit is below the
// shortest encoding of an accepted secret (43 characters), so a secret pasted
// into the id by mistake is refused rather than published.
var keyIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,32}$`)

// Key is one HMAC secret and the single algorithm it is used with. ID is empty
// for the unkeyed secret, whose tokens carry no kid.
type Key struct {
	ID     string
	Secret []byte
	Method *jwt.SigningMethodHMAC
}

// KeySet is every secret a service accepts.
type KeySet struct {
	unkeyed *Key
	byID    map[string]Key
}

// KeyMaterialFromEnv reads the unkeyed secret and the key set. Either may be
// empty, not both.
func KeyMaterialFromEnv() (secret, keySet string, err error) {
	secret = os.Getenv(SecretKeyEnvVar)
	keySet = strings.TrimSpace(os.Getenv(KeySetEnvVar))
	if secret == "" && keySet == "" {
		return "", "", fmt.Errorf("%w: %s is empty or unset", ErrMissingSecretKey, SecretKeyEnvVar)
	}
	return secret, keySet, nil
}

// NewKeySet builds the set from the unkeyed secret and the JSON array of keyed
// ones, `[{"kid":"...","secret":"<base64>"}]`. Errors never quote the input:
// any part of it may be a secret.
func NewKeySet(secretBase64, keySetJSON string) (*KeySet, error) {
	set := &KeySet{byID: map[string]Key{}}

	if secretBase64 != "" {
		secret, err := DecodeSecretKey(secretBase64)
		if err != nil {
			return nil, fmt.Errorf("%w: not base64: %w", ErrInvalidSecretKey, err)
		}
		method, err := SigningMethodForKey(secret)
		if err != nil {
			return nil, err
		}
		set.unkeyed = &Key{Secret: secret, Method: method}
	}

	if strings.TrimSpace(keySetJSON) != "" {
		entries, err := parseKeyEntries(keySetJSON)
		if err != nil {
			return nil, err
		}
		for position, entry := range entries {
			key, err := keyFromEntry(entry)
			if err != nil {
				return nil, fmt.Errorf("%w: entry %d: %w", ErrInvalidKeySet, position, err)
			}
			if _, duplicate := set.byID[key.ID]; duplicate {
				return nil, fmt.Errorf("%w: entry %d repeats a kid", ErrInvalidKeySet, position)
			}
			// Under two names, retiring one would leave the secret accepted.
			if set.unkeyed != nil && bytes.Equal(set.unkeyed.Secret, key.Secret) {
				return nil, fmt.Errorf("%w: kid %s holds the same secret as the unnamed key", ErrInvalidKeySet, key.ID)
			}
			for _, other := range set.byID {
				if bytes.Equal(other.Secret, key.Secret) {
					return nil, fmt.Errorf("%w: kids %s and %s hold the same secret", ErrInvalidKeySet, other.ID, key.ID)
				}
			}
			set.byID[key.ID] = key
		}
	}

	if set.unkeyed == nil && len(set.byID) == 0 {
		return nil, fmt.Errorf("%w: no secret is configured", ErrMissingSecretKey)
	}
	return set, nil
}

// AcceptedKeys names the keys tokens are verified against, by id only, in an
// order that lets two services' logs be compared.
func (s *KeySet) AcceptedKeys() string {
	ids := make([]string, 0, len(s.byID))
	for id := range s.byID {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	switch {
	case len(ids) == 0:
		return "unnamed key only"
	case s.unkeyed != nil:
		ids = append([]string{"unnamed key"}, ids...)
	}
	return strings.Join(ids, ", ")
}

// SigningKey returns the key to mint with. An empty id selects the unkeyed
// secret.
func (s *KeySet) SigningKey(id string) (Key, error) {
	if id == "" {
		if s.unkeyed == nil {
			return Key{}, fmt.Errorf("%w: %s is unset and there is no %s to fall back to",
				ErrMissingSecretKey, SigningKeyIDEnvVar, SecretKeyEnvVar)
		}
		return *s.unkeyed, nil
	}
	key, found := s.byID[id]
	if !found {
		return Key{}, fmt.Errorf("%w: %s names no key in %s", ErrInvalidKeySet, SigningKeyIDEnvVar, KeySetEnvVar)
	}
	return key, nil
}

// verificationKey resolves the one key a token header may be checked against.
// A token with a kid is never tried against the unkeyed secret, and a token
// without one is never tried against a keyed secret.
func (s *KeySet) verificationKey(header map[string]any) (Key, error) {
	// A null kid is an absent one, as jjwt reads it.
	raw := header[headerKeyID]
	if raw == nil {
		if s.unkeyed == nil {
			return Key{}, fmt.Errorf("%w: the token carries no kid", ErrUnknownKeyID)
		}
		return *s.unkeyed, nil
	}
	id, _ := raw.(string)
	key, found := s.byID[id]
	if !found {
		return Key{}, ErrUnknownKeyID
	}
	return key, nil
}

func (s *KeySet) algorithms() []string {
	var algorithms []string
	if s.unkeyed != nil {
		algorithms = append(algorithms, s.unkeyed.Method.Alg())
	}
	for _, key := range s.byID {
		algorithms = append(algorithms, key.Method.Alg())
	}
	return algorithms
}

func keyFromEntry(entry map[string]string) (Key, error) {
	for name := range entry {
		if name != headerKeyID && name != fieldSecret {
			return Key{}, errors.New("has a field other than kid and secret")
		}
	}
	id := entry[headerKeyID]
	if !keyIDPattern.MatchString(id) {
		return Key{}, errors.New("kid must be 1 to 32 characters of A-Z, a-z, 0-9, '.', '_' or '-'")
	}
	encoded := strings.TrimSpace(entry[fieldSecret])
	// Go's base64 decoder skips line breaks; the JVM's does not.
	if strings.ContainsAny(encoded, "\r\n") {
		return Key{}, errors.New("secret is not base64")
	}
	secret, err := DecodeSecretKey(encoded)
	if err != nil {
		return Key{}, errors.New("secret is not base64")
	}
	method, err := SigningMethodForKey(secret)
	if err != nil {
		return Key{}, fmt.Errorf("secret is shorter than %d bytes", minKeyBytes)
	}
	return Key{ID: id, Secret: secret, Method: method}, nil
}

// parseKeyEntries reads token by token because encoding/json keeps the last of
// a repeated field and matches names case-insensitively, either of which would
// accept a key set the JVM reads differently.
func parseKeyEntries(raw string) ([]map[string]string, error) {
	malformed := fmt.Errorf("%w: %s is not a JSON array of objects with string fields", ErrInvalidKeySet, KeySetEnvVar)
	decoder := json.NewDecoder(strings.NewReader(raw))
	expect := func(delimiter json.Delim) bool {
		token, err := decoder.Token()
		return err == nil && token == delimiter
	}
	text := func() (string, bool) {
		token, err := decoder.Token()
		value, isString := token.(string)
		return value, err == nil && isString
	}

	if !expect('[') {
		return nil, malformed
	}
	var entries []map[string]string
	for decoder.More() {
		if !expect('{') {
			return nil, malformed
		}
		entry := map[string]string{}
		for decoder.More() {
			name, nameOK := text()
			value, valueOK := text()
			if _, repeated := entry[name]; repeated || !nameOK || !valueOK {
				return nil, malformed
			}
			entry[name] = value
		}
		if !expect('}') {
			return nil, malformed
		}
		entries = append(entries, entry)
	}
	if !expect(']') {
		return nil, malformed
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, malformed
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("%w: %s holds no key", ErrInvalidKeySet, KeySetEnvVar)
	}
	return entries, nil
}
