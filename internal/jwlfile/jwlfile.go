// Package jwlfile reads and writes .jwlibrary archives: a zip file holding
// manifest.json, the SQLite user database and media files.
package jwlfile

import (
	"archive/zip"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chaosben/jwlSyncFolderMerger/internal/jwltime"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

const (
	ManifestName   = "manifest.json"
	DefaultDBName  = "userData.db"
	ThumbnailName  = "default_thumbnail.png"
	maxEntrySize   = 1 << 30 // guards against zip bombs
	maxArchiveSize = 4 << 30
)

// Manifest mirrors manifest.json.
type Manifest struct {
	Name           string         `json:"name"`
	CreationDate   string         `json:"creationDate"`
	Version        int            `json:"version"`
	Type           int            `json:"type"`
	UserDataBackup UserDataBackup `json:"userDataBackup"`
}

type UserDataBackup struct {
	LastModifiedDate string `json:"lastModifiedDate"`
	DeviceName       string `json:"deviceName"`
	DatabaseName     string `json:"databaseName"`
	Hash             string `json:"hash"`
	SchemaVersion    int    `json:"schemaVersion"`
}

// File is an extracted .jwlibrary archive.
type File struct {
	Path          string // the archive on disk
	Dir           string // extraction directory
	Manifest      Manifest
	DBPath        string
	DBHash        string            // SHA-256 of the checkpointed database (manifest hashes are unreliable)
	Modified      time.Time         // parsed userDataBackup.lastModifiedDate
	SchemaVersion int               // PRAGMA user_version
	NewFormat     bool              // database layout introduced in January 2027
	InstallID     string            // identifies the app database, "" for the old layout; see readInstallID
	Files         map[string]string // other entries (media, thumbnail): name in the archive -> path on disk
}

// Device returns the device name from the manifest.
func (f *File) Device() string { return f.Manifest.UserDataBackup.DeviceName }

// OpenDB opens a SQLite database file.
func OpenDB(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// Open extracts the archive at path into a new directory below workDir and
// folds a pending WAL into the database file.
func Open(path, workDir string) (*File, error) {
	dir, err := os.MkdirTemp(workDir, "jwl-")
	if err != nil {
		return nil, err
	}
	f := &File{Path: path, Dir: dir, Files: map[string]string{}}
	if err := f.extract(); err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	if err := f.prepareDB(); err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return f, nil
}

func (f *File) extract() error {
	zr, err := zip.OpenReader(f.Path)
	if err != nil {
		return err
	}
	defer zr.Close()

	var total int64
	extracted := map[string]string{}
	for _, e := range zr.File {
		name := e.Name
		if e.FileInfo().IsDir() {
			continue
		}
		if !safeEntryName(name) {
			return fmt.Errorf("unexpected entry %q in archive", name)
		}
		if e.UncompressedSize64 > maxEntrySize {
			return fmt.Errorf("entry %q too large", name)
		}
		total += int64(e.UncompressedSize64)
		if total > maxArchiveSize {
			return errors.New("archive too large")
		}
		dst := filepath.Join(f.Dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		if err := extractEntry(e, dst); err != nil {
			return err
		}
		extracted[name] = dst
	}

	raw, err := os.ReadFile(extracted[ManifestName])
	if err != nil {
		return errors.New("manifest.json missing")
	}
	if err := json.Unmarshal(raw, &f.Manifest); err != nil {
		return fmt.Errorf("manifest.json: %w", err)
	}
	dbName := f.Manifest.UserDataBackup.DatabaseName
	if dbName == "" {
		dbName = DefaultDBName
	}
	f.DBPath = extracted[dbName]
	if f.DBPath == "" {
		return fmt.Errorf("database %q missing", dbName)
	}
	if f.Modified, err = jwltime.Parse(f.Manifest.UserDataBackup.LastModifiedDate); err != nil {
		return fmt.Errorf("manifest lastModifiedDate: %w", err)
	}
	for name, p := range extracted {
		switch name {
		case ManifestName, dbName, dbName + "-wal", dbName + "-shm", dbName + "-journal":
		default:
			f.Files[name] = p
		}
	}
	return nil
}

// safeEntryName accepts plain relative paths such as "userData.db" and
// "independent-media/<uuid>" that stay inside the extraction directory.
func safeEntryName(name string) bool {
	return name != "." && !strings.ContainsAny(name, `\:`) && path.Clean(name) == name &&
		filepath.IsLocal(filepath.FromSlash(name))
}

func extractEntry(e *zip.File, dst string) error {
	rc, err := e.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, io.LimitReader(rc, maxEntrySize+1)); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// prepareDB checkpoints the WAL, switches to rollback journal and hashes the file.
func (f *File) prepareDB() error {
	db, err := OpenDB(f.DBPath)
	if err != nil {
		return err
	}
	for _, stmt := range []string{"PRAGMA wal_checkpoint(TRUNCATE)", "PRAGMA journal_mode=DELETE"} {
		if _, err := db.Exec(stmt); err != nil {
			db.Close()
			return fmt.Errorf("%s: %w", stmt, err)
		}
	}
	if err := db.QueryRow("PRAGMA user_version").Scan(&f.SchemaVersion); err != nil {
		db.Close()
		return err
	}
	if err := f.readInstallID(db); err != nil {
		db.Close()
		return fmt.Errorf("installation id: %w", err)
	}
	if err := db.Close(); err != nil {
		return err
	}
	f.DBHash, err = HashFile(f.DBPath)
	return err
}

// readInstallID derives InstallID from the row JW Library writes when it
// creates its database: on the app update and again on every restore of an
// old-format backup. The first migration is used, so later schema updates do
// not change the id. It stays empty if the row is missing.
func (f *File) readInstallID(db *sql.DB) error {
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = '_sqlx_migrations'").Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	f.NewFormat = true
	var installed, took string
	err := db.QueryRow(`SELECT CAST(installed_on AS TEXT), CAST(execution_time AS TEXT)
		FROM _sqlx_migrations ORDER BY version LIMIT 1`).Scan(&installed, &took)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(installed + "|" + took))
	f.InstallID = hex.EncodeToString(sum[:4])
	return nil
}

// Close removes the extraction directory.
func (f *File) Close() error { return os.RemoveAll(f.Dir) }

// HashFile returns the lowercase hex SHA-256 of a file.
func HashFile(path string) (string, error) {
	in, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer in.Close()
	h := sha256.New()
	if _, err := io.Copy(h, in); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// UnpaddedHex converts a hex digest into the form JW Library for iOS stores in
// IndependentMedia.Hash: every byte is printed without its leading zero
// ("0a" becomes "a", "00" becomes "0"), so the result can be shorter than the
// input. A string that is not valid hex is returned unchanged.
func UnpaddedHex(sum string) string {
	raw, err := hex.DecodeString(sum)
	if err != nil {
		return sum
	}
	var b strings.Builder
	for _, c := range raw {
		b.WriteString(strconv.FormatUint(uint64(c), 16))
	}
	return b.String()
}

// MatchesMediaHash reports whether delivered (IndependentMedia.Hash as stored
// by an app) describes the file with the hex SHA-256 fileSum. Both the regular
// and the unpadded notation are accepted. The delivered value is never padded
// back, because that would be ambiguous.
func MatchesMediaHash(fileSum, delivered string) bool {
	fileSum, delivered = strings.ToLower(fileSum), strings.ToLower(delivered)
	if fileSum == "" || delivered == "" {
		return false
	}
	return delivered == fileSum || delivered == UnpaddedHex(fileSum)
}

// Write creates a .jwlibrary archive at dest. files maps archive entry names
// to source paths (media files and the thumbnail).
func Write(dest string, m Manifest, dbPath string, files map[string]string) error {
	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(out)
	now := time.Now()
	add := func(name, src string) error {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: now})
		if err != nil {
			return err
		}
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		_, err = io.Copy(w, in)
		return err
	}
	err = func() error {
		names := make([]string, 0, len(files))
		for n := range files {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, name := range names {
			if err := add(name, files[name]); err != nil {
				return fmt.Errorf("add %s: %w", name, err)
			}
		}
		if err := add(m.UserDataBackup.DatabaseName, dbPath); err != nil {
			return err
		}
		raw, err := json.Marshal(m)
		if err != nil {
			return err
		}
		w, err := zw.CreateHeader(&zip.FileHeader{Name: ManifestName, Method: zip.Deflate, Modified: now})
		if err != nil {
			return err
		}
		_, err = w.Write(raw)
		return err
	}()
	if cerr := zw.Close(); err == nil {
		err = cerr
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dest)
	}
	return err
}
