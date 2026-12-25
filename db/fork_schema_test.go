package db

import "testing"

// A database that ran this fork before the merge recorded the fork's own 0030 and
// 0031 (upstream has different files under those numbers) and may hold profiles
// in the fork-only formats. Open must take it through upstream's migrations and
// keep those profiles.
func TestOpenUpgradesDatabaseWithRetiredForkMigrations(t *testing.T) {
	dsn := scratchDSN(t, "fork")
	d, err := Open(dsn)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	for _, q := range []string{
		`DELETE FROM schema_migrations WHERE version >= 30`,
		`INSERT INTO schema_migrations(version, name, checksum) VALUES
			(30, '0030_claude_cli_profiles.sql', 'x'), (31, '0031_kimi_oauth_profiles.sql', 'y')`,
		`INSERT INTO llm_profiles(name, format, model) VALUES
			('fork-claude', 'claude-cli', 'claude-sonnet-5-5'), ('fork-kimi', 'kimi-oauth', 'kimi-for-coding')`,
	} {
		if _, err := d.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	d.Close()

	d, err = Open(dsn)
	if err != nil {
		t.Fatalf("Open on a fork database: %v", err)
	}
	applied := assertEmbeddedApplied(t, d)
	var n int
	if err := d.QueryRow(`SELECT count(*) FROM llm_profiles WHERE format IN ('claude-cli','kimi-oauth')`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("fork profiles after upgrade = %d, %v; want 2", n, err)
	}
	d.Close()
	assertReopenIsNoop(t, dsn, applied)
}

// The first start on a new database must already accept the fork's formats:
// migration 0014 narrows the constraint after schema.sql has run.
func TestFreshDatabaseAcceptsForkProfileFormats(t *testing.T) {
	d, err := Open(scratchDSN(t, "forkfresh"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer d.Close()
	for _, format := range []string{"claude-cli", "kimi-oauth"} {
		if _, err := d.SaveProfile(&LLMProfile{Name: format, Format: format, Model: "m"}); err != nil {
			t.Errorf("save %s profile: %v", format, err)
		}
	}
}
