// ABOUTME: Git ref storage operations for chain entities (issues, milestones, config).
// ABOUTME: Wraps go-git to create blobs, trees, and commits on per-entity refs.
package storage

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/storer"
	gitstorage "github.com/go-git/go-git/v5/storage"
	"github.com/go-git/go-git/v5/storage/filesystem"
)

// ErrConflict means another process changed an entity after this Store read it,
// so a write built on what was read would have overwritten that change (#35).
// Nothing was written; the caller re-reads and decides again.
var ErrConflict = errors.New("changed by another process since it was read")

// Store provides read/write access to chain entity refs in a git repository.
type Store struct {
	repo        *git.Repository
	authorName  string
	authorEmail string

	// basis records, per ref, the tip this Store first read, or last wrote.
	// WriteEntity updates a ref only if it still points there, so a decision
	// made on what was read cannot overwrite a change made since (#35).
	mu    sync.Mutex
	basis map[plumbing.ReferenceName]plumbing.Hash
}

// noteBasis records h as refName's basis unless one is already held: the first
// read is what a command's decision rests on, and re-reading must not refresh it.
func (s *Store) noteBasis(refName plumbing.ReferenceName, h plumbing.Hash, overwrite bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.basis == nil {
		s.basis = map[plumbing.ReferenceName]plumbing.Hash{}
	}
	if _, held := s.basis[refName]; overwrite || !held {
		s.basis[refName] = h
	}
}

func (s *Store) basisFor(refName plumbing.ReferenceName) (plumbing.Hash, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h, ok := s.basis[refName]
	return h, ok
}

// reference looks a ref up. A loose ref file is truncated and rewritten in
// place while another process updates it, and a lookup in that window reports
// the ref missing even though its file is on disk. So a "not found" for a ref
// whose loose file exists is retried with backoff (about a second at most) until
// the writer finishes; a ref with no file is reported missing at once.
func (s *Store) reference(refName plumbing.ReferenceName) (*plumbing.Reference, error) {
	ref, err := s.repo.Storer.Reference(refName)
	for wait := time.Millisecond; errors.Is(err, plumbing.ErrReferenceNotFound) && wait <= 512*time.Millisecond && s.looseRefExists(refName); wait *= 2 {
		time.Sleep(wait)
		ref, err = s.repo.Storer.Reference(refName)
	}
	return ref, err
}

// looseRefExists reports whether refName has a loose ref file, which a ref
// mid-rewrite has and a ref that does not exist does not.
func (s *Store) looseRefExists(refName plumbing.ReferenceName) bool {
	fsStorage, ok := s.repo.Storer.(*filesystem.Storage)
	if !ok {
		return false
	}
	_, err := fsStorage.Filesystem().Stat(refName.String())
	return err == nil
}

func (s *Store) forgetBasis(refName plumbing.ReferenceName) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.basis, refName)
}

// NewStore creates a Store backed by the given git repository, reading author
// info from git config if available.
func NewStore(repo *git.Repository) (*Store, error) {
	name := "git-zhi"
	email := "git-zhi@local"

	cfg, err := repo.Config()
	if err == nil {
		if cfg.User.Name != "" {
			name = cfg.User.Name
		}
		if cfg.User.Email != "" {
			email = cfg.User.Email
		}
	}

	return &Store{
		repo:        repo,
		authorName:  name,
		authorEmail: email,
	}, nil
}

