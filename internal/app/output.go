package app

import (
	"path/filepath"
	"time"

	"github.com/chaosben/jwlSyncFolderMerger/internal/dbwrite"
	"github.com/chaosben/jwlSyncFolderMerger/internal/folder"
	"github.com/chaosben/jwlSyncFolderMerger/internal/jwlfile"
	"github.com/chaosben/jwlSyncFolderMerger/internal/jwltime"
	"github.com/chaosben/jwlSyncFolderMerger/internal/merge"
)

// current.jwlibrary is written in the format used before January 2027:
// manifest version 1, a database without _sqlx_migrations, NULL instead of
// "?UNKNOWN?" and media files in the archive root (dbwrite flattens the
// paths). The new app reads it without loss and then creates an installation
// id of its own on every device. In the new format it would take over the id
// of the template, and all devices would look like one lineage.
//
// .claude/rules/merge-invariants.md lists what must be settled before
// switching to the new format.
const manifestVersion = 1

// template returns the database file to fill and its schema version: the
// newest old-format database with the highest schema of all inputs, or an
// empty one if there is none.
func (r *runner) template(sources []*merge.Source, current *loaded) (string, int, error) {
	var snaps []*merge.Snapshot
	for _, s := range sources {
		snaps = append(snaps, s.Chain...)
	}
	if current != nil {
		snaps = append(snaps, current.snap)
	}
	highest := 0
	for _, s := range snaps {
		highest = max(highest, s.DB.SchemaVersion)
	}
	var best *merge.Snapshot
	for _, s := range snaps {
		if r.files[s].NewFormat || s.DB.SchemaVersion != highest {
			continue
		}
		if best == nil || s.Time.After(best.Time) {
			best = s
		}
	}
	if best != nil {
		return r.files[best].DBPath, highest, nil
	}
	path := filepath.Join(r.work, "template.db")
	return path, dbwrite.EmptySchemaVersion, dbwrite.CreateEmpty(path)
}

func outputManifest(now time.Time, dbHash string, schema int) jwlfile.Manifest {
	return jwlfile.Manifest{
		Name:         "UserdataBackup_" + now.Format("2006-01-02") + "_" + DeviceName + folder.Ext,
		CreationDate: now.Format("2006-01-02"),
		Version:      manifestVersion,
		Type:         0,
		UserDataBackup: jwlfile.UserDataBackup{
			LastModifiedDate: jwltime.FormatDB(now),
			DeviceName:       DeviceName,
			DatabaseName:     jwlfile.DefaultDBName,
			Hash:             dbHash,
			SchemaVersion:    schema,
		},
	}
}
