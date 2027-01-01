package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"libs/backend/shared/auth/authtest"
	"libs/backend/shared/auth/authz"
)

// accountStore holds the caller's account as it is now, whatever the token
// says, and counts the writes that reach storage.
type accountStore struct {
	stubStore
	caller  Caller
	readErr error
	writes  *int
}

func (s accountStore) CallerByUserID(context.Context, int64) (Caller, error) {
	return s.caller, s.readErr
}

func (s accountStore) CreateUser(context.Context, string, string, int64) (User, error) {
	*s.writes++
	return fixtureUser(), nil
}

func (s accountStore) UpdateUser(context.Context, int64, string, string, int64) (User, error) {
	*s.writes++
	return fixtureUser(), nil
}

func (s accountStore) DeleteUser(context.Context, int64) error {
	*s.writes++
	return nil
}

func (s accountStore) GrantRolesToUser(context.Context, int64, []int64, int64) (User, error) {
	*s.writes++
	return fixtureUser(), nil
}

func (s accountStore) RevokeRolesFromUser(context.Context, int64, []int64, int64) (User, error) {
	*s.writes++
	return fixtureUser(), nil
}

func (s accountStore) CreateRole(context.Context, string, string, int64) (Role, error) {
	*s.writes++
	return fixtureRole(), nil
}

func (s accountStore) UpdateRole(context.Context, int64, string, string, int64) (Role, error) {
	*s.writes++
	return fixtureRole(), nil
}

func (s accountStore) DeleteRole(context.Context, int64) error {
	*s.writes++
	return nil
}

func (s accountStore) GrantUsersToRole(context.Context, int64, []int64, int64) (Role, error) {
	*s.writes++
	return fixtureRole(), nil
}

func (s accountStore) RevokeUsersFromRole(context.Context, int64, []int64, int64) (Role, error) {
	*s.writes++
	return fixtureRole(), nil
}

// apiCases is every served operation under the two API prefixes, read from the
// server rather than from a list, so a route with no case fails here.
func apiCases(t *testing.T) []parityCase {
	t.Helper()
	server, err := NewServer(ServerConfig{Store: stubStore{}, Verifier: parityVerifier(t), Minter: parityMinter(t)})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	var cases []parityCase
	for _, operation := range server.Operations() {
		if !strings.HasPrefix(operation.Pattern, "/api/") {
			continue
		}
		matched := false
		for _, tc := range parityCases() {
			mux := http.NewServeMux()
			mux.HandleFunc(operation.Method+" "+operation.Pattern, func(http.ResponseWriter, *http.Request) {
				matched = true
			})
			mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(tc.method, tc.path, nil))
			if matched {
				cases = append(cases, tc)
				break
			}
		}
		if !matched {
			t.Fatalf("no case drives %s %s", operation.Method, operation.Pattern)
		}
	}
	return cases
}

func storedAccount(emailAddress string, roles ...string) Caller {
	caller := Caller{EmailAddress: emailAddress, Status: statusActive}
	for _, name := range roles {
		caller.Grants = append(caller.Grants, Grant{RoleID: stubRoleID(name), Name: name})
	}
	return caller
}

// drive runs one case against one state of the account and reports the answer
// and how many writes reached storage.
func drive(t *testing.T, tc parityCase, claims authtest.Claims, store accountStore) (*httptest.ResponseRecorder, int) {
	t.Helper()
	writes := 0
	store.writes = &writes
	response := httptest.NewRecorder()
	parityServer(t, store).ServeHTTP(response, tc.request(t, mint(t, claims)))
	return response, writes
}

func TestADemotedAdminIsRefusedAtOnce(t *testing.T) {
	for _, tc := range apiCases(t) {
		if tc.rule == authz.RuleAuthenticated || tc.path == "/api/users/email/"+adminEmail {
			continue
		}
		t.Run(tc.operation, func(t *testing.T) {
			response, writes := drive(t, tc, admin().claims, accountStore{caller: storedAccount(adminEmail, "USER")})

			if response.Code != http.StatusForbidden {
				t.Errorf("status = %d, want 403 (body %q)", response.Code, response.Body.String())
			}
			assertForbiddenShape(t, response)
			if writes != 0 {
				t.Errorf("%d writes reached storage", writes)
			}
		})
	}
}

func TestACallerWhoseAccountNoLongerStandsIsRefused(t *testing.T) {
	disabled := storedAccount(adminEmail, "ADMIN")
	disabled.Status = "DISABLED"

	for name, store := range map[string]accountStore{
		"deleted":  {readErr: ErrUserNotFound},
		"disabled": {caller: disabled},
		"renamed":  {caller: storedAccount("renamed@jdw.com", "ADMIN")},
	} {
		for _, tc := range apiCases(t) {
			t.Run(name+"/"+tc.operation, func(t *testing.T) {
				response, writes := drive(t, tc, admin().claims, store)

				if response.Code != http.StatusUnauthorized {
					t.Errorf("status = %d, want 401 (body %q)", response.Code, response.Body.String())
				}
				assertUnauthorizedShape(t, response)
				if writes != 0 {
					t.Errorf("%d writes reached storage", writes)
				}
			})
		}
	}
}

func TestATokenNamingNoAccountIsRefused(t *testing.T) {
	claims := admin().claims
	claims.UserID = nil

	for _, tc := range apiCases(t) {
		t.Run(tc.operation, func(t *testing.T) {
			response, writes := drive(t, tc, claims, accountStore{caller: storedAccount(adminEmail, "ADMIN")})

			if response.Code != http.StatusUnauthorized || writes != 0 {
				t.Errorf("status = %d, writes = %d; want 401 and none", response.Code, writes)
			}
		})
	}
}

func TestACallerWhoCannotBeReadIsRefused(t *testing.T) {
	for _, tc := range apiCases(t) {
		t.Run(tc.operation, func(t *testing.T) {
			response, writes := drive(t, tc, admin().claims, accountStore{readErr: errStoreUnavailable})

			if response.Code != http.StatusInternalServerError {
				t.Errorf("status = %d, want 500 (body %q)", response.Code, response.Body.String())
			}
			if !strings.Contains(response.Body.String(), `"error":"Internal Server Error"`) {
				t.Errorf("body = %q, want the container error", response.Body.String())
			}
			if writes != 0 {
				t.Errorf("%d writes reached storage", writes)
			}
		})
	}
}

func TestANewlyGivenRoleWorksAtOnce(t *testing.T) {
	// The token was minted before the grant, so it claims the ordinary role.
	claims := admin().claims
	claims.Roles = []string{"USER"}

	for _, tc := range apiCases(t) {
		t.Run(tc.operation, func(t *testing.T) {
			response, _ := drive(t, tc, claims, accountStore{caller: storedAccount(adminEmail, "ADMIN")})

			// The by-email case names another address, which an ADMIN may read.
			if response.Code != tc.successStatus {
				t.Errorf("status = %d, want %d (body %q)", response.Code, tc.successStatus, response.Body.String())
			}
		})
	}
}