// WriteEntity creates a blob from content, wraps it in a tree with filename,
// creates a commit (with parent if the ref already exists), and updates the ref.
func (s *Store) WriteEntity(refPath, filename string, content []byte, message string) error {
	st := s.repo.Storer

	// Create blob object.
	blob := &plumbing.MemoryObject{}
	blob.SetType(plumbing.BlobObject)
	blob.SetSize(int64(len(content)))
	if _, err := blob.Write(content); err != nil {
		return fmt.Errorf("write blob content: %w", err)
	}
	blobHash, err := st.SetEncodedObject(blob)
	if err != nil {
		return fmt.Errorf("store blob: %w", err)
	}

	// Create tree object with one entry for the file.
	tree := &object.Tree{
		Entries: []object.TreeEntry{
			{
				Name: filename,
				Mode: filemode.Regular,
				Hash: blobHash,
			},
		},
	}
	treeObj := &plumbing.MemoryObject{}
	if err := tree.Encode(treeObj); err != nil {
		return fmt.Errorf("encode tree: %w", err)
	}
	treeHash, err := st.SetEncodedObject(treeObj)
	if err != nil {
		return fmt.Errorf("store tree: %w", err)
	}

	// Build commit, attaching the existing tip as parent if the ref exists.
	sig := object.Signature{
		Name:  s.authorName,
		Email: s.authorEmail,
		When:  time.Now(),
	}
	commit := &object.Commit{
		Author:    sig,
		Committer: sig,
		Message:   message,
		TreeHash:  treeHash,
	}

	refName := plumbing.ReferenceName(refPath)
	var old *plumbing.Reference
	seen, haveBasis := s.basisFor(refName)
	existingRef, err := s.reference(refName)
	switch {
	case err == nil:
		tip := existingRef.Hash()
		if haveBasis && seen != tip {
			return fmt.Errorf("write %s: %w", refPath, ErrConflict)
		}
		commit.ParentHashes = []plumbing.Hash{tip}
		old = plumbing.NewHashReference(refName, tip)
	case haveBasis:
		// It existed when this Store read it, so it was not ours to create.
		return fmt.Errorf("write %s: %w", refPath, ErrConflict)
	}

	commitObj := &plumbing.MemoryObject{}
	if err := commit.Encode(commitObj); err != nil {
		return fmt.Errorf("encode commit: %w", err)
	}
	commitHash, err := st.SetEncodedObject(commitObj)
	if err != nil {
		return fmt.Errorf("store commit: %w", err)
	}

	// Update the ref only if it still points at the parent: CheckAndSetReference
	// compares under a file lock, so a writer that got in first is not
	// overwritten. A ref that did not exist is created unconditionally.
	ref := plumbing.NewHashReference(refName, commitHash)
	if err := st.CheckAndSetReference(ref, old); err != nil {
		if errors.Is(err, gitstorage.ErrReferenceHasChanged) {
			return fmt.Errorf("write %s: %w", refPath, ErrConflict)
		}
		return fmt.Errorf("set reference %s: %w", refPath, err)
	}
	s.noteBasis(refName, commitHash, true)

	return nil
}

// ReadEntity resolves a ref to its latest commit, walks the tree, and returns
// the contents of the named file blob.
func (s *Store) ReadEntity(refPath, filename string) ([]byte, error) {
	st := s.repo.Storer

	refName := plumbing.ReferenceName(refPath)
	ref, err := s.reference(refName)
	if err != nil {
		return nil, fmt.Errorf("resolve ref %s: %w", refPath, err)
	}
	s.noteBasis(refName, ref.Hash(), false)

	commitObj, err := st.EncodedObject(plumbing.CommitObject, ref.Hash())
	if err != nil {
		return nil, fmt.Errorf("get commit %s: %w", ref.Hash(), err)
	}
	commit, err := object.DecodeCommit(st, commitObj)
	if err != nil {
		return nil, fmt.Errorf("decode commit: %w", err)
	}

	treeObj, err := st.EncodedObject(plumbing.TreeObject, commit.TreeHash)
	if err != nil {
		return nil, fmt.Errorf("get tree %s: %w", commit.TreeHash, err)
	}
	tree, err := object.DecodeTree(st, treeObj)
	if err != nil {
		return nil, fmt.Errorf("decode tree: %w", err)
	}

	var blobHash plumbing.Hash
	found := false
	for _, entry := range tree.Entries {
		if entry.Name == filename {
			blobHash = entry.Hash
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("file %q not found in tree at %s", filename, refPath)
	}

	blobObj, err := st.EncodedObject(plumbing.BlobObject, blobHash)
	if err != nil {
		return nil, fmt.Errorf("get blob %s: %w", blobHash, err)
	}
	reader, err := blobObj.Reader()
	if err != nil {
		return nil, fmt.Errorf("open blob reader: %w", err)
	}
	defer reader.Close()

	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("read blob: %w", err)
	}
	return data, nil
}

