package files

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gitea.lan/matthew/fog/internal/apps"
	"gitea.lan/matthew/fog/internal/jobs"
	"gitea.lan/matthew/fog/internal/nas"
)

// The Large app files: the attachments, archives and uploads an app keeps
// for itself, which are usually most of its bytes. In Drive they stay
// where they are — Apps/Clerk/files, inside the app's own folder — and the
// app's spec marks the volume "blobs" (apps.ClassBlobs). What can change is
// the disk under them: with a location set (Settings › Storage), each such
// volume's folder is bound from <location>/<App>/<volume>, one bind per
// volume, over its place inside Apps. The rest of Apps — the settings and
// small databases — stays on the fast disk.
//
// There is no third folder at the root, on purpose: people find an app's
// files under the app, and the only new idea is where its large ones are
// kept. Like Apps and Content, the bind is fog's to make at every start
// (EnsurePlacements) and before every deploy (EnsurePlacementsFor).
//
// A volume that becomes "blobs" while a location is set already has files
// on the fast disk. Binding over them would hide them from the app, so fog
// doesn't: the volume is left Waiting, the app keeps using its files where
// they are, and the next "Move waiting files" job (MovePlacement with the
// location it already has) carries them over.

// SettingAppFilesLocation is the Large app files' location: an absolute
// host path, or empty for "with the rest of Apps".
const SettingAppFilesLocation = "files_app_files_location"

// AppFilesFolder names the Large app files where a folder's name goes: in
// Status.Placements, MovePlacement and Location.
const AppFilesFolder = "App files"

// placedName is how a placed folder is named in a sentence.
func placedName(folder string) string {
	if folder == AppFilesFolder {
		return "the Large app files"
	}
	return folder
}

// AppFilesVolume is one app volume that holds large files of its own.
type AppFilesVolume struct {
	App    string `json:"app"`
	Volume string `json:"volume"`
	// Path is the volume's folder in Drive, "Apps/Clerk/files".
	Path string `json:"path"`
	// Bound: its bytes are at Location and mounted over Path.
	Bound    bool   `json:"bound"`
	Location string `json:"location,omitempty"`
	// Waiting: its files are still on the disk under Apps, and move with
	// the next "Move waiting files".
	Waiting bool   `json:"waiting,omitempty"`
	Error   string `json:"error,omitempty"`
	Bytes   int64  `json:"bytes,omitempty"`
}

// appFilesVol is one blobs volume as the binding works on it.
type appFilesVol struct {
	app, volume string
	rel         string // Drive-relative, "Apps/Clerk/files"
	mp          string // where it is in the live root
}

// appFilesVolumes lists the volumes that belong with the Large app files:
// "blobs" volumes in their own app's folder under Apps. A blobs volume
// anywhere else (fog-managed, a host path) has no folder in Drive to bind
// over; the issues sweep asks for it to move.
func (m *Manager) appFilesVolumes(root string) []appFilesVol {
	if m.MountedPaths == nil || root == "" {
		return nil
	}
	var out []appFilesVol
	seen := map[string]bool{}
	for _, mp := range m.MountedPaths() {
		if mp.Class != apps.ClassBlobs {
			continue
		}
		p := filepath.Clean(mp.Path)
		rel, err := filepath.Rel(root, p)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			continue
		}
		rel = filepath.ToSlash(rel)
		// Inside the app's own folder, and not the folder itself: the
		// folder is the app's state too.
		if !(apps.Volume{Files: rel}).IsAppData(mp.App) || strings.EqualFold(rel, apps.AppDataFolder(mp.App)) {
			continue
		}
		if seen[strings.ToLower(rel)] {
			continue // a sidecar's mount of the same volume
		}
		seen[strings.ToLower(rel)] = true
		out = append(out, appFilesVol{app: mp.App, volume: mp.Volume, rel: rel, mp: p})
	}
	return out
}

// appFilesSource is where a volume's bytes live at loc: <loc>/<App>/<volume>,
// the volume's path inside Apps.
func appFilesSource(loc, rel string) string {
	sub := rel[len(AppsDir)+1:]
	return filepath.Join(loc, filepath.FromSlash(sub))
}

