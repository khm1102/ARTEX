package db

import (
	"context"
	"database/sql"
	_ "embed"
)

// forkSchemaSQL is the DDL of features that exist only in this fork. Open runs it
// on every startup, after the numbered migrations.
//
//go:embed fork_schema.sql
var forkSchemaSQL string

// dropRetiredForkMigrations forgets the two numbered migrations this fork once
// shipped. Upstream later used 0030 and 0031 for its own files, so a database that
// recorded ours would be refused by applyMigrations and could never receive
// upstream's. Their DDL now lives in fork_schema.sql. Rows are matched by version
// and name: upstream's own 0030 and 0031 are never touched.
func dropRetiredForkMigrations(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, schemaMigrationsTable); err != nil {
		return err
	}
	_, err := conn.ExecContext(ctx, `DELETE FROM schema_migrations
WHERE (version = 30 AND name = '0030_claude_cli_profiles.sql')
   OR (version = 31 AND name = '0031_kimi_oauth_profiles.sql')`)
	return err
}
