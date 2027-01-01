package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

var (
	atLimitPassword   = "Aa1!" + strings.Repeat("x", 68) // gitleaks:allow
	overLimitPassword = atLimitPassword + "y"
	// 44 characters, 84 bytes.
	overLimitInBytesOnly = "Aa1!" + strings.Repeat("é", 40)
	// 38 characters, 72 bytes.
	atLimitInBytes = "Aa1!" + strings.Repeat("é", 34)
)

type passwordWrite struct {
	method, path string
	success      int
}

var passwordWrites = []passwordWrite{
	{http.MethodPost, "/auth/user", http.StatusCreated},
	{http.MethodPost, "/api/users", http.StatusCreated},
	{http.MethodPut, "/api/users/1", http.StatusOK},
}

func passwordBody(password, currentPassword string) string {
	encoded, err := json.Marshal(map[string]string{
		"emailAddress": "new@jdw.com", "password": password, "currentPassword": currentPassword,
	})
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

func sendAsAdmin(t *testing.T, store Store, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	if !strings.HasPrefix(path, "/auth/") {
		request.Header.Set("Authorization", "Bearer "+mint(t, admin().claims))
	}
	recorder := httptest.NewRecorder()
	parityServer(t, store).ServeHTTP(recorder, request)
	return recorder
}

func passwordStore(stored string) updateStore {
	writes := 0
	return updateStore{
		hashes: map[int64]string{adminUserID: mustHash(stored), selfUserID: mustHash(stored)},
		writes: &writes,
	}
}

func assertRefusal(t *testing.T, got *httptest.ResponseRecorder, want string) {
	t.Helper()
	if got.Code != http.StatusBadRequest || strings.TrimSpace(got.Body.String()) != want {
		t.Errorf("got %d %s, want 400 %s", got.Code, got.Body, want)
	}
}

func TestANewPasswordOverTheByteLimitIsRefused(t *testing.T) {
	for _, write := range passwordWrites {
		for name, password := range map[string]string{
			"single-byte": overLimitPassword, "multi-byte": overLimitInBytesOnly,
		} {
			t.Run(write.method+" "+write.path+" "+name, func(t *testing.T) {
				store := passwordStore(fixturePassword)
				got := sendAsAdmin(t, store, write.method, write.path, passwordBody(password, fixturePassword))
				assertRefusal(t, got, `{"password":"Password must be at most 72 bytes long"}`)
				if *store.writes != 0 {
					t.Error("a refused password was written")
				}
			})
		}
	}
}

func TestANewPasswordAtTheByteLimitIsAccepted(t *testing.T) {
	for _, write := range passwordWrites {
		got := sendAsAdmin(t, passwordStore(fixturePassword), write.method, write.path,
			passwordBody(atLimitPassword, fixturePassword))
		if got.Code != write.success {
			t.Errorf("%s %s answered %d %s", write.method, write.path, got.Code, got.Body)
		}
		got = sendAsAdmin(t, passwordStore(fixturePassword), write.method, write.path,
			passwordBody(atLimitInBytes, fixturePassword))
		want, err := json.Marshal(map[string]string{"password": passwordRequirements})
		if err != nil {
			t.Fatal(err)
		}
		assertRefusal(t, got, string(want))
	}
}

func TestAnAccountWithALongerPasswordStillSignsInAndCanReplaceIt(t *testing.T) {
	// A hash stored for a longer password covers its first 72 bytes.
	hash := mustHash(atLimitPassword)
	if !passwordMatches(hash, overLimitPassword) {
		t.Fatal("a longer password no longer matches its stored hash")
	}
	body := passwordBody(fixturePassword, overLimitPassword)
	got := sendAsAdmin(t, passwordStore(atLimitPassword), http.MethodPut, "/api/users/1", body)
	if got.Code != http.StatusOK {
		t.Errorf("replacing a longer password answered %d %s", got.Code, got.Body)
	}
	signIn := UserRequest{EmailAddress: new(selfEmail), Password: new(overLimitPassword)}
	if fields := signIn.Validate(); len(fields) != 0 {
		t.Errorf("signing in with a longer password is refused: %v", fields)
	}
}
