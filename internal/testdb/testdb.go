// Package testdb makes a throwaway Postgres database for integration tests.
package testdb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// New skips the test when envVar is unset; otherwise it creates a fresh
// database on that server, returns a pool on it, and drops it on cleanup.
func New(t *testing.T, envVar string) *pgxpool.Pool {
	t.Helper()
	pool, _ := create(t, envVar, "")
	return pool
}

// NewEncoded is New with a database in another encoding than the server's.
func NewEncoded(t *testing.T, envVar, encoding string) *pgxpool.Pool {
	t.Helper()
	pool, _ := create(t, envVar, " TEMPLATE template0 LOCALE 'C' ENCODING '"+encoding+"'")
	return pool
}

// NewOwned is New with a database that belongs to the role owner, which must
// exist, and a pool that is logged in as that role, by SET SESSION
// AUTHORIZATION, so no password is needed. It also returns a pool with the server's own login.
func NewOwned(t *testing.T, envVar, owner string) (pool, admin *pgxpool.Pool) {
	t.Helper()
	admin, cfg := create(t, envVar, " OWNER "+pgx.Identifier{owner}.Sanitize())
	cfg = cfg.Copy()
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, "SET SESSION AUTHORIZATION "+pgx.Identifier{owner}.Sanitize())
		return err
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { go pool.Close() }) // create drops the database, which ends its sessions
	return pool, admin
}

// create makes the database with these options of CREATE DATABASE.
func create(t *testing.T, envVar, options string) (*pgxpool.Pool, *pgxpool.Config) {
	t.Helper()
	url := os.Getenv(envVar)
	if url == "" {
		t.Skipf("%s not set", envVar)
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	name := "t_" + hex.EncodeToString(b)
	if _, err := admin.Exec(ctx, `CREATE DATABASE "`+name+`"`+options); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		admin.Close()
		t.Fatal(err)
	}
	cfg.ConnConfig.Database = name
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// Drop first: FORCE ends every session on the database, including a
		// transaction or lock a failed test left open. pool.Close waits for
		// connections still acquired, so it gets a bounded wait.
		if _, err := admin.Exec(ctx, `DROP DATABASE IF EXISTS "`+name+`" WITH (FORCE)`); err != nil {
			t.Errorf("testdb: drop %s: %v", name, err)
		}
		admin.Close()
		closed := make(chan struct{})
		go func() { pool.Close(); close(closed) }()
		select {
		case <-closed:
		case <-time.After(5 * time.Second):
			t.Logf("testdb: pool of %s still has connections acquired; not waiting", name)
		}
	})
	return pool, cfg
}
