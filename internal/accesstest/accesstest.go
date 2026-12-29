// Package accesstest makes databases for tests of access rules, and acts in
// them as a person who came through the API.
package accesstest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/dufeut/scalars-db/internal/access"
	"github.com/dufeut/scalars-db/internal/testdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The roles of the tests, which stay on the server: Owner applies and has no
// rights beyond its database, User is the signed-in role.
const (
	Owner = "scalars_test_owner"
	User  = "scalars_test_user"
	Iss   = "https://issuer.test"
	Aud   = "test-app"
)

// Settings are those of every test.
var Settings = access.Settings{UserRole: User, Issuer: Iss, Audience: Aud}

// New makes a database that belongs to Owner, prepared by the SQL of the
// command api-roles. pool works as Owner, admin as the server's own login.
func New(t *testing.T, envVar string) (pool, admin *pgxpool.Pool) {
	t.Helper()
	url := os.Getenv(envVar)
	if url == "" {
		t.Skipf("%s not set", envVar)
	}
	ctx := context.Background()
	c, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	// Test packages run beside each other, and roles are the server's.
	if _, err := c.Exec(ctx, `SELECT pg_advisory_lock(727401)`); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Exec(ctx, `DO $$ BEGIN IF to_regrole('`+Owner+`') IS NULL THEN CREATE ROLE `+Owner+`; END IF; END $$`); err != nil {
		t.Fatal(err)
	}
	pool, admin = testdb.NewOwned(t, envVar, Owner)
	sql, err := access.RolesSQL(User, Owner, Iss)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, sql); err != nil {
		t.Fatalf("api-roles: %v", err)
	}
	return pool, admin
}

// Claims are the checked claims of the person sub, for an hour.
func Claims(sub string) string {
	return fmt.Sprintf(`{"iss":%q,"aud":%q,"sub":%q,"exp":%d}`, Iss, Aud, sub, time.Now().Add(time.Hour).Unix())
}

// Request is what the API engine sets for a transaction.
type Request struct {
	Claims, Headers string // "" for not set
	Role            string // "" for User
}

// By is a request of the person sub in a workspace, "" for none.
func By(sub, workspace string) Request {
	r := Request{Claims: Claims(sub)}
	if workspace != "" {
		r.Headers = fmt.Sprintf(`{"x-workspace-id":%q}`, workspace)
	}
	return r
}

// Do runs f in one transaction as the signed-in role with the settings of r,
// and commits it unless f fails.
func (r Request) Do(ctx context.Context, pool *pgxpool.Pool, f func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if err := r.Set(ctx, tx); err != nil {
			return err
		}
		return f(tx)
	})
}

// Set makes the rest of tx a request of r.
func (r Request) Set(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `SELECT set_config('request.jwt.claims', $1, true), set_config('request.headers', $2, true)`, r.Claims, r.Headers); err != nil {
		return err
	}
	role := r.Role
	if role == "" {
		role = User
	}
	_, err := tx.Exec(ctx, `SET LOCAL ROLE `+pgx.Identifier{role}.Sanitize())
	return err
}

// Exec runs one statement as r and returns how many rows it touched.
func (r Request) Exec(pool *pgxpool.Pool, sql string, args ...any) (n int64, err error) {
	err = r.Do(context.Background(), pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(context.Background(), sql, args...)
		n = tag.RowsAffected()
		return err
	})
	return n, err
}

// One is the single value a query gives as r, "" for no row.
func (r Request) One(pool *pgxpool.Pool, sql string, args ...any) (v string, err error) {
	err = r.Do(context.Background(), pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(context.Background(), sql, args...).Scan(&v)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	return v, err
}

// Code is "PT403 not_allowed" for such an error, the code alone for one of
// Postgres's own, and "" for none.
func Code(err error) string {
	var pg *pgconn.PgError
	switch {
	case err == nil:
		return ""
	case !errors.As(err, &pg):
		return err.Error()
	case len(pg.Code) > 2 && pg.Code[:2] == "PT":
		return pg.Code + " " + pg.Message
	}
	return pg.Code
}
