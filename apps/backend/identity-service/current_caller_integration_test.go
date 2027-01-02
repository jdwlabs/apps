package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"libs/backend/shared/auth"
	"libs/backend/shared/auth/authtest"
	"libs/backend/shared/auth/authz"
)

// The check a write repeats inside its transaction, against real locks.

func adminGuard(t *testing.T, store *PostgresStore, email string) (context.Context, User) {
	t.Helper()
	// An already encoded hash: the crossing rounds make hundreds of admins.
	user, err := store.CreateUser(t.Context(), email, fixturePasswordHash, registrationRequesterID)
	if err != nil {
		t.Fatalf("CreateUser %s: %v", email, err)
	}
	if _, err := store.GrantRolesToUser(t.Context(), user.ID, []int64{elevatedRoleID}, user.ID); err != nil {
		t.Fatalf("GrantRolesToUser: %v", err)
	}
	guard := &callerGuard{
		principal: auth.Principal{Subject: email, UserID: &user.ID},
		rule:      authz.RuleAdmin,
	}
	return context.WithValue(t.Context(), callerGuardKey{}, guard), user
}

func exec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func TestAWriteSeesACallerWhoChangedAfterTheRequestWasAdmitted(t *testing.T) {
	store, pool := newTestStore(t)
	for name, tc := range map[string]struct {
		change string
		want   error
	}{
		"revoked":  {"DELETE FROM auth.users_roles WHERE user_id = $1", errCallerForbidden},
		"disabled": {"UPDATE auth.users SET status = 'DISABLED' WHERE user_id = $1", errCallerUnknown},
		"renamed":  {"UPDATE auth.users SET email_address = 'x' || email_address WHERE user_id = $1", errCallerUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, user := adminGuard(t, store, "late-"+name+"@jdw.com")
			exec(t, pool, tc.change, user.ID)

			_, err := store.CreateRole(ctx, "LATE-"+name, "never written", user.ID)

			if !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
			assertRowCount(t, pool, "SELECT count(*) FROM auth.roles WHERE created_by_user_id = $1", user.ID, 0)
		})
	}
}

