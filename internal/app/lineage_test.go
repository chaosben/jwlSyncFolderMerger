package app

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chaosben/jwlSyncFolderMerger/internal/jwlfile"
	"github.com/chaosben/jwlSyncFolderMerger/internal/model"
	tu "github.com/chaosben/jwlSyncFolderMerger/internal/testutil"
)

const (
	installA = "2026-09-10 08:00:00"
	installB = "2026-09-10 09:00:00"
)

// putNew drops a backup in the format used since January 2027.
func (e *env) putNew(device, install string, at time.Time, db *model.DB) string {
	p := filepath.Join(e.dir, tu.BackupName(device, at))
	for i := 2; ; i++ { // all Android devices use the same file name
		if _, err := os.Stat(p); err != nil {
			break
		}
		p = filepath.Join(e.dir, fmt.Sprintf("%d_%s", i, tu.BackupName(device, at)))
	}
	tu.WriteNewJWL(e.t, p, device, install, at, db, nil)
	return p
}

func (e *env) archived() []string {
	files, _ := filepath.Glob(filepath.Join(e.dir, "archive", "devices", "*.jwlibrary"))
	for i, f := range files {
		files[i] = filepath.Base(f)
	}
	return files
}

// many returns a database with n highlights <prefix>00, <prefix>01, … in
// separate paragraphs of one document.
func many(prefix string, doc int64, n int) *tu.Builder {
	b := tu.New()
	for i := range n {
		b.Mark(fmt.Sprintf("%s%02d", prefix, i), doc, int64(i+1), 0, 5, 1)
	}
	return b
}

func hasMark(db *model.DB, guid string) bool { _, ok := db.UserMarks[guid]; return ok }

// The app update alone must not change or duplicate anything.
func TestAppUpdateChangesNothing(t *testing.T) {
	e := newEnv(t)
	b := many("m", 1, 30).Note("n1", "m00", 1, 1, "text", tu.Date(1, 8)).TagNote("study", "n1", 0).Bookmark(0, 1, "doc1")
	b.DB.InputFields[model.InputFieldKey{Loc: tu.Doc(1), TextTag: "tt1"}] = "answer"
	e.put("Pixel", tu.Date(1, 10), b.DB)
	e.mustRun(tu.Date(2, 0))

	e.putNew("Android", installA, tu.Date(3, 10), b.DB)
	if rep := e.mustRun(tu.Date(4, 0)); rep.Outcome != Unchanged {
		t.Errorf("outcome = %s, want %s", rep.Outcome, Unchanged)
	}
	cur := e.current()
	if len(cur.Locations) != 2 || len(cur.InputFields) != 1 || len(cur.Bookmarks) != 1 {
		t.Errorf("duplicates: %d locations, %d input fields, %d bookmarks", len(cur.Locations), len(cur.InputFields), len(cur.Bookmarks))
	}
	if got := e.archived(); len(got) != 1 || !strings.HasPrefix(got[0], "Android-") {
		t.Errorf("archive = %v, want only the new lineage", got)
	}
}

// A device that was updated without restoring current continues from its last
// old backup, so deletions since then are taken over.
func TestBridgeTakesOverDeletion(t *testing.T) {
	e := newEnv(t)
	pixel := many("m", 1, 30).DB
	tablet := many("a", 2, 5).DB // shifts all ids of the common highlights
	for g, m := range pixel.UserMarks {
		tablet.UserMarks[g] = m
	}
	tablet.Locations[tu.Doc(1)] = pixel.Locations[tu.Doc(1)]
	e.put("Pixel", tu.Date(1, 10), pixel)
	e.put("Tablet", tu.Date(1, 11), tablet)
	e.mustRun(tu.Date(2, 0))

	after := tu.Clone(pixel)
	delete(after.UserMarks, "m29")
	e.putNew("Android", installA, tu.Date(3, 10), after)
	e.mustRun(tu.Date(4, 0))
	cur := e.current()
	if hasMark(cur, "m29") {
		t.Error("deletion after the app update was lost")
	}
	if len(cur.UserMarks) != 34 {
		t.Errorf("%d highlights, want 34", len(cur.UserMarks))
	}
}

