package indexer

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/graph/store_sqlite"
)

func TestDiskChangesComparesTheFolderWithTheIndex(t *testing.T) {
	dir := t.TempDir()
	path := func(name string) string { return filepath.Join(dir, name) }
	require.NoError(t, os.MkdirAll(path("pkg"), 0o755))
	for _, name := range []string{"edit.go", "del.go", "old.go", "touch.go", "stable.go", "pkg/edit.go"} {
		writeFile(t, path(name), "package main\n")
	}
	idx := newTestIndexer(graph.New())
	_, err := idx.DiskChanges(t.Context())
	require.ErrorIs(t, err, ErrNoFileRecords)
	_, err = idx.Index(dir)
	require.NoError(t, err)

	changes, err := idx.DiskChanges(t.Context())
	require.NoError(t, err)
	require.Empty(t, changes)

	writeFile(t, path("add.go"), "package main\n")
	writeFile(t, path("picture.unknown"), "not a file the index holds")
	bumpMtime(t, path("edit.go"), "package main\n\nfunc Edit() {}\n")
	bumpMtime(t, path("pkg/edit.go"), "package mine\n") // same length
	require.NoError(t, os.Remove(path("del.go")))
	require.NoError(t, os.Rename(path("old.go"), path("new.go")))
	later := time.Now().Add(2 * time.Second)
	require.NoError(t, os.Chtimes(path("touch.go"), later, later))

	before := idx.FileMtimes()
	changes, err = idx.DiskChanges(t.Context())
	require.NoError(t, err)
	require.Equal(t, []DiskChange{
		{"add.go", DiskFileAdded},
		{"del.go", DiskFileDeleted},
		{"edit.go", DiskFileModified},
		{"new.go", DiskFileAdded},
		{"old.go", DiskFileDeleted},
		{"pkg/edit.go", DiskFileModified},
	}, changes)
	require.Equal(t, before, idx.FileMtimes(), "the comparison must not move the index")

	// What the index publishes is the new baseline.
	require.NoError(t, idx.IndexFile(path("edit.go")))
	changes, err = idx.DiskChanges(t.Context())
	require.NoError(t, err)
	require.NotContains(t, changes, DiskChange{"edit.go", DiskFileModified})
	require.Len(t, changes, 5)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = idx.DiskChanges(ctx)
	require.ErrorIs(t, err, context.Canceled)

	// A root that is gone says nothing about its files.
	require.NoError(t, os.RemoveAll(dir))
	_, err = idx.DiskChanges(t.Context())
	require.Error(t, err)
}

// The keys stay relative to the root when the repository has a prefix.
func TestDiskChangesWithARepositoryPrefix(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.go"), "package main\n")
	idx := newTestIndexer(graph.New())
	idx.SetRepoPrefix("app")
	_, err := idx.Index(dir)
	require.NoError(t, err)

	changes, err := idx.DiskChanges(t.Context())
	require.NoError(t, err)
	require.Empty(t, changes)

	bumpMtime(t, filepath.Join(dir, "a.go"), "package main\n\nvar A int\n")
	changes, err = idx.DiskChanges(t.Context())
	require.NoError(t, err)
	require.Equal(t, []DiskChange{{"a.go", DiskFileModified}}, changes)
}

// A copy can keep the modification time of the file it replaces and have other
// text of the same length.
func TestDiskChangesComparesTextWhenTheTimeIsTheSame(t *testing.T) {
	dir := t.TempDir()
	kept, touched := filepath.Join(dir, "kept.go"), filepath.Join(dir, "touched.go")
	writeFile(t, kept, "package main\n\nvar A = 1\n")
	writeFile(t, touched, "package main\n")
	idx := newTestIndexer(graph.New())
	_, err := idx.Index(dir)
	require.NoError(t, err)

	info, err := os.Stat(kept)
	require.NoError(t, err)
	writeFile(t, kept, "package main\n\nvar A = 2\n")
	require.NoError(t, os.Chtimes(kept, info.ModTime(), info.ModTime()))
	later := time.Now().Add(2 * time.Second)
	require.NoError(t, os.Chtimes(touched, later, later))

	want := []DiskChange{{"kept.go", DiskFileModified}}
	changes, err := idx.DiskChanges(t.Context())
	require.NoError(t, err)
	require.Equal(t, want, changes)
	changes, err = idx.DiskChangeOf(t.Context(), "kept.go")
	require.NoError(t, err)
	require.Equal(t, want, changes)
	changes, err = idx.DiskChangeOf(t.Context(), "touched.go")
	require.NoError(t, err)
	require.Empty(t, changes)
}

