package database

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/layout"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/ownership"
)

// ProfileSchemaVersion identifies the current approved schema version. Existing
// databases are migrated transactionally from older versions when opened.
const ProfileSchemaVersion = 2

//go:embed schema.sql
var profileSchema string

// ErrIncompatibleSchema means that an existing database was left unchanged.
var ErrIncompatibleSchema = config.NewCodedError("database_schema", "incompatible profile database schema")

var schemaReference struct {
	sync.Once
	objects []schemaObject
	err     error
}

type schemaObject struct{ Kind, Name, Table, SQL string }

// SQL formatting and dump annotations are not schema differences. Tokenize
// instead of collapsing whitespace: punctuation spacing is irrelevant, while
// whitespace inside a quoted literal is part of its value.
var schemaSQLTokens = regexp.MustCompile(`(?s)--[^\n]*(?:\n|$)|/\*.*?\*/|'(?:''|[^'])*'|"(?:""|[^"])*"|\x60(?:\x60\x60|[^\x60])*\x60|\[[^\]]*\]|[A-Za-z_][A-Za-z_0-9]*|[0-9]+|[^\s]`)

func normalizeSchemaSQL(statement string) string {
	var tokens []string
	for _, token := range schemaSQLTokens.FindAllString(statement, -1) {
		if strings.HasPrefix(token, "--") || strings.HasPrefix(token, "/*") {
			continue
		}
		if token[0] != '\'' && token[0] != '"' && token[0] != '`' && token[0] != '[' {
			token = strings.ToLower(token)
		}
		tokens = append(tokens, token)
	}
	return strings.Join(tokens, " ")
}