// ensureAppFiles binds each Large app files volume that is not bound yet,
// under placeMu, and returns the folders it bound just now.
func (m *Manager) ensureAppFiles(ctx context.Context, root string) []string {
	loc := m.Location(AppFilesFolder)
	vols := m.appFilesVolumes(root)
	m.pmu.Lock()
	m.appWaiting = map[string]bool{}
	m.pmu.Unlock()
	if loc == "" {
		for _, v := range vols {
			m.setOffline(v.rel, "")
		}
		return nil
	}
	appsDown := m.placementOffline(AppsDir)
	var fresh []string
	for _, v := range vols {
		if appsDown != "" {
			m.setOffline(v.rel, "Apps is not available: "+appsDown)
			continue
		}
		src := appFilesSource(loc, v.rel)
		if sameDir(src, v.mp) {
			m.setOffline(v.rel, "")
			continue
		}
		if !mountedPoints()[v.mp] && hasFiles(v.mp) {
			// Files on the fast disk already: left for the move job.
			m.setOffline(v.rel, "")
			m.pmu.Lock()
			m.appWaiting[v.rel] = true
			m.pmu.Unlock()
			continue
		}
		bound, err := m.bind(ctx, src, v.mp)
		if err != nil {
			m.setOffline(v.rel, err.Error())
			m.Log.Warn("files: large app files are not available", "path", v.rel, "location", src, "err", err)
			continue
		}
		m.setOffline(v.rel, "")
		if bound {
			m.Log.Info("files: large app files bound", "path", v.rel, "location", src)
			fresh = append(fresh, v.mp)
		}
	}
	return fresh
}

// appFilesWaiting reports whether rel's files are still waiting to move.
func (m *Manager) appFilesWaiting(rel string) bool {
	m.pmu.Lock()
	defer m.pmu.Unlock()
	return m.appWaiting[rel]
}

// appFilesNeeded names the Large app files volumes a deploy with these
// host paths depends on, when a location is set.
func (m *Manager) appFilesNeeded(root string, hostPaths []string) []string {
	if m.Location(AppFilesFolder) == "" {
		return nil
	}
	var out []string
	for _, v := range m.appFilesVolumes(root) {
		for _, p := range hostPaths {
			if IsUnder(p, v.mp) || IsUnder(v.mp, p) {
				out = append(out, v.rel)
				break
			}
		}
	}
	return out
}

// unbindAppFiles takes down every Large app files bind under root; the
// caller holds placeMu. The next EnsurePlacements puts them back.
func (m *Manager) unbindAppFiles(ctx context.Context, root string) error {
	if m.Location(AppFilesFolder) == "" {
		return nil
	}
	for _, v := range m.appFilesVolumes(root) {
		if err := m.unbind(ctx, v.mp); err != nil {
			return fmt.Errorf("unmounting %s: %w", v.rel, err)
		}
		m.setOffline(v.rel, "moving")
	}
	return nil
}

// foreignMountsUnder is mountsUnder(dir) less the Large app files' own
// binds inside the Apps folder at appsMP, which a move of Apps handles.
func (m *Manager) foreignMountsUnder(dir, appsMP string) []string {
	ours := map[string]bool{}
	if filepath.Base(appsMP) == AppsDir {
		for _, v := range m.appFilesVolumes(filepath.Dir(appsMP)) {
			ours[v.mp] = true
		}
	}
	var out []string
	for _, p := range mountsUnder(dir) {
		if !ours[p] {
			out = append(out, p)
		}
	}
	return out
}

// appFilesGuard refuses a write that would land on the wrong disk: into a
// Large app files folder whose location is not available (it would go to
// the empty folder underneath), and a rename or trash of the folder
// itself, which is a mount.
func (m *Manager) appFilesGuard(rel string) error {
	loc := m.Location(AppFilesFolder)
	if loc == "" || !strings.HasPrefix(strings.ToLower(rel), strings.ToLower(AppsDir)+"/") {
		return nil
	}
	for _, v := range m.appFilesVolumes(m.Root()) {
		if !underTopRel(rel, v.rel) || m.appFilesWaiting(v.rel) {
			continue
		}
		if reason := m.placementOffline(v.rel); reason != "" {
			return fmt.Errorf("%s lives with the Large app files at %s, which is not available: %s", v.rel, loc, reason)
		}
		if strings.EqualFold(rel, v.rel) {
			return fmt.Errorf("%s lives with the Large app files at %s; change that in Settings › Storage › Drive", v.rel, loc)
		}
	}
	return nil
}

// underTopRel: rel is top or inside it, as Drive compares names.
func underTopRel(rel, top string) bool {
	return strings.EqualFold(rel, top) || strings.HasPrefix(strings.ToLower(rel), strings.ToLower(top)+"/")
}

// appFilesLocationOf is, for the Drive page's badge, where a Large app
// files volume's bytes are when they are bound from the location; "" for
// anything else.
func (m *Manager) appFilesLocationOf(rel string, mp MountedPath) string {
	if mp.Class != apps.ClassBlobs {
		return ""
	}
	loc := m.Location(AppFilesFolder)
	if loc == "" || !strings.HasPrefix(strings.ToLower(rel), strings.ToLower(AppsDir)+"/") {
		return ""
	}
	src := appFilesSource(loc, rel)
	if !sameDir(src, mp.Path) {
		return ""
	}
	return src
}

