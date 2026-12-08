package session

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/fxricky/mywt/internal/git"
)

// Manager performs session operations against a fixed worktree root.
type Manager struct {
	Root string
}

// New returns a Manager for the given (already expanded) root.
func New(root string) *Manager {
	return &Manager{Root: root}
}

// CreateOptions controls Create.
type CreateOptions struct {
	Name string
}

// Create makes a new empty timestamped session and returns it.
func (m *Manager) Create(opts CreateOptions) (*Session, error) {
	name := strings.TrimSpace(opts.Name)
	if name != "" {
		// Named sessions use this string as the default git branch. Reject
		// illegal ref names here so we never store a name we would later have
		// to rewrite. Existing sessions are not revisited.
		if err := git.ValidateBranchName(name); err != nil {
			return nil, fmt.Errorf("invalid session name %q: %w. Use a name that `git check-ref-format --branch` accepts, or omit --name and pass --branch when adding a repository", name, err)
		}
	}

	if err := os.MkdirAll(m.Root, 0o755); err != nil {
		return nil, fmt.Errorf("create worktree root: %w", err)
	}

	id, err := m.uniqueID()
	if err != nil {
		return nil, err
	}
	s := &Session{
		ID:        id,
		Name:      name,
		CreatedAt: time.Now().UTC(),
		Root:      m.Root,
	}
	if err := s.save(); err != nil {
		return nil, err
	}
	return s, nil
}

// uniqueID returns a worktree-<YYYYMMDDHHmmss> id that does not collide with an
// existing session dir. If a collision occurs (same-second create) it appends
// -2, -3, ... to the timestamp.
func (m *Manager) uniqueID() (string, error) {
	base := IDPrefix + time.Now().Format("20060102150405")
	id := base
	for i := 2; ; i++ {
		if _, err := os.Stat(filepath.Join(m.Root, id)); err != nil {
			if os.IsNotExist(err) {
				return id, nil
			}
			return "", fmt.Errorf("stat session dir: %w", err)
		}
		id = fmt.Sprintf("%s-%d", base, i)
		if i > 999 {
			return "", fmt.Errorf("could not allocate unique session id")
		}
	}
}

// defaultBranchPrefix is the historical prefix for unnamed sessions.
const defaultBranchPrefix = "wt"

// AddOptions controls Add.
type AddOptions struct {
	// Subfolder overrides the project subfolder name (default: basename of repo).
	Subfolder string
	// Branch overrides the new branch name. When set, it wins over the session
	// name and BranchPrefix.
	Branch string
	// BranchPrefix is prepended to the session timestamp to form the branch
	// name for an unnamed session, or for a named session when the prefix is
	// explicit. Defaults to "wt".
	BranchPrefix string
	// BranchPrefixSet reports that the caller explicitly chose BranchPrefix
	// (for example, the CLI flag was present). An explicit prefix, including
	// the default "wt", selects <prefix>-<timestamp> even when the session
	// has a name.
	BranchPrefixSet bool
	// Base is the ref to start the new branch from. If empty, the repo's
	// default branch is auto-detected.
	Base string
}

// deriveBranchName chooses the branch to create. It does not talk to git;
// callers validate the result. Precedence:
//  1. An explicit branch name.
//  2. The session name, when the session is named and the caller did not
//     explicitly choose a prefix.
//  3. <prefix>-<timestamp> (prefix defaults to "wt"). This is the historical
//     name for unnamed sessions, and it is also used for a named session when
//     the prefix is explicit.
//
// A prefix is explicit when prefixSet is true, or when prefix is neither empty
// nor the default "wt" (so an API caller who passes BranchPrefix: "feat"
// still gets the prefixed timestamp).
func deriveBranchName(sessionID, sessionName, branch, branchPrefix string, prefixSet bool) string {
	if b := strings.TrimSpace(branch); b != "" {
		return b
	}
	prefix := strings.TrimSpace(branchPrefix)
	explicitPrefix := prefixSet || (prefix != "" && prefix != defaultBranchPrefix)
	if name := strings.TrimSpace(sessionName); name != "" && !explicitPrefix {
		return name
	}
	if prefix == "" {
		prefix = defaultBranchPrefix
	}
	ts := strings.TrimPrefix(sessionID, IDPrefix)
	return prefix + "-" + ts
}