func schemaObjects(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) ([]schemaObject, error) {
	rows, err := db.QueryContext(ctx, `SELECT type,name,tbl_name,COALESCE(sql,'') FROM sqlite_schema ORDER BY type,name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var objects []schemaObject
	for rows.Next() {
		var object schemaObject
		if err := rows.Scan(&object.Kind, &object.Name, &object.Table, &object.SQL); err != nil {
			return nil, err
		}
		object.SQL = normalizeSchemaSQL(object.SQL)
		objects = append(objects, object)
	}
	return objects, rows.Err()
}

func expectedObjects() ([]schemaObject, error) {
	schemaReference.Do(func() {
		db, err := sql.Open("sqlite3", ":memory:")
		if err != nil {
			schemaReference.err = err
			return
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		if _, err := db.Exec(profileSchema); err != nil {
			schemaReference.err = err
			return
		}
		schemaReference.objects, schemaReference.err = schemaObjects(context.Background(), db)
	})
	return schemaReference.objects, schemaReference.err
}

// OpenState initializes only an empty profile database. Nonempty incompatible
// schemas are rejected before durability pragmas or canonical mutations.
func logDBRepair(artifact string, before os.FileMode) {
	config.NewLogger(config.LevelWarn).Server("database").Warn("database.perms.repaired", "repaired private permissions", config.F("config_source", artifact), config.F("old_mode", int(before.Perm())))
}

func stateDatabaseMode(path string) os.FileMode {
	if layout.ActiveForPath(path) {
		return 0640
	}
	return 0600
}

func stateDatabaseModeSafe(path string, mode os.FileMode) bool {
	if layout.ActiveForPath(path) {
		return mode.Perm() == 0640
	}
	return mode.Perm()&0077 == 0
}

func repairDBFile(path, artifact string) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return
	}
	if layout.ActiveForPath(path) {
		_ = ownership.FixPathForAbsolute(path)
		return
	}
	if info.Mode().Perm()&0077 == 0 {
		return
	}
	before := info.Mode()
	if err := os.Chmod(path, 0600); err != nil {
		return
	}
	logDBRepair(artifact, before)
}

func normalizeStateFile(path string) error {
	if !layout.ActiveForPath(path) {
		return nil
	}
	if info, err := os.Lstat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	} else if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return errFileUnsafe
	}
	return ownership.FixPathForAbsolute(path)
}

func OpenState(ctx context.Context, path string, log *config.Logger) (_ *DB, resultErr error) {
	started := time.Now()
	created := false
	initializing := false
	defer func() {
		if log != nil {
			status := "ok"
			if resultErr != nil {
				status = "error"
			}
			log.Server("database").Debug("database.schema.complete", "profile database schema checked", config.F("is_created", created), config.F("duration_ms", time.Since(started).Milliseconds()), config.F("schema_version", ProfileSchemaVersion), config.F("status", status), config.ErrorField(resultErr))
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	directory := string(filepath.Separator)
	for _, part := range strings.Split(strings.TrimPrefix(filepath.Dir(abs), directory), directory) {
		if part == "" {
			continue
		}
		directory = filepath.Join(directory, part)
		info, err := os.Lstat(directory)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, errDirUnsafe
		}
	}
	if info, err := os.Lstat(abs); err == nil {
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return nil, errFileUnsafe
		}
		if !stateDatabaseModeSafe(abs, info.Mode()) {
			repairDBFile(abs, "state_db")
			if info, err := os.Lstat(abs); err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || !stateDatabaseModeSafe(abs, info.Mode()) {
				return nil, errFileUnsafe
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	// SQLite opens these sidecars itself. Refuse pre-existing unsafe paths rather
	// than letting an operator-directory symlink redirect database writes.
	sidecarArtifacts := map[string]string{"-wal": "state_db_wal", "-shm": "state_db_shm", "-journal": "state_db_journal"}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if info, err := os.Lstat(abs + suffix); err == nil {
			if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
				return nil, errSidecarUnsafe
			}
			if !stateDatabaseModeSafe(abs+suffix, info.Mode()) {
				repairDBFile(abs+suffix, sidecarArtifacts[suffix])
				if info, err := os.Lstat(abs + suffix); err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || !stateDatabaseModeSafe(abs+suffix, info.Mode()) {
					return nil, errSidecarUnsafe
				}
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	file, err := os.OpenFile(abs, os.O_CREATE|os.O_EXCL|os.O_RDWR, stateDatabaseMode(abs))
	if err == nil {
		if err := file.Close(); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	dsn := (&url.URL{Scheme: "file", Path: abs}).String() + "?_foreign_keys=on&_secure_delete=on&_busy_timeout=5000&_txlock=immediate"
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	ok := false
	defer func() {
		if !ok {
			db.Close()
		}
	}()
	schemaInitializationMu.Lock()
	defer schemaInitializationMu.Unlock()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	objects, err := schemaObjects(ctx, tx)
	if err != nil {
		return nil, err
	}
	if len(objects) == 0 {
		if _, err := tx.ExecContext(ctx, profileSchema); err != nil {
			return nil, fmt.Errorf("create profile schema: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_version(version) VALUES (?)`, ProfileSchemaVersion); err != nil {
			return nil, err
		}
		initializing = true
	} else {
		hasVersionTable := false
		for _, object := range objects {
			if object.Kind == "table" && object.Name == "schema_version" {
				hasVersionTable = true
				break
			}
		}
		if !hasVersionTable {
			return nil, ErrIncompatibleSchema
		}
		var count, version int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(MIN(version),0) FROM schema_version`).Scan(&count, &version); err != nil {
			return nil, err
		}
		if count != 1 || version <= 0 || version > ProfileSchemaVersion {
			return nil, ErrIncompatibleSchema
		}
		migrated := false
		if version < ProfileSchemaVersion {
			if err := applySchemaMigrations(ctx, tx, version, ProfileSchemaVersion); err != nil {
				return nil, err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE schema_version SET version=?`, ProfileSchemaVersion); err != nil {
				return nil, err
			}
			migrated = true
		}
		expected, err := expectedObjects()
		if err != nil {
			return nil, err
		}
		if migrated {
			objects, err = schemaObjects(ctx, tx)
			if err != nil {
				return nil, err
			}
		}
		if !reflect.DeepEqual(objects, expected) {
			return nil, ErrIncompatibleSchema
		}
	}
	rows, err := tx.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return nil, err
	}
	hasViolation := rows.Next()
	iterationErr := rows.Err()
	rows.Close()
	if iterationErr != nil {
		return nil, iterationErr
	}
	if hasViolation {
		return nil, ErrIncompatibleSchema
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	created = initializing
	if _, err := db.ExecContext(ctx, `PRAGMA journal_mode=WAL; PRAGMA synchronous=NORMAL; PRAGMA wal_autocheckpoint=1000`); err != nil {
		return nil, err
	}
	for _, path := range []string{abs, abs + "-wal", abs + "-shm", abs + "-journal"} {
		if err := normalizeStateFile(path); err != nil {
			return nil, err
		}
	}
	ok = true
	return &DB{path: abs, log: log, db: db}, nil
}