// ListRefs returns all ref names that start with the given prefix.
// Note: go-git's IterReferences walks ALL refs in the repo (branches, tags,
// remote tracking refs, chain refs). This is O(total refs) per call.
// Acceptable for v0.1 scale (tens to low hundreds of issues) but should be
// revisited if performance becomes a concern with large repos.
func (s *Store) ListRefs(prefix string) ([]string, error) {
	iter, err := s.repo.Storer.IterReferences()
	if err != nil {
		return nil, fmt.Errorf("iterate references: %w", err)
	}
	defer iter.Close()

	var refs []string
	err = iter.ForEach(func(ref *plumbing.Reference) error {
		name := ref.Name().String()
		if strings.HasPrefix(name, prefix) {
			refs = append(refs, name)
		}
		return nil
	})
	if err != nil && err != storer.ErrStop {
		return nil, fmt.Errorf("iterating references: %w", err)
	}
	return refs, nil
}

// DeleteRef removes a ref. Used for --untag.
func (s *Store) DeleteRef(refPath string) error {
	s.forgetBasis(plumbing.ReferenceName(refPath))
	return s.repo.Storer.RemoveReference(plumbing.ReferenceName(refPath))
}

// SetRefToHash points refPath at an existing commit SHA without creating a new
// commit. Used to copy a ref pointer (e.g. during worktree-local migration);
// the referenced objects must already exist in the object store.
func (s *Store) SetRefToHash(refPath, sha string) error {
	ref := plumbing.NewHashReference(plumbing.ReferenceName(refPath), plumbing.NewHash(sha))
	if err := s.repo.Storer.SetReference(ref); err != nil {
		return err
	}
	s.noteBasis(ref.Name(), ref.Hash(), true)
	return nil
}

// MigrateStrandedWorktreeRefs copies any worktree-local refs under refPrefix
// into the shared namespace when they are not already present, covering both
// loose refs (refs/<prefix>/...) and entries in the worktree's own packed-refs
// file. Older git-zhi versions, lacking commondir support, wrote chain refs to
// the linked worktree's own refs storage; newer versions read the shared
// common-dir namespace and would otherwise not see them.
//
// worktreeGitDir is the per-worktree git directory (git rev-parse --git-dir);
// commonGitDir is the shared common dir (git rev-parse --git-common-dir). When
// they are equal, this is the main worktree and there is nothing to migrate.
// Returns the number of refs migrated.
func (s *Store) MigrateStrandedWorktreeRefs(worktreeGitDir, commonGitDir, refPrefix string) (int, error) {
	if worktreeGitDir == "" || commonGitDir == "" {
		return 0, nil
	}
	wtAbs, err := filepath.Abs(worktreeGitDir)
	if err != nil {
		return 0, fmt.Errorf("resolve worktree git dir: %w", err)
	}
	commonAbs, err := filepath.Abs(commonGitDir)
	if err != nil {
		return 0, fmt.Errorf("resolve common git dir: %w", err)
	}
	if wtAbs == commonAbs {
		// Main worktree: refs already live in the shared namespace.
		return 0, nil
	}

	// Loose refs under <worktree-git-dir>/refs/zhi.
	srcDir := filepath.Join(wtAbs, filepath.FromSlash(refPrefix))
	looseCount, err := MigrateLooseRefs(srcDir, refPrefix, s.RefExists, s.SetRefToHash)
	if err != nil {
		return looseCount, err
	}

	// Packed refs that a gc/pack-refs run may have moved into the worktree's
	// own packed-refs file. Loose entries already migrated above take
	// precedence; RefExists now reports them as present, so packed duplicates
	// are skipped.
	packedRefsPath := filepath.Join(wtAbs, "packed-refs")
	packedCount, err := MigratePackedRefs(packedRefsPath, refPrefix, s.RefExists, s.SetRefToHash)
	if err != nil {
		return looseCount + packedCount, err
	}

	return looseCount + packedCount, nil
}

