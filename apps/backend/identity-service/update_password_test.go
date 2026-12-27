package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	adminPassword = "Overseer9#" // gitleaks:allow
	wrongPassword = "Nemesis7?"  // gitleaks:allow
	newPassword   = "Replacement3$"
	// legacyPassword fails today's policy, as a password stored before it may.
	legacyPassword = "legacy"
)

// updateStore holds a stored hash per acting user and records every write.
type updateStore struct {
	stubStore
	hashes      map[int64]string
	targetGone  bool
	nameIsTaken bool
	writes      *int
}

func (s updateStore) UserByID(context.Context, int64) (User, error) {
	if s.targetGone {
		return User{}, ErrUserNotFound
	}
	return fixtureUser(), nil
}

func (s updateStore) PasswordHashByUserID(_ context.Context, userID int64) (string, error) {
	hash, ok := s.hashes[userID]
	if !ok {
		return "", ErrUserNotFound
	}
	return hash, nil
}

func (s updateStore) UpdateUser(context.Context, int64, string, string, int64) (User, error) {
	*s.writes++
	if s.nameIsTaken {
		return User{}, ErrNameTaken
	}
	return fixtureUser(), nil
}

func updateBodyWith(currentPassword *string) string {
	body := map[string]string{"emailAddress": "new@jdw.com", "password": newPassword}
	if currentPassword != nil {
		body["currentPassword"] = *currentPassword
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

func TestAnUpdateRequiresTheCallersOwnPassword(t *testing.T) {
	const (
		mandatory = `{"currentPassword":"currentPassword is mandatory"}`
		incorrect = `{"currentPassword":"current password is incorrect"}`
	)
	hashes := map[int64]string{
		selfUserID:     fixturePasswordHash,
		adminUserID:    mustHash(adminPassword),
		strangerUserID: fixturePasswordHash,
	}
	withOwnHash := func(hash string) map[int64]string {
		changed := maps.Clone(hashes)
		changed[selfUserID] = hash
		return changed
	}

	for _, tc := range []struct {
		name       string
		caller     principal
		current    *string
		store      updateStore
		wantStatus int
		wantBody   string
		wantWrites int
		// wantOutcome is empty where the password is never compared.
		wantOutcome string
	}{
		{name: "own account, missing", caller: self(), wantStatus: 400, wantBody: mandatory},
		{name: "own account, empty", caller: self(), current: ptr(""), wantStatus: 400, wantBody: mandatory},
		{name: "own account, blank", caller: self(), current: ptr("   "), wantStatus: 400, wantBody: mandatory},
		{
			name: "own account, wrong", caller: self(), current: ptr(wrongPassword),
			wantStatus: 400, wantBody: incorrect, wantOutcome: "refused",
		},
		{
			name: "own account, right", caller: self(), current: ptr(fixturePassword),
			wantStatus: 200, wantWrites: 1, wantOutcome: "accepted",
		},
		{
			name: "own account, right but older than the policy", caller: self(), current: ptr(legacyPassword),
			store:      updateStore{hashes: withOwnHash(mustHash(legacyPassword))},
			wantStatus: 200, wantWrites: 1, wantOutcome: "accepted",
		},
		{
			name: "admin with the target's password", caller: admin(), current: ptr(fixturePassword),
			wantStatus: 400, wantBody: incorrect, wantOutcome: "refused",
		},
		{
			name: "admin with their own password", caller: admin(), current: ptr(adminPassword),
			wantStatus: 200, wantWrites: 1, wantOutcome: "accepted",
		},
		{name: "another non-admin", caller: stranger(), current: ptr(fixturePassword), wantStatus: 403},
		{name: "another non-admin, wrong", caller: stranger(), current: ptr(wrongPassword), wantStatus: 403},
		{
			name: "unusable stored hash", caller: self(), current: ptr(fixturePassword),
			store:      updateStore{hashes: withOwnHash("not-a-hash")},
			wantStatus: 400, wantBody: incorrect, wantOutcome: "refused",
		},
		{
			name: "empty stored hash", caller: self(), current: ptr(fixturePassword),
			store:      updateStore{hashes: withOwnHash("")},
			wantStatus: 400, wantBody: incorrect, wantOutcome: "refused",
		},
		{
			name: "caller with no stored row", caller: admin(), current: ptr(adminPassword),
			store:      updateStore{hashes: map[int64]string{}},
			wantStatus: 400, wantBody: incorrect, wantOutcome: "refused",
		},
		{
			name: "duplicate address, wrong", caller: self(), current: ptr(wrongPassword),
			store:      updateStore{nameIsTaken: true},
			wantStatus: 400, wantBody: incorrect, wantOutcome: "refused",
		},
		{
			name: "missing target", caller: admin(), current: ptr(wrongPassword),
			store: updateStore{targetGone: true}, wantStatus: 404,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			written := captureTheServiceLog(t)
			writes := 0
			store := tc.store
			store.writes = &writes
			if store.hashes == nil {
				store.hashes = hashes
			}

			request := httptest.NewRequest(http.MethodPut, "/api/users/1",
				strings.NewReader(updateBodyWith(tc.current)))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Authorization", "Bearer "+mint(t, tc.caller.claims))
			response := httptest.NewRecorder()
			parityServer(t, store).ServeHTTP(response, request)

			if response.Code != tc.wantStatus {
				t.Errorf("status = %d, want %d (body %q)", response.Code, tc.wantStatus, response.Body.String())
			}
			if got := strings.TrimSpace(response.Body.String()); tc.wantBody != "" && got != tc.wantBody {
				t.Errorf("body = %q, want %q", got, tc.wantBody)
			}
			if writes != tc.wantWrites {
				t.Errorf("writes = %d, want %d", writes, tc.wantWrites)
			}

			logged := written.String()
			for _, secret := range []string{fixturePassword, adminPassword, wrongPassword, newPassword, legacyPassword} {
				if strings.Contains(logged, secret) {
					t.Errorf("a log line carries a password: %s", logged)
				}
			}
			checks := strings.Count(logged, "a credential change was checked")
			if tc.wantOutcome == "" {
				if checks != 0 {
					t.Errorf("a check was logged where none was made: %s", logged)
				}
				return
			}
			wantLine := fmt.Sprintf(`"actorUserId":%d,"targetUserId":%d,"outcome":%q}`,
				*tc.caller.claims.UserID, selfUserID, tc.wantOutcome)
			if checks != 1 || !strings.Contains(logged, wantLine) {
				t.Errorf("log = %s, want one line ending %s", logged, wantLine)
			}
		})
	}
}

func TestAnUpdateRequestPrintsAndLogsNeitherPassword(t *testing.T) {
	written := captureTheServiceLog(t)
	request := UserUpdateRequest{
		UserRequest:     UserRequest{EmailAddress: ptr("new@jdw.com"), Password: ptr(newPassword)},
		CurrentPassword: ptr(fixturePassword),
	}

	slog.Info("a request", "request", request, "pointer", &request)
	printed := fmt.Sprintf("%v %+v %s", request, &request, request) + written.String()

	for _, secret := range []string{newPassword, fixturePassword} {
		if strings.Contains(printed, secret) {
			t.Errorf("a password was printed: %s", printed)
		}
	}
	if !strings.Contains(printed, `"currentPassword":"***"`) {
		t.Errorf("the logged request does not show the redacted field: %s", printed)
	}
}