// appFilesPlacement is the Large app files' row on the Storage page.
func (m *Manager) appFilesPlacement(mounts map[string]bool) Placement {
	root := m.Root()
	loc := m.Location(AppFilesFolder)
	p := Placement{Folder: AppFilesFolder, Location: loc}
	var ix *Index
	if i, err := m.Index(); err == nil {
		ix = i
	}
	p.Bound = loc != ""
	for _, v := range m.appFilesVolumes(root) {
		av := AppFilesVolume{App: v.app, Volume: v.volume, Path: v.rel}
		if ix != nil {
			if n, err := ix.Get(v.rel); err == nil {
				av.Bytes = n.Size
			}
		}
		if loc != "" {
			src := appFilesSource(loc, v.rel)
			switch {
			case m.appFilesWaiting(v.rel):
				av.Waiting = true
			case m.placementOffline(v.rel) != "":
				av.Error = m.placementOffline(v.rel)
			case sameDir(src, v.mp):
				av.Bound, av.Location = true, src
			default:
				av.Error = "not mounted yet"
			}
			if av.Error != "" {
				p.Bound = false
				if p.Error == "" {
					p.Error = fmt.Sprintf("%s: %s", v.rel, av.Error)
				}
			}
		}
		p.Volumes = append(p.Volumes, av)
	}
	at := loc
	if at == "" {
		at = filepath.Join(root, AppsDir)
	}
	p.FsMount = "/"
	for mp := range mounts {
		if IsUnder(at, mp) && len(mp) > len(p.FsMount) {
			p.FsMount = mp
		}
	}
	if fs, stale, err := nas.Statfs(at); err == nil && !stale {
		p.TotalBytes = uint64(fs.Blocks) * uint64(fs.Bsize)
		p.FreeBytes = uint64(fs.Bavail) * uint64(fs.Bsize)
	}
	return p
}

// moveAppFiles is MovePlacement for the Large app files. to is a host
// path, or "" for back with the rest of Apps; "move" carries every
// volume's files there, "adopt" uses what is already at to. With to the
// location already set, "move" carries over the volumes still Waiting.
func (m *Manager) moveAppFiles(to, mode string) (jobs.Job, error) {
	if mode != "move" && mode != "adopt" {
		return jobs.Job{}, errors.New("mode must be move or adopt")
	}
	if to != "" {
		to = filepath.Clean(to)
	}
	root := m.Root()
	cur := m.Location(AppFilesFolder)
	vols := m.appFilesVolumes(root)
	waiting := 0
	for _, v := range vols {
		if m.appFilesWaiting(v.rel) {
			waiting++
		}
	}
	if to == cur && (cur == "" || mode != "move" || waiting == 0) {
		return jobs.Job{}, errors.New("the Large app files already live there")
	}
	if to != cur {
		if to != "" {
			if err := m.validatePlacement(AppFilesFolder, to); err != nil {
				return jobs.Job{}, err
			}
		} else if !bindSupported {
			return jobs.Job{}, errors.New("placing a folder on another disk needs a Linux host")
		}
	}
	if m.placementOffline(AppsDir) != "" {
		return jobs.Job{}, fmt.Errorf("Apps is not available (%s); fix that first", m.placementOffline(AppsDir))
	}
	for _, v := range vols {
		switch {
		case mode == "move" && to != "" && to != cur:
			if has, _ := hasContent(appFilesSource(to, v.rel)); has {
				return jobs.Job{}, fmt.Errorf("%s is not empty; choose Adopt to use what is there, or pick an empty folder", appFilesSource(to, v.rel))
			}
		case mode == "move" && to == "" && cur != "":
			if m.placementOffline(v.rel) != "" {
				return jobs.Job{}, fmt.Errorf("%s's files at %s are not available (%s); fix that first", v.rel, cur, m.placementOffline(v.rel))
			}
		case mode == "adopt" && to != "":
			// Adopting would hide what is still on the fast disk.
			if !mountedPoints()[v.mp] && hasFiles(v.mp) {
				return jobs.Job{}, fmt.Errorf("%s still has files on this server's disk; choose Move instead", v.rel)
			}
		}
	}

	label := "Move the Large app files to " + to
	switch {
	case to == cur:
		label = "Move the waiting app files to " + to
	case mode == "move" && to == "":
		label = "Move the Large app files back into Apps"
	case mode == "adopt" && to == "":
		label = "Keep the Large app files with Apps again"
	case mode == "adopt":
		label = "Adopt the Large app files at " + to
	}
	job, ok := m.Jobs.StartExclusive("placement", label, func(ctx context.Context, p *jobs.Progress) (err error) {
		if m.StopAppsUnder != nil {
			p.Current("stopping the apps that use them")
			var stopped []string
			defer func() {
				if len(stopped) > 0 && m.StartApps != nil {
					p.Current("starting the apps again")
					if serr := m.StartApps(context.WithoutCancel(ctx), stopped); serr != nil && err == nil {
						err = fmt.Errorf("moved, but some apps did not start: %w", serr)
					}
				}
			}()
			for _, v := range vols {
				names, serr := m.StopAppsUnder(ctx, v.mp)
				for _, n := range names {
					if !containsFold(stopped, n) {
						stopped = append(stopped, n)
					}
				}
				if serr != nil {
					return serr
				}
			}
		}
		for _, v := range vols {
			defer m.freeze(v.rel)()
		}
		m.placeMu.Lock()
		err = m.relocateAppFiles(ctx, vols, cur, to, mode, p)
		m.placeMu.Unlock()
		err = m.moveRefused("Moving the Large app files", err)
		if err != nil {
			m.EnsurePlacements(context.WithoutCancel(ctx))
			return err
		}
		m.Store.Audit("system", "files.placement", AppFilesFolder, mode+" "+to)
		m.EnsurePlacements(ctx)
		for _, v := range vols {
			if reason := m.placementOffline(v.rel); reason != "" {
				return fmt.Errorf("%s now lives at %s, but binding it failed: %s", v.rel, appFilesSource(to, v.rel), reason)
			}
		}
		if mode == "move" {
			for _, v := range vols {
				m.rebindShares(v.rel)
			}
		}
		p.Current("indexing")
		return m.Walk(ctx)
	}, "root-move", backupMoveJob)
	if !ok {
		return jobs.Job{}, errors.New("a Drive move is already running")
	}
	return job, nil
}

