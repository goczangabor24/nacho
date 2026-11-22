// Package auth owns employee identity: password hashing, server-side
// sessions, and role checks. It knows nothing about HTTP; handlers in
// cmd/server translate its errors into status codes.
package auth

// Roles allowed by the users.role check constraint. admin and waiter are used
// today; manager is permitted by the schema but not yet wired into routes.
const (
	RoleAdmin   = "admin"
	RoleManager = "manager"
	RoleWaiter  = "waiter"
)
