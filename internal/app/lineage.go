package app

import (
	"github.com/chaosben/jwlSyncFolderMerger/internal/jwlfile"
	"github.com/chaosben/jwlSyncFolderMerger/internal/model"
)

// A merge needs to know which state a backup started from, not which device
// wrote it. Since January 2027 JW Library reports generic device names (every
// Android device is "Android"), but its database carries an installation id
// that is created anew whenever a current.jwlibrary is restored. Backups with
// the same name and installation id form a lineage; the generation marker
// tells where a new lineage started. Backups without an installation id
// (older app versions) are tracked by device name.

// lineageKey names the history a backup belongs to. It is also the name of
// its file below archive/devices and on the status page.
func lineageKey(f *jwlfile.File) string {
	if f.InstallID == "" {
		return f.Device()
	}
	return f.Device() + "-" + f.InstallID
}

// Limits for recognising the predecessor of a lineage, see bridge.
const (
	bridgeMinMarks = 20   // fewer common highlights prove nothing
	bridgeMatch    = 0.99 // share of common highlights with the same id
	bridgeRunnerUp = 0.95 // any other device this close makes it ambiguous
)

// bridge connects a new lineage with the last backup the same device wrote
// before the app update. The update keeps the internal highlight ids, so the
// predecessor is the one old backup that agrees on them. An ambiguous match is
// ignored: the lineage then starts from its generation marker or, without one,
// can only add. Once no old backups are left this does nothing.
//
// Note ids are no evidence, they often agree between different devices.
func (r *runner) bridge(devices map[string]*device) {
	claims := map[*device][]*device{} // old device -> lineages that match it
	for _, d := range devices {
		if d.installID == "" || d.base != nil || len(d.incoming) == 0 {
			continue
		}
		if old := predecessor(d.incoming[0], devices); old != nil {
			claims[old] = append(claims[old], d)
		}
	}
	for old, ds := range claims {
		if len(ds) != 1 {
			r.log.Info("several new backups match the same old one, ignoring it", "device", old.name)
			continue
		}
		d := ds[0]
		r.log.Info("device continues after app update", "device", d.name, "previously", old.name)
		if old.base != nil {
			d.base = old.base
			d.extras = append(d.extras, old.base.file.Path) // replaced by the new lineage
		}
		d.extras = append(d.extras, old.extras...)
		d.incoming = append(append([]*loaded(nil), old.incoming...), d.incoming...)
		delete(devices, old.name)
	}
}

func predecessor(first *loaded, devices map[string]*device) *device {
	var best *device
	var bestScore, second float64
	for _, o := range devices {
		last := o.latest()
		if o.installID != "" || last == nil || last.snap.DB.Marker != first.snap.DB.Marker {
			continue
		}
		s := sameMarkIDs(last.snap.DB, first.snap.DB)
		if s > bestScore {
			best, bestScore, second = o, s, bestScore
		} else if s > second {
			second = s
		}
	}
	if best == nil || bestScore < bridgeMatch || second >= bridgeRunnerUp ||
		best.latest().snap.Time.After(first.snap.Time) {
		return nil
	}
	return best
}

// sameMarkIDs returns the share of common highlights that have the same id in
// both databases, or 0 if there are too few of them to tell.
func sameMarkIDs(old, db *model.DB) float64 {
	common, same := 0, 0
	for g, id := range old.MarkIDs {
		if other, ok := db.MarkIDs[g]; ok {
			common++
			if other == id {
				same++
			}
		}
	}
	if common < bridgeMinMarks || common*2 < len(old.MarkIDs) {
		return 0
	}
	return float64(same) / float64(common)
}
