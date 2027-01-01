package main

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"libs/backend/shared/auth"
	"libs/backend/shared/auth/authhttp"
	"libs/backend/shared/auth/authz"
)

// A token outlives changes to the account it names, so what the caller may do is
// read from the database on every request, as the JVM's filter reads it. The
// token only says who is asking.

var (
	errCallerUnknown   = errors.New("the caller has no usable account")
	errCallerForbidden = errors.New("the caller does not hold what the operation requires")
)

// Caller is the account behind a request as the database has it now.
type Caller struct {
	EmailAddress string
	Status       string
	Grants       []Grant
}

// Grant is one role a caller holds: the rules name it, the elevated-role guard
// numbers it.
type Grant struct {
	RoleID int64
	Name   string
}

func (c Caller) holds(roleID int64) bool {
	return slices.ContainsFunc(c.Grants, func(g Grant) bool { return g.RoleID == roleID })
}

func (c Caller) roleNames() []string {
	names := make([]string, 0, len(c.Grants))
	for _, grant := range c.Grants {
		names = append(names, grant.Name)
	}
	return names
}

// usableBy reports whether the token with this subject still names the account.
// The JVM looks the caller up by the subject, so a changed address ends the
// token there too.
func (c Caller) usableBy(subject string) bool {
	return c.Status == statusActive && c.EmailAddress == subject
}

// callerGuard is what a write has to find still true inside its own transaction.
type callerGuard struct {
	principal auth.Principal
	caller    Caller
	rule      authz.Rule
	subject   authz.Subject
	// elevated is set once the request is known to change the elevated role.
	elevated bool
}

func (g *callerGuard) check(ctx context.Context, authorizer authz.Authorizer, current Caller) error {
	if !current.usableBy(g.principal.Subject) {
		return errCallerUnknown
	}
	principal := g.principal
	principal.Roles = current.roleNames()
	allowed, err := authorizer.Allow(ctx, g.rule, &principal, g.subject)
	if err != nil {
		return err
	}
	if !allowed || (g.elevated && !current.holds(elevatedRoleID)) {
		return errCallerForbidden
	}
	return nil
}

type callerGuardKey struct{}

func guardFrom(ctx context.Context) (*callerGuard, bool) {
	guard, ok := ctx.Value(callerGuardKey{}).(*callerGuard)
	return guard, ok
}

// currentCaller swaps the token's roles for the stored ones before the handler
// runs, and refuses a caller the database no longer accepts. It runs ahead of
// argument conversion and body validation, where the JVM's filter runs.
func (h *handlers) currentCaller(rule authz.Rule, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, present := authhttp.PrincipalFrom(r.Context())
		if !present || principal.UserID == nil {
			authhttp.WriteUnauthorized(w, r)
			return
		}
		caller, err := h.store.CallerByUserID(r.Context(), *principal.UserID)
		switch {
		case errors.Is(err, ErrUserNotFound):
			authhttp.WriteUnauthorized(w, r)
			return
		case err != nil:
			h.fail(w, r, err)
			return
		case !caller.usableBy(principal.Subject):
			authhttp.WriteUnauthorized(w, r)
			return
		}

		current := *principal
		current.Roles = caller.roleNames()
		guard := &callerGuard{principal: current, caller: caller, rule: rule, subject: requestSubject(r)}
		ctx := authhttp.WithPrincipal(r.Context(), &current)
		next(w, r.WithContext(context.WithValue(ctx, callerGuardKey{}, guard)))
	}
}

// requestSubject is what the path says a rule compares against. An id that will
// not convert is left out, and the handler refuses it before any write.
func requestSubject(r *http.Request) authz.Subject {
	var subject authz.Subject
	if userID, ok := parseID(r.PathValue("userId")); ok {
		subject.UserID = &userID
	}
	if emailAddress := r.PathValue("emailAddress"); emailAddress != "" {
		subject.EmailAddress = &emailAddress
	}
	return subject
}