// recordReads is a transform that changes nothing and notes each file it gets,
// which is each file whose text is read.
type recordReads struct{ files *[]string }

func (recordReads) name() string        { return "record reads" }
func (recordReads) matches(string) bool { return true }
func (recordReads) asLanguage() string  { return "" }
func (r recordReads) apply(path string, src []byte) ([]byte, error) {
	*r.files = append(*r.files, path)
	return src, nil
}

// One file gets the answer it has in the comparison of the whole folder, and
// nothing else is read for it.
func TestDiskChangeOfReadsOnlyThatFile(t *testing.T) {
	for _, prefix := range []string{"", "app"} {
		t.Run("prefix "+prefix, func(t *testing.T) {
			store, err := store_sqlite.Open(filepath.Join(t.TempDir(), "store.sqlite"))
			require.NoError(t, err)
			t.Cleanup(func() { _ = store.Close() })
			dir := t.TempDir()
			path := func(name string) string { return filepath.Join(dir, filepath.FromSlash(name)) }
			for _, name := range []string{"pkg", "swap", "vendor"} {
				require.NoError(t, os.MkdirAll(path(name), 0o755))
			}
			for _, name := range []string{"edit.go", "del.go", "touch.go", "stable.go", "pkg/edit.go", "swap/in.go"} {
				writeFile(t, path(name), "package main\n")
			}
			idx := newTestIndexer(store)
			idx.SetRepoPrefix(prefix)
			_, err = idx.DiskChangeOf(t.Context(), "edit.go")
			require.ErrorIs(t, err, ErrNoFileRecords)
			_, err = idx.Index(dir)
			require.NoError(t, err)

			writeFile(t, path("add.go"), "package main\n")
			writeFile(t, path("vendor/lib.go"), "package lib\n")
			writeFile(t, path("picture.unknown"), "not a file the index holds")
			bumpMtime(t, path("edit.go"), "package main\n\nfunc Edit() {}\n")
			bumpMtime(t, path("pkg/edit.go"), "package mine\n")
			require.NoError(t, os.Remove(path("del.go")))
			require.NoError(t, os.RemoveAll(path("swap"))) // a file takes the folder's place
			writeFile(t, path("swap"), "now a file")
			later := time.Now().Add(2 * time.Second)
			require.NoError(t, os.Chtimes(path("touch.go"), later, later))

			all, err := idx.DiskChanges(t.Context())
			require.NoError(t, err)
			require.Equal(t, []DiskChange{
				{"add.go", DiskFileAdded},
				{"del.go", DiskFileDeleted},
				{"edit.go", DiskFileModified},
				{"pkg/edit.go", DiskFileModified},
				{"swap/in.go", DiskFileDeleted},
			}, all)

			var read []string
			idx.transforms.transforms = append(idx.transforms.transforms, recordReads{&read})
			byFile := []DiskChange{}
			for _, name := range []string{
				"add.go", "del.go", "edit.go", "pkg/edit.go", "swap/in.go",
				"touch.go", "stable.go", "vendor/lib.go", "picture.unknown", "never.go", "pkg",
			} {
				read = nil
				changes, err := idx.DiskChangeOf(t.Context(), name)
				require.NoError(t, err, name)
				byFile = append(byFile, changes...)
				require.Subset(t, []string{name}, read)
			}
			require.Equal(t, all, byFile)

			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			_, err = idx.DiskChangeOf(ctx, "stable.go")
			require.ErrorIs(t, err, context.Canceled)
			require.NoError(t, os.RemoveAll(dir))
			_, err = idx.DiskChangeOf(t.Context(), "edit.go")
			require.Error(t, err)
		})
	}
}

// The walk of the folder does not go through a link to a folder, so a file
// named through one is not a new file either.
func TestDiskChangeOfDoesNotGoThroughALinkedFolder(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "pkg"), 0o755))
	writeFile(t, filepath.Join(dir, "pkg", "a.go"), "package pkg\n")
	idx := newTestIndexer(graph.New())
	_, err := idx.Index(dir)
	require.NoError(t, err)
	if err := os.Symlink(filepath.Join(dir, "pkg"), filepath.Join(dir, "link")); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	writeFile(t, filepath.Join(dir, "pkg", "new.go"), "package pkg\n")

	all, err := idx.DiskChanges(t.Context())
	require.NoError(t, err)
	require.Equal(t, []DiskChange{{"pkg/new.go", DiskFileAdded}}, all)
	for _, name := range []string{"link/a.go", "link/new.go"} {
		changes, err := idx.DiskChangeOf(t.Context(), name)
		require.NoError(t, err)
		require.Empty(t, changes, name)
	}
}
