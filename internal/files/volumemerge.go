// Merging an app's folder into one that already has files.
//
// A move needs an empty destination; adopting leaves the app's files
// behind. Between them is the common case of a library that already
// exists — Office's documents joining Content/Documents, where a scanner
// has been dropping files for months — and that is a merge: everything in
// the app's folder joins the destination, folders that exist on both sides
// are merged in turn, and a file that exists on both sides stops the whole
// thing before anything moves. Nothing is overwritten, ever.
//
// Except other systems' bookkeeping (visibility.go): a .DS_Store or a
// Synology @eaDir entry on both sides is a cache Finder or the NAS makes
// again, not a file anyone keeps. The destination's stays, the source's is
// dropped with the rest of the emptied source, and it is no clash — a
// merge of two folders a Mac and a NAS have both touched would otherwise
// never go through.
package files

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"gitea.lan/matthew/fog/internal/jobs"
)

// MergeClashError is a merge refused because the same names are files on
// both sides (or a file on one and a folder on the other). Nothing moved.
type MergeClashError struct {
	// Paths are the clashing names, relative to the folders, the first
	// mergeClashShown of them; More counts the rest.
	Paths []string
	More  int
}

const mergeClashShown = 10

func (e *MergeClashError) Error() string {
	s := "both folders have " + strings.Join(e.Paths, ", ")
	if e.More > 0 {
		s += fmt.Sprintf(" and %d more", e.More)
	}
	return s + "; rename or remove one of each, then merge again"
}

// MergeVolume merges the tree at srcAbs into the folder rel inside Drive.
// A destination that is missing or empty is an ordinary move (MoveVolume).
// Otherwise:
//
//  1. Both trees are compared, by descriptor, before anything moves. A name
//     that is a folder on both sides is merged; any other name on both
//     sides is a clash, and the merge is refused with them all named.
//  2. The source moves whole into the destination disk's reserved folder
//     (one rename on the same disk, else copied, verified and removed) —
//     the same descriptor-safe move as MoveVolume.
//  3. Its entries are renamed into the destination, on one disk now.
//
// A name that turned up at the destination between 1 and 3 (the app is
// stopped, but Drive is not) keeps both: the newcomer gets " (2)".
func (m *Manager) MergeVolume(ctx context.Context, srcAbs, rel string, p *jobs.Progress) error {
	rel, err := CleanRel(rel)
	if err != nil {
		return err
	}
	if rel == "" {
		return ErrBadName
	}
	root, _, err := m.rootAndIndex()
	if err != nil {
		return err
	}
	srcAbs = filepath.Clean(srcAbs)
	if srcAbs == filepath.Join(m.Root(), filepath.FromSlash(rel)) {
		return nil
	}
	old := pathUnderRoot(m.Root(), srcAbs)
	if old != "" && (IsUnder(rel, old) || IsUnder(old, rel)) {
		return fmt.Errorf("%w: cannot merge a folder with one inside it", ErrBadName)
	}

	dfd, err := openDirFD(root, rel)
	if errors.Is(err, ErrNotFound) {
		return m.MoveVolume(ctx, srcAbs, rel, p)
	}
	if err != nil {
		return err
	}
	names, err := readNames(dfd)
	if err != nil || len(names) == 0 {
		unix.Close(dfd)
		if err != nil {
			return err
		}
		return m.MoveVolume(ctx, srcAbs, rel, p)
	}
	defer unix.Close(dfd)

	srcName := filepath.Base(srcAbs)
	var spfd int
	if old != "" {
		spfd, err = openDirFD(root, parentOfRel(old))
	} else {
		spfd, err = openat(unix.AT_FDCWD, filepath.Dir(srcAbs), unix.O_RDONLY|unix.O_DIRECTORY, 0)
		if err != nil {
			err = mapOSError(&fs.PathError{Op: "open", Path: filepath.Dir(srcAbs), Err: err})
		}
	}
	if errors.Is(err, ErrNotFound) {
		return nil // nothing to bring: the destination is the whole answer
	}
	if err != nil {
		return err
	}
	defer unix.Close(spfd)
	sfd, err := openat(spfd, srcName, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return componentErr(spfd, srcName, srcAbs, err)
	}

	p.Current("comparing the two folders")
	var clashes []string
	more := 0
	err = mergeClashesAt(sfd, dfd, "", MaxDepth, func(rel string) {
		if len(clashes) < mergeClashShown {
			clashes = append(clashes, rel)
		} else {
			more++
		}
	})
	unix.Close(sfd)
	if err != nil {
		return err
	}
	if len(clashes) > 0 {
		return &MergeClashError{Paths: clashes, More: more}
	}

	defer m.freeze(rel)()
	if old != "" {
		defer m.freeze(old)()
	}
	// The staging folder is the destination disk's reserved one: the root's
	// .fog, or a placed folder's own.
	stageRel := stagingDir(m.placedFolder(rel))
	if err := mkdirAllNF(root, stageRel, 0o755); err != nil {
		return err
	}
	stfd, err := openDirFD(root, stageRel)
	if err != nil {
		return err
	}
	defer unix.Close(stfd)
	var b [8]byte
	rand.Read(b[:])
	stage := ".fog-merge-" + hex.EncodeToString(b[:])
	if err := moveDirAt(ctx, spfd, srcName, stfd, stage, ReservedDir, p); err != nil {
		return m.moveRefused("Merging an app's folder into Files/"+DisplayName(rel), err)
	}
	mfd, err := openat(stfd, stage, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("the files are in %s/%s, not yet merged: %w", stageRel, stage, err)
	}
	p.Current("merging")
	err = mergeInto(mfd, dfd, "", MaxDepth)
	unix.Close(mfd)
	if err != nil {
		return fmt.Errorf("merging stopped part way; what is left is in %s/%s: %w", stageRel, stage, err)
	}
	// What is left is folders emptied by the merge, the source's own
	// reserved folder, and the bookkeeping files the destination already had.
	if err := removeAllAt(stfd, stage); err != nil {
		m.Log.Warn("files: merge left its staging folder behind", "path", stageRel+"/"+stage, "err", err)
	}

	// The index re-reads the merged tree, every folder in it: what arrived
	// may be at any depth. The source's folders are gone from its parent.
	p.Current("indexing")
	if root, ix, err := m.rootAndIndex(); err == nil {
		if old != "" {
			m.refreshDir(root, ix, parentOfRel(old), true)
		}
		var dirs []string
		m.WalkTree(rel, func(r string, fi fs.FileInfo) error {
			if fi.IsDir() {
				dirs = append(dirs, r)
			}
			return ctx.Err()
		})
		for _, d := range dirs {
			m.refreshDir(root, ix, d, true)
		}
	}
	if old != "" {
		m.renamed(parentOfRel(old), parentOfRel(rel))
	}
	return nil
}

