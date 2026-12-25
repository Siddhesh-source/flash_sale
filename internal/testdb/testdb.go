// Package testdb gives a test package a database of its own. Code that works
// through everything that is due must not see rows from other packages, or
// from an earlier run.
package testdb

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/Siddhesh-source/tatkal-booking-engine/migrations"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Create makes a migrated database on the server that base points to. Call
// drop when the tests have finished.
func Create(ctx context.Context, base string) (address string, drop func() error, err error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", nil, fmt.Errorf("parse database URL: %w", err)
	}
	name := "test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := run(ctx, base, `CREATE DATABASE `+name); err != nil {
		return "", nil, err
	}
	drop = func() error { return run(ctx, base, `DROP DATABASE `+name+` WITH (FORCE)`) }
	u.Path = "/" + name
	if err := migrations.UpURL(ctx, u.String()); err != nil {
		_ = drop()
		return "", nil, err
	}
	return u.String(), drop, nil
}

func run(ctx context.Context, address, sql string) error {
	conn, err := pgx.Connect(ctx, address)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, sql); err != nil {
		return fmt.Errorf("%s: %w", sql, err)
	}
	return nil
}
