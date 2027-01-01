package main

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"libs/backend/shared/auth"
	"libs/backend/shared/auth/authz"
)

// The check a write repeats inside its transaction, against real locks.

func adminGuard(t *testing.T, store *PostgresStore, email string) (context.Context, User) {
	t.Helper()
	user := createUserFor(t, store, email)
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
