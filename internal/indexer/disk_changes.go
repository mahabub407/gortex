package indexer

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/zzet/gortex/internal/graph"
)

// DiskChangeKind says how a file on disk differs from the index.
type DiskChangeKind string

const (
	DiskFileAdded    DiskChangeKind = "added"
	DiskFileModified DiskChangeKind = "modified"
	DiskFileDeleted  DiskChangeKind = "deleted"
)

// DiskChange is one file whose state on disk is not the indexed one.
type DiskChange struct {
	Path string // relative to the root, with forward slashes
	Kind DiskChangeKind
}

// ErrNoFileRecords reports an index that holds no file records to compare with.
var ErrNoFileRecords = errors.New("the index has no file records")

// DiskChanges compares the files under the root with the last published index.
// It covers the files the index would hold, sorted by path, and writes nothing.
//
// The index keeps a hash of the text of each file, not the text. Every file is
// read and compared by that hash, whatever its modification time says: a copy
// can keep the old time and bring other text. A file without a stored hash,
// such as some manifests, is compared by time alone.
func (idx *Indexer) DiskChanges(ctx context.Context) ([]DiskChange, error) {
	root := idx.rootPath
	if root == "" {
		return nil, ErrNoFileRecords
	}
	rows, err := idx.fileRecords(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrNoFileRecords
	}
	mtimes := idx.FileMtimes()
	indexed := func(rel string) indexedFile {
		row, hashed := rows[rel]
		mtime, timed := mtimes[rel]
		return indexedFile{row, mtime, hashed, timed}
	}

	var changes []DiskChange
	onDisk := make(map[string]bool, len(mtimes))
	err = idx.walkDisk(root, root, func(path string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		if adm := idx.admitFileInOpenDir(root, path, -1, d.Type()); !adm.admit && !adm.manifest {
			return nil
		}
		info, err := os.Stat(path)
		if fileIsGone(err) {
			return nil // removed during the walk: the pass below reports it
		}
		if err != nil {
			return err
		}
		rel := idx.relKey(path)
		onDisk[rel] = true
		if kind := idx.compareWithIndex(path, rel, info, indexed(rel)); kind != "" {
			changes = append(changes, DiskChange{rel, kind})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	gone := func(rel string) {
		if onDisk[rel] {
			return
		}
		onDisk[rel] = true // in both maps, but reported once
		// A file that is there but no longer admitted was excluded, not deleted.
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); fileIsGone(err) {
			changes = append(changes, DiskChange{rel, DiskFileDeleted})
		}
	}
	for rel := range rows {
		gone(rel)
	}
	for rel := range mtimes {
		gone(rel)
	}
	slices.SortFunc(changes, func(a, b DiskChange) int { return strings.Compare(a.Path, b.Path) })
	return changes, nil
}

// DiskChangeOf is DiskChanges for one file, named relative to the root. It
// looks at no other file, so the size of the folder doesn't matter to it.
func (idx *Indexer) DiskChangeOf(ctx context.Context, file string) ([]DiskChange, error) {
	root := idx.rootPath
	if root == "" {
		return nil, ErrNoFileRecords
	}
	path := filepath.Join(root, filepath.FromSlash(file))
	rel := idx.relKey(path)
	indexed, err := idx.indexedFileRecord(ctx, rel)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(root); err != nil {
		return nil, err // a root that is gone says nothing about its files
	}
	if walked, err := walkReaches(root, path); err != nil || !walked {
		return nil, err
	}
	info, err := os.Stat(path)
	if fileIsGone(err) {
		if indexed.hashed || indexed.timed {
			return []DiskChange{{rel, DiskFileDeleted}}, nil
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if info.IsDir() || !idx.admitScopedWalkFile(root, path) {
		return nil, nil
	}
	if kind := idx.compareWithIndex(path, rel, info, indexed); kind != "" {
		return []DiskChange{{rel, kind}}, nil
	}
	return nil, ctx.Err()
}

// walkReaches reports whether a walk of root gets as far as the folder path is
// in. It doesn't go through a link to a folder, so neither may one file's check.
func walkReaches(root, path string) (bool, error) {
	for dir := filepath.Dir(path); len(dir) > len(root); dir = filepath.Dir(dir) {
		info, err := os.Lstat(dir)
		if err != nil && !fileIsGone(err) {
			return false, err
		}
		if err == nil && info.Mode()&fs.ModeSymlink != 0 {
			return false, nil
		}
	}
	return true, nil
}

// fileIsGone also covers a parent folder that a file has taken the place of.
func fileIsGone(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// indexedFile is what the index knows about the content of one file.
type indexedFile struct {
	row           graph.FileMetaRow
	mtime         int64
	hashed, timed bool // whether row and mtime are there
}

// indexedFileRecord reads the record of one file. ErrNoFileRecords means that
// the index has none for any file.
func (idx *Indexer) indexedFileRecord(ctx context.Context, rel string) (indexedFile, error) {
	var out indexedFile
	idx.mtimeMu.RLock()
	out.mtime, out.timed = idx.fileMtimes[rel]
	idx.mtimeMu.RUnlock()

	graphPath := idx.prefixPath(rel)
	var rows map[string]graph.FileMetaRow
	var err error
	switch reader := idx.graph.(type) {
	case *graph.Graph: // its context reader gives up while a writer is busy
		rows, err = reader.FileMetasByPaths(idx.repoPrefix, []string{graphPath})
	case fileMetaPathContextReader:
		rows, err = reader.FileMetasByPathsContext(ctx, idx.repoPrefix, []string{graphPath})
	case graph.FileMetaPathReader:
		rows, err = reader.FileMetasByPaths(idx.repoPrefix, []string{graphPath})
	}
	if err != nil {
		return out, err
	}
	out.row = rows[graphPath]
	if out.hashed = out.row.ContentHash != ""; out.hashed {
		return out, nil
	}
	all, err := idx.fileRecords(ctx)
	if err == nil && len(all) == 0 {
		err = ErrNoFileRecords
	}
	return out, err
}

// compareWithIndex says how a file that is on disk differs from its record, or
// "" when it doesn't.
func (idx *Indexer) compareWithIndex(path, rel string, info fs.FileInfo, indexed indexedFile) DiskChangeKind {
	sameTime := indexed.timed && indexed.mtime == info.ModTime().UnixNano()
	same := sameTime
	switch {
	case indexed.hashed:
		text, err := idx.sameIndexedText(path, rel, info, indexed.row)
		// The time is all there is to go by for a file that can't be read.
		same = text || err != nil && sameTime
	case !indexed.timed:
		return DiskFileAdded
	}
	if same {
		return ""
	}
	return DiskFileModified
}

// fileRecords returns the published content records of the repository, keyed by
// path relative to the root. Rows without a hash are left out.
func (idx *Indexer) fileRecords(ctx context.Context) (map[string]graph.FileMetaRow, error) {
	var rows []graph.FileMetaRow
	var err error
	switch reader := idx.graph.(type) {
	case interface {
		FileMetasForRepoContext(context.Context, string) ([]graph.FileMetaRow, error)
	}:
		rows, err = reader.FileMetasForRepoContext(ctx, idx.repoPrefix)
	case graph.FileMetaReader:
		rows, err = reader.FileMetasForRepo(idx.repoPrefix)
	}
	if err != nil {
		return nil, err
	}
	out := make(map[string]graph.FileMetaRow, len(rows))
	for _, row := range rows {
		if rel, ok := idx.graphPathRelKey(row.FilePath); ok && row.ContentHash != "" {
			out[rel] = row
		}
	}
	return out, nil
}

// sameIndexedText reports whether the file still has the text row describes. A
// file over the size limit is not read: the index never holds such text.
func (idx *Indexer) sameIndexedText(path, rel string, info fs.FileInfo, row graph.FileMetaRow) (bool, error) {
	if limit := idx.config.MaxFileSize; limit > 0 && info.Size() > limit {
		return false, nil
	}
	src, err := readFileWithinRoot(idx.rootPath, path)
	if err != nil {
		return false, err
	}
	src = idx.transforms.run(rel, src)
	return len(src) == row.Size && contentHashForSource(src) == row.ContentHash, nil
}