func TestAWriteWaitsForARevocationStillInFlight(t *testing.T) {
	// Without the lock the write would read the grant the revocation is about to
	// remove, and commit after it.
	store, pool := newTestStore(t)
	ctx, user := adminGuard(t, store, "in-flight@jdw.com")

	revocation, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	defer func() { _ = revocation.Rollback(context.Background()) }()
	if _, err := revocation.Exec(t.Context(),
		"DELETE FROM auth.users_roles WHERE user_id = $1", user.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}

	written := make(chan error, 1)
	go func() {
		_, err := store.CreateRole(ctx, "IN-FLIGHT", "never written", user.ID)
		written <- err
	}()
	select {
	case err := <-written:
		t.Fatalf("the write did not wait for the revocation, err = %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	if err := revocation.Commit(t.Context()); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if err := <-written; !errors.Is(err, errCallerForbidden) {
		t.Errorf("err = %v, want %v", err, errCallerForbidden)
	}
}

func TestAWriteWaitsForAChangeToTheCallersAccountStillInFlight(t *testing.T) {
	store, pool := newTestStore(t)
	ctx, user := adminGuard(t, store, "disabling@jdw.com")

	disabling, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	defer func() { _ = disabling.Rollback(context.Background()) }()
	if _, err := disabling.Exec(t.Context(),
		"UPDATE auth.users SET status = 'DISABLED' WHERE user_id = $1", user.ID); err != nil {
		t.Fatalf("disable: %v", err)
	}

	written := make(chan error, 1)
	go func() {
		_, err := store.CreateRole(ctx, "DISABLING", "never written", user.ID)
		written <- err
	}()
	select {
	case err := <-written:
		t.Fatalf("the write did not wait for the change, err = %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	if err := disabling.Commit(t.Context()); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if err := <-written; !errors.Is(err, errCallerUnknown) {
		t.Errorf("err = %v, want %v", err, errCallerUnknown)
	}
}

// lateRevocation takes the elevated role from the caller after the request has
// been admitted and before the write begins.
type lateRevocation struct {
	*PostgresStore
	revoke func(context.Context)
}

func (s lateRevocation) GrantRolesToUser(ctx context.Context, userID int64, ids []int64, actor int64) (User, error) {
	s.revoke(ctx)
	return s.PostgresStore.GrantRolesToUser(ctx, userID, ids, actor)
}

func (s lateRevocation) RevokeRolesFromUser(ctx context.Context, userID int64, ids []int64, actor int64) (User, error) {
	s.revoke(ctx)
	return s.PostgresStore.RevokeRolesFromUser(ctx, userID, ids, actor)
}

func (s lateRevocation) GrantUsersToRole(ctx context.Context, roleID int64, ids []int64, actor int64) (Role, error) {
	s.revoke(ctx)
	return s.PostgresStore.GrantUsersToRole(ctx, roleID, ids, actor)
}

func (s lateRevocation) RevokeUsersFromRole(ctx context.Context, roleID int64, ids []int64, actor int64) (Role, error) {
	s.revoke(ctx)
	return s.PostgresStore.RevokeUsersFromRole(ctx, roleID, ids, actor)
}

func TestLosingTheElevatedRoleBeforeTheWriteRefusesAnElevatedChange(t *testing.T) {
	// The caller stays a MANAGER, so the operation's own rule still passes and
	// only the elevated-role check can refuse.
	store, pool := newTestStore(t)
	managerRole := roleIDByName(t, store, "MANAGER")

	for name, path := range map[string]func(targetID int64) string{
		"grant-to-user":    func(id int64) string { return fmt.Sprintf("/api/users/%d/roles/grant", id) },
		"revoke-from-user": func(id int64) string { return fmt.Sprintf("/api/users/%d/roles/revoke", id) },
		"grant-to-role":    func(int64) string { return fmt.Sprintf("/api/roles/%d/users/grant", elevatedRoleID) },
		"revoke-from-role": func(int64) string { return fmt.Sprintf("/api/roles/%d/users/revoke", elevatedRoleID) },
	} {
		t.Run(name, func(t *testing.T) {
			_, caller := adminGuard(t, store, "late-elevated-"+name+"@jdw.com")
			if _, err := store.GrantRolesToUser(t.Context(), caller.ID, []int64{managerRole}, caller.ID); err != nil {
				t.Fatalf("GrantRolesToUser: %v", err)
			}
			target := createUserFor(t, store, "late-target-"+name+"@jdw.com")
			if strings.HasPrefix(name, "revoke") {
				exec(t, pool, `INSERT INTO auth.users_roles (user_id, role_id, created_by_user_id, created_time)
					VALUES ($1, $2, $1, now())`, target.ID, elevatedRoleID)
			}
			server := parityServer(t, lateRevocation{PostgresStore: store, revoke: func(context.Context) {
				exec(t, pool, "DELETE FROM auth.users_roles WHERE user_id = $1 AND role_id = $2",
					caller.ID, elevatedRoleID)
			}})

			body := fmt.Sprintf("[%d]", elevatedRoleID)
			if strings.HasSuffix(name, "-role") {
				body = fmt.Sprintf("[%d]", target.ID)
			}
			request := httptest.NewRequest(http.MethodPut,
				path(target.ID), strings.NewReader(body))
			request.Header.Set("Authorization", "Bearer "+mint(t, authtest.Claims{
				Subject: caller.EmailAddress, UserID: &caller.ID,
			}))
			response := httptest.NewRecorder()
			server.ServeHTTP(response, request)

			if response.Code != http.StatusForbidden {
				t.Errorf("status = %d, want 403 (body %q)", response.Code, response.Body.String())
			}
			want := 0
			if strings.HasPrefix(name, "revoke") {
				want = 1
			}
			assertRowCount(t, pool, fmt.Sprintf(
				"SELECT count(*) FROM auth.users_roles WHERE user_id = $1 AND role_id = %d", elevatedRoleID),
				target.ID, want)
		})
	}
}

func TestAWriteGivesUpOnALockThatIsNotReleased(t *testing.T) {
	store, pool := newTestStore(t)
	_, caller := adminGuard(t, store, "stuck@jdw.com")

	stuck, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	defer func() { _ = stuck.Rollback(context.Background()) }()
	if _, err := stuck.Exec(t.Context(),
		"SELECT 1 FROM auth.users WHERE user_id = $1 FOR UPDATE", caller.ID); err != nil {
		t.Fatalf("lock: %v", err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/roles", strings.NewReader(validRoleBody))
	request.Header.Set("Authorization", "Bearer "+mint(t, authtest.Claims{
		Subject: caller.EmailAddress, UserID: &caller.ID,
	}))
	// Bounds the test itself: without the timeout the write would wait for ever.
	deadline, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	response := httptest.NewRecorder()
	started := time.Now()
	parityServer(t, store).ServeHTTP(response, request.WithContext(deadline))

	if waited := time.Since(started); waited > 5*time.Second {
		t.Errorf("the write waited %v for the lock", waited)
	}
	if response.Code != http.StatusInternalServerError ||
		!strings.Contains(response.Body.String(), `"error":"Internal Server Error"`) {
		t.Errorf("status = %d, body %q; want the container 500", response.Code, response.Body.String())
	}

	// The setting is the transaction's own and does not follow the connection.
	// Only a commit can show that: a rollback undoes a session-wide setting too.
	if err := stuck.Rollback(t.Context()); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	// The store is shared between tests, so the role that is written needs a name of its own.
	retry := httptest.NewRequest(http.MethodPost, "/api/roles",
		strings.NewReader(`{"name":"UNSTUCK","description":"Written once the lock is free."}`))
	retry.Header.Set("Authorization", request.Header.Get("Authorization"))
	written := httptest.NewRecorder()
	parityServer(t, store).ServeHTTP(written, retry)
	if written.Code != http.StatusCreated {
		t.Fatalf("status = %d, body %q; want the write to succeed once the lock is free",
			written.Code, written.Body.String())
	}
	for _, connection := range pool.AcquireAllIdle(t.Context()) {
		var setting string
		if err := connection.QueryRow(t.Context(), "SHOW lock_timeout").Scan(&setting); err != nil {
			t.Fatalf("SHOW lock_timeout: %v", err)
		}
		if setting != "0" {
			t.Errorf("a pooled connection kept lock_timeout = %s", setting)
		}
		connection.Release()
	}
}

// crossingRounds is high enough that a lock order which only sometimes
// deadlocks shows it.
const crossingRounds = 40

func TestTwoAdminsActingOnEachOtherAtOnceDoNotDeadlock(t *testing.T) {
	store, _ := newTestStore(t)
	shared, err := store.CreateRole(t.Context(), "CROSSING", "held by both", registrationRequesterID)
	if err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	both := []int64{elevatedRoleID}

	type write func(ctx context.Context, actor, other User, round int) error
	for name, act := range map[string]write{
		"revoke": func(ctx context.Context, actor, other User, _ int) error {
			_, err := store.RevokeRolesFromUser(ctx, other.ID, both, actor.ID)
			return err
		},
		"revoke-by-role": func(ctx context.Context, actor, other User, _ int) error {
			_, err := store.RevokeUsersFromRole(ctx, elevatedRoleID, []int64{other.ID}, actor.ID)
			return err
		},
		"delete": func(ctx context.Context, _, other User, _ int) error {
			return store.DeleteUser(ctx, other.ID)
		},
		"update": func(ctx context.Context, actor, other User, _ int) error {
			_, err := store.UpdateUser(ctx, other.ID, other.EmailAddress, fixturePasswordHash, actor.ID)
			return err
		},
		"delete-a-shared-role": func(ctx context.Context, _, _ User, round int) error {
			role, err := store.RoleByName(context.Background(), fmt.Sprintf("SHARED-%d", round))
			if errors.Is(err, ErrRoleNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			return store.DeleteRole(ctx, role.ID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			for round := range crossingRounds {
				firstCtx, first := adminGuard(t, store, fmt.Sprintf("%s-%d-a@jdw.com", name, round))
				secondCtx, second := adminGuard(t, store, fmt.Sprintf("%s-%d-b@jdw.com", name, round))
				ids := []int64{shared.ID}
				if name == "delete-a-shared-role" {
					role, err := store.CreateRole(t.Context(),
						fmt.Sprintf("SHARED-%d", round), "held by both", first.ID)
					if err != nil {
						t.Fatalf("CreateRole: %v", err)
					}
					ids = []int64{role.ID}
				}
				for _, admin := range []User{first, second} {
					if _, err := store.GrantRolesToUser(t.Context(), admin.ID, ids, admin.ID); err != nil {
						t.Fatalf("GrantRolesToUser: %v", err)
					}
				}

				start := make(chan struct{})
				done := make(chan error, 2)
				go func() { <-start; done <- act(firstCtx, first, second, round) }()
				go func() { <-start; done <- act(secondCtx, second, first, round) }()
				close(start)
				for range 2 {
					// Refusing the loser is right; failing it is not.
					err := <-done
					if err != nil && !errors.Is(err, errCallerUnknown) && !errors.Is(err, errCallerForbidden) {
						t.Fatalf("round %d: %v", round, err)
					}
				}
			}
		})
	}
}

func TestOneCallersWritesToTheirOwnAccountDoNotDeadlock(t *testing.T) {
	store, _ := newTestStore(t)
	ctx, user := adminGuard(t, store, "own-writes@jdw.com")

	written := make(chan error)
	for range 8 {
		go func() {
			_, err := store.UpdateUser(ctx, user.ID, user.EmailAddress, fixturePasswordHash, user.ID)
			written <- err
		}()
	}
	for range 8 {
		if err := <-written; err != nil {
			t.Errorf("UpdateUser: %v", err)
		}
	}
}

func TestTheServiceDecidesFromStoredRoles(t *testing.T) {
	live := newLiveService(t)
	token := live.adminToken(t)

	if got := live.getJSON(t, "/api/users", token); got.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", got.Code)
	}
	if _, err := live.store.RevokeRolesFromUser(
		t.Context(), live.admin.ID, []int64{elevatedRoleID}, live.admin.ID); err != nil {
		t.Fatalf("RevokeRolesFromUser: %v", err)
	}
	if got := live.getJSON(t, "/api/users", token); got.Code != http.StatusForbidden {
		t.Errorf("after revocation status = %d, want 403", got.Code)
	}
	if err := live.store.DeleteUser(t.Context(), live.admin.ID); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	if got := live.getJSON(t, "/api/roles", token); got.Code != http.StatusUnauthorized {
		t.Errorf("after deletion status = %d, want 401", got.Code)
	}
}