// RefExists reports whether the given ref path resolves to a valid reference.
func (s *Store) RefExists(refPath string) bool {
	_, err := s.reference(plumbing.ReferenceName(refPath))
	return err == nil
}

// RepoHEAD returns the current HEAD commit SHA of the working repository.
func (s *Store) RepoHEAD() (string, error) {
	ref, err := s.repo.Head()
	if err != nil {
		return "", fmt.Errorf("get HEAD: %w", err)
	}
	return ref.Hash().String(), nil
}

// DiffNameOnly returns the file paths changed between fromSHA (exclusive) and
// toSHA (inclusive), equivalent to `git diff --name-only fromSHA..toSHA`.
// Returns an empty slice when fromSHA == toSHA.
func (s *Store) DiffNameOnly(fromSHA, toSHA string) ([]string, error) {
	if fromSHA == toSHA {
		return []string{}, nil
	}

	fromHash := plumbing.NewHash(fromSHA)
	toHash := plumbing.NewHash(toSHA)

	fromCommitObj, err := s.repo.Storer.EncodedObject(plumbing.CommitObject, fromHash)
	if err != nil {
		return nil, fmt.Errorf("get from-commit %s: %w", fromSHA, err)
	}
	fromCommit, err := object.DecodeCommit(s.repo.Storer, fromCommitObj)
	if err != nil {
		return nil, fmt.Errorf("decode from-commit: %w", err)
	}

	toCommitObj, err := s.repo.Storer.EncodedObject(plumbing.CommitObject, toHash)
	if err != nil {
		return nil, fmt.Errorf("get to-commit %s: %w", toSHA, err)
	}
	toCommit, err := object.DecodeCommit(s.repo.Storer, toCommitObj)
	if err != nil {
		return nil, fmt.Errorf("decode to-commit: %w", err)
	}

	fromTree, err := fromCommit.Tree()
	if err != nil {
		return nil, fmt.Errorf("get from-tree: %w", err)
	}

	toTree, err := toCommit.Tree()
	if err != nil {
		return nil, fmt.Errorf("get to-tree: %w", err)
	}

	changes, err := fromTree.Diff(toTree)
	if err != nil {
		return nil, fmt.Errorf("diff trees: %w", err)
	}

	seen := make(map[string]struct{})
	var paths []string
	for _, change := range changes {
		// Use the To path when available (file added or modified); fall back
		// to From path for deleted files.
		name := change.To.Name
		if name == "" {
			name = change.From.Name
		}
		if name == "" {
			continue
		}
		if _, exists := seen[name]; !exists {
			seen[name] = struct{}{}
			paths = append(paths, name)
		}
	}
	return paths, nil
}

// AuthorInfo returns the git author name and email configured for this Store.
// These values come from the repository's git config at store creation time.
func (s *Store) AuthorInfo() (name, email string) {
	return s.authorName, s.authorEmail
}

// CountCommits counts the number of commits between startSHA (exclusive) and
// endSHA (inclusive) by walking the commit log backward from endSHA.
// Returns 0 if startSHA == endSHA.
func (s *Store) CountCommits(startSHA, endSHA string) (int, error) {
	if startSHA == endSHA {
		return 0, nil
	}

	endHash := plumbing.NewHash(endSHA)
	startHash := plumbing.NewHash(startSHA)

	iter, err := s.repo.Log(&git.LogOptions{From: endHash})
	if err != nil {
		return 0, fmt.Errorf("get commit log from %s: %w", endSHA, err)
	}
	defer iter.Close()

	count := 0
	found := false
	err = iter.ForEach(func(c *object.Commit) error {
		if c.Hash == startHash {
			found = true
			return storer.ErrStop
		}
		count++
		return nil
	})
	if err != nil && err != storer.ErrStop {
		return 0, fmt.Errorf("walk commit log: %w", err)
	}
	if !found {
		return 0, fmt.Errorf("start SHA %s not found in ancestry of %s", startSHA, endSHA)
	}
	return count, nil
}