// Two old backups that fit equally well: nothing may be deleted.
func TestAmbiguousBridgeDeletesNothing(t *testing.T) {
	e := newEnv(t)
	db := many("m", 1, 30).DB
	tablet := tu.Clone(db)
	tablet.UserMarks["z1"] = tu.New().Mark("z1", 2, 1, 0, 5, 1).DB.UserMarks["z1"]
	tablet.Locations[tu.Doc(2)] = tu.New().Mark("z1", 2, 1, 0, 5, 1).DB.Locations[tu.Doc(2)]
	e.put("Pixel", tu.Date(1, 10), db)
	e.put("Tablet", tu.Date(1, 11), tablet)
	e.mustRun(tu.Date(2, 0))

	after := tu.Clone(db)
	delete(after.UserMarks, "m29")
	after.UserMarks["new"] = tu.New().Mark("new", 1, 40, 0, 5, 1).DB.UserMarks["new"]
	e.putNew("Android", installA, tu.Date(3, 10), after)
	e.mustRun(tu.Date(4, 0))
	cur := e.current()
	for _, g := range []string{"m29", "z1", "new"} {
		if !hasMark(cur, g) {
			t.Errorf("highlight %s missing", g)
		}
	}
}

// Two devices with the same generic name have separate histories.
func TestSameNameDevicesDoNotDeleteEachOther(t *testing.T) {
	e := newEnv(t)
	phone, tablet := many("p", 1, 5).DB, many("t", 2, 5).DB
	e.putNew("Android", installA, tu.Date(1, 10), phone)
	e.putNew("Android", installB, tu.Date(1, 9), tablet)
	e.mustRun(tu.Date(2, 0))
	for day := 3; day < 7; day += 2 {
		phone, tablet = tu.Clone(phone), tu.Clone(tablet)
		g := fmt.Sprintf("x%d", day)
		phone.UserMarks[g] = tu.New().Mark(g, 1, int64(50+day), 0, 5, 1).DB.UserMarks[g]
		e.putNew("Android", installA, tu.Date(day, 10), phone)
		e.mustRun(tu.Date(day, 20))
		e.putNew("Android", installB, tu.Date(day, 9), tablet) // older than the phone's
		tablet.UserMarks["y"] = tu.New().Mark("y", 2, 60, 0, 5, 1).DB.UserMarks["y"]
		e.putNew("Android", installB, tu.Date(day, 11), tablet)
		e.mustRun(tu.Date(day+1, 0))
	}
	if cur := e.current(); len(cur.UserMarks) != 13 {
		t.Errorf("%d highlights, want 13", len(cur.UserMarks))
	}
	if got := e.archived(); len(got) != 2 {
		t.Errorf("archive = %v, want one file per installation", got)
	}
}

// After a restore the app has a new installation id; the generation marker
// tells the starting point, and later backups continue the new lineage.
func TestRestoreStartsNewLineage(t *testing.T) {
	e := newEnv(t)
	e.putNew("Android", installA, tu.Date(1, 10), many("p", 1, 5).DB)
	e.putNew("Laptop", installB, tu.Date(1, 11), many("w", 2, 5).DB)
	e.mustRun(tu.Date(2, 0))

	restored := e.current()
	if restored.Marker == "" {
		t.Fatal("current has no marker")
	}
	dev := tu.Clone(restored)
	delete(dev.UserMarks, "w04")
	dev.UserMarks["n1"] = tu.New().Mark("n1", 1, 50, 0, 5, 1).DB.UserMarks["n1"]
	const again = "2026-09-03 08:00:00"
	e.putNew("Android", again, tu.Date(3, 10), dev)
	e.mustRun(tu.Date(4, 0))
	if cur := e.current(); hasMark(cur, "w04") || !hasMark(cur, "n1") {
		t.Errorf("deletion taken over: %v, addition taken over: %v", !hasMark(cur, "w04"), hasMark(cur, "n1"))
	}

	// another device recolours n1; the unchanged state in the next backup of
	// the lineage must not undo that, although it is newer
	pc := tu.Clone(e.current())
	m := pc.UserMarks["n1"]
	m.ColorIndex = 4
	pc.UserMarks["n1"] = m
	e.putNew("Laptop", "2026-09-05 08:00:00", tu.Date(5, 10), pc)
	e.mustRun(tu.Date(6, 0))
	dev = tu.Clone(dev)
	dev.UserMarks["n2"] = tu.New().Mark("n2", 1, 51, 0, 5, 1).DB.UserMarks["n2"]
	e.putNew("Android", again, tu.Date(7, 10), dev)
	e.mustRun(tu.Date(8, 0))
	cur := e.current()
	if c := cur.UserMarks["n1"].ColorIndex; c != 4 {
		t.Errorf("colour = %d, newer change of the other device was undone", c)
	}
	if !hasMark(cur, "n2") {
		t.Error("new highlight of the continued lineage missing")
	}
}

