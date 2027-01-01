package dbwrite

import (
	_ "embed"
	"fmt"

	"github.com/chaosben/jwlSyncFolderMerger/internal/jwlfile"
)

// EmptySchemaVersion is the schema version of CreateEmpty.
const EmptySchemaVersion = 16

// emptySchema is the structure of a JW Library database as written by the
// Android app before January 2027, without any user data.
//
//go:embed schema16.sql
var emptySchema string

// CreateEmpty creates an empty user database at path.
func CreateEmpty(path string) error {
	conn, err := jwlfile.OpenDB(path)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.Exec(emptySchema); err != nil {
		return fmt.Errorf("create empty database: %w", err)
	}
	return nil
}