// relocateAppFiles moves each volume's bytes (for "move"), takes the old
// binds down and flips the setting; the binds to the new place are the
// caller's EnsurePlacements.
func (m *Manager) relocateAppFiles(ctx context.Context, vols []appFilesVol, cur, to, mode string, p *jobs.Progress) error {
	for _, v := range vols {
		bound := cur != "" && sameDir(appFilesSource(cur, v.rel), v.mp)
		if bound || mountedPoints()[v.mp] {
			if err := m.unbind(ctx, v.mp); err != nil {
				return fmt.Errorf("unmounting %s: %w", v.rel, err)
			}
			m.setOffline(v.rel, "moving")
		}
		if mode != "move" {
			continue
		}
		// Where its files are now: at the location it was bound from, or
		// still on the fast disk (never placed, or waiting).
		from := v.mp
		if bound {
			from = appFilesSource(cur, v.rel)
		} else if !hasFiles(v.mp) && cur != "" {
			if _, err := os.Stat(appFilesSource(cur, v.rel)); err == nil {
				from = appFilesSource(cur, v.rel)
			}
		}
		dest := v.mp
		if to != "" {
			dest = appFilesSource(to, v.rel)
		}
		if from == dest {
			continue
		}
		if dest == v.mp {
			// Back into Apps: the folder under the mount receives them.
			if has, _ := hasContent(v.mp); has {
				return fmt.Errorf("the folder under %s has files in it; empty %s first", v.rel, v.mp)
			}
		}
		p.Current("moving " + v.rel)
		// moveTree reads the destination's device: it must exist.
		if err := os.MkdirAll(dest, 0o755); err != nil {
			return err
		}
		if _, err := os.Stat(from); err == nil {
			if err := moveTree(ctx, from, dest, "", p); err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.MkdirAll(v.mp, 0o755); err != nil {
			return err
		}
	}
	if err := m.Store.SetSetting(SettingAppFilesLocation, to); err != nil {
		return err
	}
	if to == "" {
		for _, v := range vols {
			m.setOffline(v.rel, "")
		}
	}
	return nil
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

// cacheSet is the Drive folders apps mount as "cache" volumes: what an app
// can make again, which Drive's nightly snapshot leaves out without anyone
// excluding it by hand.
type cacheSet []string

// cacheFolders lists the cache volumes' folders in Drive.
func (m *Manager) cacheFolders() cacheSet {
	ms := m.Mounts()
	var out cacheSet
	for _, mp := range ms.list {
		if mp.Class != apps.ClassCache {
			continue
		}
		rel, err := filepath.Rel(ms.root, filepath.Clean(mp.Path))
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			continue
		}
		out = append(out, filepath.ToSlash(rel))
	}
	return out
}

func (cs cacheSet) covers(rel string) bool {
	if rel == "" {
		return false
	}
	for _, c := range cs {
		if underTopRel(rel, c) {
			return true
		}
	}
	return false
}

// FolderBytes is how much a Drive folder holds, as Drive's index last saw
// it; ok is false when the folder is not indexed.
func (m *Manager) FolderBytes(rel string) (int64, bool) {
	ix, err := m.Index()
	if err != nil {
		return 0, false
	}
	n, err := ix.Get(rel)
	if err != nil || n.Kind != "dir" {
		return 0, false
	}
	return n.Size, true
}