// A new lineage without any known start that arrives with two backups at once
// must not hide highlights that current lacks.
func TestUnknownLineageWithTwoBackupsOnlyAdds(t *testing.T) {
	e := newEnv(t)
	e.put("PC", tu.Date(1, 10), many("w", 2, 5).DB)
	e.mustRun(tu.Date(2, 0))
	db := many("p", 1, 5).DB
	e.putNew("Android", installA, tu.Date(3, 10), db)
	e.putNew("Android", installA, tu.Date(3, 11), withMark(db))
	e.mustRun(tu.Date(4, 0))
	if cur := e.current(); len(cur.UserMarks) != 11 {
		t.Errorf("%d highlights, want 11", len(cur.UserMarks))
	}
}

func withMark(db *model.DB) *model.DB {
	db = tu.Clone(db)
	db.UserMarks["q"] = tu.New().Mark("q", 1, 50, 0, 5, 1).DB.UserMarks["q"]
	return db
}

func TestMissingInstallIDIsLeftAlone(t *testing.T) {
	e := newEnv(t)
	p := e.putNew("Android", installA, tu.Date(1, 10), many("p", 1, 5).DB)
	f, err := jwlfile.Open(p, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	conn, err := jwlfile.OpenDB(f.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec("DELETE FROM _sqlx_migrations"); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if err := jwlfile.Write(p, f.Manifest, f.DBPath, nil); err != nil {
		t.Fatal(err)
	}
	os.Chtimes(p, tu.Date(1, 10), tu.Date(1, 10))
	rep := e.mustRun(tu.Date(2, 0))
	if len(rep.Warnings) != 1 || len(e.incoming()) != 1 {
		t.Errorf("warnings = %v, incoming = %v", rep.Warnings, e.incoming())
	}
}

// current stays in the old format, whatever the inputs are, and media files
// delivered in a subfolder are kept once.
func TestOutputKeepsOldFormat(t *testing.T) {
	content := tu.MediaContent("picture")
	for _, withOld := range []bool{false, true} {
		t.Run(fmt.Sprintf("old backup %v", withOld), func(t *testing.T) {
			e := newEnv(t)
			if withOld {
				e.putBuilder("iPad", tu.Date(1, 9), tu.New().Playlist("Picture", "OLD", content, true))
			}
			b := tu.New().Mark("m1", 1, 1, 0, 5, 1).Playlist("Picture", "NEW", content, false)
			p := filepath.Join(e.dir, tu.BackupName("Android", tu.Date(1, 10)))
			tu.WriteNewJWL(t, p, "Android", installA, tu.Date(1, 10), b.DB, b.Files)
			e.mustRun(tu.Date(2, 0))

			f, err := jwlfile.Open(filepath.Join(e.dir, "current.jwlibrary"), t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if f.NewFormat || f.InstallID != "" || f.Manifest.Version != 1 || f.SchemaVersion != 16 {
				t.Errorf("new=%v id=%q manifest=%d schema=%d", f.NewFormat, f.InstallID, f.Manifest.Version, f.SchemaVersion)
			}
			cur := e.current()
			if len(cur.Playlists) != 1 || len(cur.Media) != 1 {
				t.Fatalf("playlists=%d media=%d, want 1/1", len(cur.Playlists), len(cur.Media))
			}
			for _, m := range cur.Media {
				if strings.Contains(m.FilePath, "/") || string(e.currentFiles()[m.FilePath]) != string(content) {
					t.Errorf("media file %q missing, changed or not in the root", m.FilePath)
				}
			}
		})
	}
}

// The app compares publication symbols without case since January 2027.
func TestLocationsDifferingInCaseAreOne(t *testing.T) {
	e := newEnv(t)
	a := many("a", 1, 2).DB
	b := tu.New().DB
	l := a.Locations[tu.Doc(1)]
	l.KeySymbol = sql.NullString{String: "W", Valid: true}
	b.Locations[l.Key()] = l
	b.UserMarks["b1"] = model.UserMark{GUID: "b1", Loc: l.Key(), Ranges: []model.BlockRange{{BlockType: 1, Identifier: 9}}}
	e.put("A", tu.Date(1, 10), a)
	e.putNew("Android", installA, tu.Date(1, 11), b)
	e.mustRun(tu.Date(2, 0))
	if cur := e.current(); len(cur.Locations) != 2 || len(cur.UserMarks) != 3 {
		t.Errorf("%d locations, %d highlights, want 2 and 3", len(cur.Locations), len(cur.UserMarks))
	}
}