// validateSubfolder checks that a subfolder name is non-empty and does not
// contain path separators. It is pure and does not touch git.
func validateSubfolder(name string) error {
	n := strings.TrimSpace(name)
	if n == "" || strings.ContainsAny(n, `/\`) {
		return fmt.Errorf("invalid subfolder name %q", n)
	}
	return nil
}

// Add creates a worktree of the repo enclosing cwd and registers it as a
// project in the given session. It must be run from inside a git repo.
func (m *Manager) Add(s *Session, opts AddOptions) (*Session, error) {
	repo, err := git.RepoRoot()
	if err != nil {
		return nil, err
	}

	subfolder := strings.TrimSpace(opts.Subfolder)
	if subfolder == "" {
		subfolder = filepath.Base(repo)
	}
	if err := validateSubfolder(subfolder); err != nil {
		return nil, err
	}
	if _, exists := s.FindProject(subfolder); exists {
		return nil, fmt.Errorf("project %q already exists in session %s (use --as to rename)", subfolder, s.ID)
	}

	branch := deriveBranchName(s.ID, s.Name, opts.Branch, opts.BranchPrefix, opts.BranchPrefixSet)
	if err := git.ValidateBranchName(branch); err != nil {
		return nil, fmt.Errorf("invalid branch name %q: %w. Pass --branch <name> to choose a branch that `git check-ref-format --branch` accepts", branch, err)
	}
	if err := git.RefuseExistingBranch(repo, branch); err != nil {
		return nil, err
	}

	base := strings.TrimSpace(opts.Base)
	if base == "" {
		base, err = git.DefaultBranch(repo)
		if err != nil {
			return nil, err
		}
	}

	dest := filepath.Join(s.Dir(), subfolder)
	if _, err := os.Stat(dest); err == nil {
		return nil, fmt.Errorf("destination already exists: %s", dest)
	}

	if err := git.WorktreeAdd(repo, branch, dest, base); err != nil {
		return nil, err
	}

	absDest, _ := filepath.Abs(dest)
	s.Projects = append(s.Projects, Project{
		Subfolder: subfolder,
		Repo:      repo,
		Branch:    branch,
		Path:      absDest,
	})
	if err := s.save(); err != nil {
		return nil, err
	}
	return s, nil
}

// List returns all sessions found under the root, sorted by id (chronological).
// Missing .session.json dirs are skipped.
func (m *Manager) List() ([]*Session, error) {
	entries, err := os.ReadDir(m.Root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read worktree root: %w", err)
	}
	var sessions []*Session
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if !strings.HasPrefix(e.Name(), IDPrefix) {
			continue
		}
		s, err := loadSession(filepath.Join(m.Root, e.Name()))
		if err != nil {
			continue // skip broken/empty session dirs
		}
		sessions = append(sessions, s)
	}
	sort.Slice(sessions, func(i, j int) bool { return sessions[i].ID < sessions[j].ID })
	return sessions, nil
}

// Resolve finds a single session matching idOrName. A match can be the full id
// (worktree-<ts>), the bare timestamp, or the session's name. It returns an
// error if no session or more than one session matches.
func (m *Manager) Resolve(idOrName string) (*Session, error) {
	sessions, err := m.List()
	if err != nil {
		return nil, err
	}
	var matches []*Session
	for _, s := range sessions {
		switch {
		case s.ID == idOrName:
			matches = append(matches, s)
		case s.ID == IDPrefix+idOrName: // bare timestamp given
			matches = append(matches, s)
		case s.Name != "" && s.Name == idOrName:
			matches = append(matches, s)
		}
	}
	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("no session matches %q", idOrName)
	case 1:
		return matches[0], nil
	default:
		var ids []string
		for _, s := range matches {
			ids = append(ids, s.ID)
		}
		return nil, fmt.Errorf("ambiguous session %q matches: %s", idOrName, strings.Join(ids, ", "))
	}
}

// FindByPath returns the session and project containing path. A project matches
// its worktree directory and any directory nested below it. If multiple
// metadata entries match, the most specific (longest) project path wins.
func (m *Manager) FindByPath(path string) (*Session, Project, bool, error) {
	absPath, err := canonicalPath(path)
	if err != nil {
		return nil, Project{}, false, fmt.Errorf("resolve current path: %w", err)
	}

	sessions, err := m.List()
	if err != nil {
		return nil, Project{}, false, err
	}
	var foundSession *Session
	var foundProject Project
	bestPathLen := -1
	for _, s := range sessions {
		for _, p := range s.Projects {
			projectPath, err := canonicalPath(p.Path)
			if err != nil {
				continue
			}
			rel, err := filepath.Rel(projectPath, absPath)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				continue
			}
			if len(projectPath) > bestPathLen {
				foundSession = s
				foundProject = p
				bestPathLen = len(projectPath)
			}
		}
	}
	if foundSession == nil {
		return nil, Project{}, false, nil
	}
	return foundSession, foundProject, true, nil
}

func canonicalPath(path string) (string, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(filepath.Clean(absPath))
}

// RemoveOptions controls Remove and RemoveProject.
type RemoveOptions struct {
	Force          bool
	DeleteBranches bool
}

// removeProjectWorktree removes one project's worktree from its source repo.
// A worktree folder that is already gone is pruned instead of failing.
// Branch deletion failures are reported as warnings.
func removeProjectWorktree(p Project, opts RemoveOptions) error {
	if err := git.WorktreeRemove(p.Repo, p.Path, opts.Force); err != nil {
		if _, statErr := os.Stat(p.Path); !os.IsNotExist(statErr) {
			return err
		}
		_ = git.WorktreePrune(p.Repo)
	}
	if opts.DeleteBranches {
		if err := git.DeleteBranch(p.Repo, p.Branch, true); err != nil {
			fmt.Fprintf(os.Stderr, "warning: %v\n", err)
		}
	}
	return nil
}

// Remove removes every project worktree from its source repo, then deletes the
// session directory. Branches are kept unless DeleteBranches is set.
func (m *Manager) Remove(s *Session, opts RemoveOptions) error {
	for _, p := range s.Projects {
		if err := removeProjectWorktree(p, opts); err != nil {
			return err
		}
	}
	if err := os.RemoveAll(s.Dir()); err != nil {
		return fmt.Errorf("remove session dir: %w", err)
	}
	return nil
}

// RemoveProject removes one project's worktree and drops it from the session
// metadata. The session and its other projects are kept, even if this was the
// last project. Branches are kept unless DeleteBranches is set.
func (m *Manager) RemoveProject(s *Session, subfolder string, opts RemoveOptions) (*Session, error) {
	idx := -1
	for i, p := range s.Projects {
		if p.Subfolder == subfolder {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, fmt.Errorf("session %s has no project %q", s.ID, subfolder)
	}
	if err := removeProjectWorktree(s.Projects[idx], opts); err != nil {
		return nil, err
	}
	s.Projects = append(s.Projects[:idx], s.Projects[idx+1:]...)
	if err := s.save(); err != nil {
		return nil, err
	}
	return s, nil
}

// PruneResult describes what a prune pass would do.
type PruneResult struct {
	PrunedRepos    []string // repos that had git worktree prune run
	BrokenSessions []string // session dirs removed (or to remove) for missing meta
}

// Prune runs `git worktree prune` on every referenced repo and removes session
// directories that lack .session.json. When dryRun is true nothing is deleted;
// the result describes what would happen.
func (m *Manager) Prune(dryRun bool) (*PruneResult, error) {
	res := &PruneResult{}

	// Collect unique repos across all sessions.
	seen := map[string]bool{}
	sessions, _ := m.List()
	for _, s := range sessions {
		for _, p := range s.Projects {
			if !seen[p.Repo] {
				seen[p.Repo] = true
				if !dryRun {
					_ = git.WorktreePrune(p.Repo)
				}
				res.PrunedRepos = append(res.PrunedRepos, p.Repo)
			}
		}
	}

	// Remove session dirs without .session.json.
	entries, err := os.ReadDir(m.Root)
	if err != nil {
		if os.IsNotExist(err) {
			return res, nil
		}
		return res, fmt.Errorf("read worktree root: %w", err)
	}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), IDPrefix) {
			continue
		}
		dir := filepath.Join(m.Root, e.Name())
		if _, err := os.Stat(filepath.Join(dir, MetaFile)); err != nil {
			if os.IsNotExist(err) {
				res.BrokenSessions = append(res.BrokenSessions, dir)
				if !dryRun {
					_ = os.RemoveAll(dir)
				}
			}
		}
	}
	return res, nil
}
