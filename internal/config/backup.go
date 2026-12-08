package config

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// SQLiteDBPath returns the resolved local SQLite database file path.
// Returns an error if Folio is configured with PostgreSQL (database_url) or an external Cortex config file.
func (c *Config) SQLiteDBPath() (string, error) {
	if strings.TrimSpace(c.Cortex.DatabaseURL) != "" {
		return "", fmt.Errorf("backup is only supported for local SQLite storage (PostgreSQL database_url is configured; use pg_dump instead)")
	}
	if strings.TrimSpace(c.Cortex.ConfigFile) != "" {
		return "", fmt.Errorf("backup cannot determine SQLite path when cortex.config_file is set")
	}
	dataDir := expandHome(strings.TrimSpace(c.Cortex.DataDir))
	if dataDir == "" {
		dataDir = filepath.Join(defaultHomeDir(), ".folio", "data")
	}
	return filepath.Join(dataDir, "cortex.db"), nil
}

// BackupSQLite creates a consistent, WAL-safe point-in-time snapshot of the local SQLite database
// using SQLite's VACUUM INTO into an atomic temporary file and moving it to outputPath.
func (c *Config) BackupSQLite(ctx context.Context, outputPath string, overwrite bool) (string, error) {
	srcPath, err := c.SQLiteDBPath()
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(srcPath); err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("database file %q does not exist yet", srcPath)
		}
		return "", fmt.Errorf("stat database %q: %w", srcPath, err)
	}

	outPath := expandHome(strings.TrimSpace(outputPath))
	if outPath == "" {
		return "", fmt.Errorf("output path is required")
	}
	outPath, err = filepath.Abs(outPath)
	if err != nil {
		return "", fmt.Errorf("resolve output path %q: %w", outputPath, err)
	}
	if !overwrite {
		if _, err := os.Stat(outPath); err == nil {
			return "", fmt.Errorf("backup destination %q already exists (pass --force to overwrite)", outPath)
		}
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o750); err != nil {
		return "", fmt.Errorf("create backup directory: %w", err)
	}

	// Reserve a unique temporary destination path in the output directory;
	// VACUUM INTO requires that the destination file does not yet exist.
	tmpFile, err := os.CreateTemp(filepath.Dir(outPath), ".folio-backup-*.db")
	if err != nil {
		return "", fmt.Errorf("create temp backup path: %w", err)
	}
	tmpPath := tmpFile.Name()
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("close temp backup handle: %w", err)
	}
	if err := os.Remove(tmpPath); err != nil {
		return "", fmt.Errorf("prepare temp backup path: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	dsn := fmt.Sprintf("file:%s?_busy_timeout=5000", srcPath)
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return "", fmt.Errorf("open sqlite database: %w", err)
	}
	defer func() { _ = db.Close() }()

	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", tmpPath); err != nil {
		return "", fmt.Errorf("sqlite VACUUM INTO failed: %w", err)
	}

	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return "", fmt.Errorf("chmod backup file: %w", err)
	}
	if err := os.Rename(tmpPath, outPath); err != nil {
		return "", fmt.Errorf("move backup into place: %w", err)
	}
	cleanup = false

	return outPath, nil
}