// mergeClashesAt reports every name under src that the same place under
// dst already has, unless both are folders (those are compared in turn).
// The source's top-level reserved folder is not compared: it is not moved.
func mergeClashesAt(src, dst int, rel string, depth int, clash func(string)) error {
	if depth <= 0 {
		return fmt.Errorf("%w: %s", ErrTooDeep, rel)
	}
	names, err := readNames(src)
	if err != nil {
		return err
	}
	for _, n := range names {
		if rel == "" && n == ReservedDir {
			continue
		}
		child := path.Join(rel, n)
		var dst1 unix.Stat_t
		switch err := fstatat(dst, n, &dst1); {
		case errors.Is(err, unix.ENOENT):
			continue
		case err != nil:
			return err
		}
		var src1 unix.Stat_t
		if err := fstatat(src, n, &src1); err != nil {
			return err
		}
		if statKind(&src1) != unix.S_IFDIR || statKind(&dst1) != unix.S_IFDIR {
			if !inSystemPath(child) {
				clash(child)
			}
			continue
		}
		sfd, err := openat(src, n, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
		if err != nil {
			return componentErr(src, n, child, err)
		}
		dfd, err := openat(dst, n, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
		if err != nil {
			unix.Close(sfd)
			return componentErr(dst, n, child, err)
		}
		err = mergeClashesAt(sfd, dfd, child, depth-1, clash)
		unix.Close(sfd)
		unix.Close(dfd)
		if err != nil {
			return err
		}
	}
	return nil
}

// mergeInto renames every entry of src into dst, merging folders both have.
// Both are on one disk. A name dst gained since the comparison keeps both.
func mergeInto(src, dst int, rel string, depth int) error {
	if depth <= 0 {
		return fmt.Errorf("%w: %s", ErrTooDeep, rel)
	}
	names, err := readNames(src)
	if err != nil {
		return err
	}
	for _, n := range names {
		if rel == "" && n == ReservedDir {
			continue
		}
		child := path.Join(rel, n)
		var dst1 unix.Stat_t
		err := fstatat(dst, n, &dst1)
		if errors.Is(err, unix.ENOENT) {
			err = renameNoReplace(src, n, dst, n)
			if err == nil {
				continue
			}
			if !errors.Is(err, unix.EEXIST) {
				return &fs.PathError{Op: "renameat", Path: child, Err: err}
			}
			err = fstatat(dst, n, &dst1)
		}
		if err != nil {
			return err
		}
		var src1 unix.Stat_t
		if err := fstatat(src, n, &src1); err != nil {
			return err
		}
		if statKind(&src1) == unix.S_IFDIR && statKind(&dst1) == unix.S_IFDIR {
			sfd, err := openat(src, n, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
			if err != nil {
				return componentErr(src, n, child, err)
			}
			dfd, err := openat(dst, n, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
			if err != nil {
				unix.Close(sfd)
				return componentErr(dst, n, child, err)
			}
			err = mergeInto(sfd, dfd, child, depth-1)
			unix.Close(sfd)
			unix.Close(dfd)
			if err != nil {
				return err
			}
			continue
		}
		// Bookkeeping on both sides: the destination's stays, and this one
		// is removed with the emptied source.
		if inSystemPath(child) {
			continue
		}
		// Arrived since the comparison: keep both.
		if err := renameKeepBoth(src, n, dst); err != nil {
			return &fs.PathError{Op: "renameat", Path: child, Err: err}
		}
	}
	return nil
}

// renameNoReplace renames without replacing what is at the other end: an
// existing destination answers EEXIST.
var renameNoReplace = func(oldfd int, oldname string, newfd int, newname string) error {
	return renameatNoReplace(oldfd, oldname, newfd, newname)
}

// renameKeepBoth renames n into dst under the first free "name (k)".
func renameKeepBoth(src int, n string, dst int) error {
	ext := path.Ext(n)
	base := strings.TrimSuffix(n, ext)
	if ext == n {
		base, ext = n, ""
	}
	for k := 2; k < 1000; k++ {
		cand := fmt.Sprintf("%s (%d)%s", base, k, ext)
		err := renameNoReplace(src, n, dst, cand)
		if !errors.Is(err, unix.EEXIST) {
			return err
		}
	}
	return unix.EEXIST
}

// MergeClashes is MergeVolume's comparison alone, for asking before an app
// is stopped: the clashes a merge of srcAbs into rel would refuse, or nil.
// A destination or source that isn't there has none.
func (m *Manager) MergeClashes(srcAbs, rel string) (*MergeClashError, error) {
	rel, err := CleanRel(rel)
	if err != nil {
		return nil, err
	}
	root, err := m.openRoot()
	if err != nil {
		return nil, err
	}
	dfd, err := openDirFD(root, rel)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer unix.Close(dfd)
	srcAbs = filepath.Clean(srcAbs)
	var spfd int
	if old := pathUnderRoot(m.Root(), srcAbs); old != "" {
		spfd, err = openDirFD(root, parentOfRel(old))
	} else {
		spfd, err = openat(unix.AT_FDCWD, filepath.Dir(srcAbs), unix.O_RDONLY|unix.O_DIRECTORY, 0)
		if err != nil {
			err = mapOSError(&fs.PathError{Op: "open", Path: filepath.Dir(srcAbs), Err: err})
		}
	}
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer unix.Close(spfd)
	sfd, err := openat(spfd, filepath.Base(srcAbs), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	if err != nil {
		return nil, componentErr(spfd, filepath.Base(srcAbs), srcAbs, err)
	}
	defer unix.Close(sfd)
	ce := &MergeClashError{}
	if err := mergeClashesAt(sfd, dfd, "", MaxDepth, func(rel string) {
		if len(ce.Paths) < mergeClashShown {
			ce.Paths = append(ce.Paths, rel)
		} else {
			ce.More++
		}
	}); err != nil {
		return nil, err
	}
	if len(ce.Paths) == 0 {
		return nil, nil
	}
	return ce, nil
}
