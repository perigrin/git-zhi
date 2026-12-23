// ABOUTME: Tests that WriteEntity is conditional on the tip the Store read (#35):
// ABOUTME: a write based on stale content is refused, and concurrent writers lose nothing.
package storage_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/perigrin/git-zhi/internal/storage"
)

// openStore opens a second Store on dir, as a separate git-zhi process would.
func openStore(t *testing.T, dir string) *storage.Store {
	t.Helper()
	repo, err := git.PlainOpen(dir)
	if err != nil {
		t.Fatalf("open repo: %v", err)
	}
	st, err := storage.NewStore(repo)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return st
}

// chainLength counts commits from the ref's tip back to its root.
func chainLength(t *testing.T, dir, ref string) int {
	t.Helper()
	repo, err := git.PlainOpen(dir)
	if err != nil {
		t.Fatalf("open repo: %v", err)
	}
	r, err := repo.Reference(plumbing.ReferenceName(ref), true)
	if err != nil {
		t.Fatalf("reference %s: %v", ref, err)
	}
	n := 0
	for h := r.Hash(); ; n++ {
		c, err := object.GetCommit(repo.Storer, h)
		if err != nil {
			t.Fatalf("commit %s: %v", h, err)
		}
		if len(c.ParentHashes) == 0 {
			return n + 1
		}
		h = c.ParentHashes[0]
	}
}

const conflictRef = "refs/zhi/_/issues/0190a1b2-0000-7000-8000-000000000001"

func TestWriteEntity_RefusesWriteBasedOnStaleRead(t *testing.T) {
	dir := t.TempDir()
	if _, err := git.PlainInit(dir, false); err != nil {
		t.Fatalf("init: %v", err)
	}
	if err := openStore(t, dir).WriteEntity(conflictRef, "issue.md", []byte("state: pending\n"), "create"); err != nil {
		t.Fatalf("create: %v", err)
	}

	// Two workers read the same pending issue, both decide to start it, then write.
	a, b := openStore(t, dir), openStore(t, dir)
	for _, st := range []*storage.Store{a, b} {
		if _, err := st.ReadEntity(conflictRef, "issue.md"); err != nil {
			t.Fatalf("read: %v", err)
		}
	}
	if err := a.WriteEntity(conflictRef, "issue.md", []byte("state: in-progress\nactor: a\n"), "start a"); err != nil {
		t.Fatalf("first write: %v", err)
	}
	err := b.WriteEntity(conflictRef, "issue.md", []byte("state: in-progress\nactor: b\n"), "start b")
	if !errors.Is(err, storage.ErrConflict) {
		t.Fatalf("second write based on a stale read: want ErrConflict, got %v", err)
	}
	if got, _ := openStore(t, dir).ReadEntity(conflictRef, "issue.md"); string(got) != "state: in-progress\nactor: a\n" {
		t.Errorf("refused write changed the entity: %q", got)
	}

	// A Store keeps its own writes as its basis, so a second write by a goes through.
	if err := a.WriteEntity(conflictRef, "issue.md", []byte("state: done\n"), "done a"); err != nil {
		t.Errorf("a second write by the same Store: %v", err)
	}
	if n := chainLength(t, dir, conflictRef); n != 3 {
		t.Errorf("want 3 commits in a line (create, start a, done a), got %d", n)
	}
}

func TestWriteEntity_ConcurrentWritersLoseNothing(t *testing.T) {
	dir := t.TempDir()
	if _, err := git.PlainInit(dir, false); err != nil {
		t.Fatalf("init: %v", err)
	}
	if err := openStore(t, dir).WriteEntity(conflictRef, "issue.md", []byte("v0\n"), "create"); err != nil {
		t.Fatalf("create: %v", err)
	}

	const writers = 20
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan error, writers)
	for i := 0; i < writers; i++ {
		st := openStore(t, dir)
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			if _, err := st.ReadEntity(conflictRef, "issue.md"); err != nil {
				results <- err
				return
			}
			results <- st.WriteEntity(conflictRef, "issue.md", []byte(fmt.Sprintf("v%d\n", i+1)), "write")
		}(i)
	}
	close(start)
	wg.Wait()
	close(results)

	ok := 0
	for err := range results {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, storage.ErrConflict):
			t.Errorf("unexpected error: %v", err)
		}
	}
	if ok == 0 {
		t.Fatal("no writer succeeded")
	}
	// Every write that reported success is in the ref's history: none was overwritten.
	if n := chainLength(t, dir, conflictRef); n != ok+1 {
		t.Errorf("%d writes reported success but the ref holds %d commits after create: a write was lost", ok, n-1)
	}
}
