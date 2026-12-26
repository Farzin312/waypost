package repowrite

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/Farzin312/waypost/internal/repopath"
	"github.com/Farzin312/waypost/internal/repoview"
)

const journalName = "sync-transaction.json"
const maxJournalBytes = 34 << 20

// MaxMutations covers the files of a retired skill, its mirror, config and lock.
const MaxMutations = 128 + 3

type Mutation struct {
	Path        string
	Old         []byte
	New         []byte
	Mode        fs.FileMode
	Stage       string
	SkillMirror bool `json:",omitempty"`
}

type Transaction struct {
	repo, meta  string
	mutations   []Mutation
	publishFile func(string, string) error
	root        *os.Root
}

func transactionDir(repo string) (string, error) {
	if dir, err := repoview.GitDir(repo); err == nil {
		prefix, err := repoview.GitPrefix(repo)
		if err != nil {
			return "", err
		}
		meta := filepath.Join(dir, "waypost")
		if prefix != "" {
			meta = filepath.Join(meta, fmt.Sprintf("sync-%x", sha256.Sum256([]byte(prefix))))
		}
		return meta, nil
	}
	real, err := filepath.EvalSymlinks(repo)
	if err != nil {
		return "", err
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "waypost", "sync", fmt.Sprintf("%x", sha256.Sum256([]byte(real)))), nil
}

// AcquireFileLock takes an exclusive process lock. Close the returned file
// to release it. Keep the lock file in place so waiters share the same inode.
func AcquireFileLock(path string) (*os.File, error) {
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("lock %q must be a regular file", path)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	lock, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	current, statErr := os.Lstat(path)
	opened, openErr := lock.Stat()
	if statErr != nil || openErr != nil || !current.Mode().IsRegular() || !os.SameFile(current, opened) {
		_ = lock.Close()
		return nil, fmt.Errorf("lock %q changed while opening", path)
	}
	if err := lockFile(lock); err != nil {
		_ = lock.Close()
		return nil, err
	}
	return lock, nil
}

func Acquire(repo string) (*Transaction, func(), error) {
	none := func() {}
	meta, err := transactionDir(repo)
	if err != nil {
		return nil, none, err
	}
	if err = os.MkdirAll(meta, 0o700); err != nil {
		return nil, none, err
	}
	info, err := os.Lstat(meta)
	if err != nil || !info.IsDir() {
		return nil, none, errors.New("unsafe sync metadata directory")
	}
	lock, err := AcquireFileLock(filepath.Join(meta, "sync.lock"))
	if err != nil {
		return nil, none, err
	}
	root, err := os.OpenRoot(repo)
	if err != nil {
		_ = lock.Close()
		return nil, none, err
	}
	close := func() { _ = root.Close(); _ = lock.Close() }
	tx := &Transaction{repo: repo, meta: meta, publishFile: root.Rename, root: root}
	if err = tx.recover(); err != nil {
		close()
		return nil, none, err
	}
	return tx, close, nil
}

func Read(repo, rel string) ([]byte, error) {
	data, err := repopath.Read(repo, rel, repopath.MaxPolicyBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err == nil && data == nil {
		data = []byte{}
	}
	return data, err
}

func Same(a, b []byte) bool { return (a == nil) == (b == nil) && bytes.Equal(a, b) }

// Mirrors are created or removed, never retargeted. The journal can never
// redirect a policy write through a link, create a target outside the canonical
// skill directory or restore a link that leaves the repository.
func (m Mutation) valid() bool {
	if !repopath.Valid(m.Path) || strings.EqualFold(m.Path, ".waypost.local.yaml") {
		return false
	}
	if !m.SkillMirror {
		return true
	}
	if m.New == nil {
		dir := path.Dir(m.Path)
		return m.Old != nil && m.Stage == "" && LinkInside(m.Path, string(m.Old)) &&
			(dir == ".claude/skills" || dir == ".claude/agents" && path.Ext(m.Path) == ".md")
	}
	id := filepath.Base(m.Path)
	return m.Old == nil && m.Stage == "" && (m.Path == ".claude/skills/"+id && string(m.New) == "../../.agents/skills/"+id ||
		path.Ext(id) == ".md" && m.Path == ".claude/agents/"+id && string(m.New) == "../../.agents/agents/"+id)
}

func (t *Transaction) current(item Mutation) ([]byte, error) {
	if item.SkillMirror {
		if target, err := t.root.Readlink(item.Path); err == nil {
			if err := t.realParents(item.Path); err != nil {
				return nil, err
			}
			return []byte(filepath.ToSlash(target)), nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return Read(t.repo, item.Path)
}

func (t *Transaction) expect() error {
	for _, item := range t.mutations {
		live, err := t.current(item)
		if err != nil {
			return err
		}
		if !Same(live, item.Old) {
			return fmt.Errorf("%s changed during sync; rerun waypost sync", item.Path)
		}
	}
	return nil
}

func (t *Transaction) recover() error {
	file := filepath.Join(t.meta, journalName)
	raw, err := repopath.Read(t.meta, journalName, maxJournalBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var mutations []Mutation
	if err = json.Unmarshal(raw, &mutations); err != nil {
		return fmt.Errorf("read sync journal: %w", err)
	}
	if len(mutations) == 0 || len(mutations) > MaxMutations {
		return errors.New("invalid sync journal")
	}
	seen := make(map[string]bool)
	for _, item := range mutations {
		if !item.valid() || seen[item.Path] ||
			(item.Stage != "" && (!repopath.Valid(item.Stage) || filepath.Dir(item.Stage) != filepath.Dir(item.Path) ||
				!strings.HasPrefix(filepath.Base(item.Stage), ".waypost-stage-"))) {
			return fmt.Errorf("invalid sync recovery path %q", item.Path)
		}
		seen[item.Path] = true
		live, err := t.current(item)
		if err != nil {
			return err
		}
		if !Same(live, item.New) && !Same(live, item.Old) {
			return fmt.Errorf("cannot recover sync transaction: %s changed after the interrupted publish", item.Path)
		}
	}
	for i := len(mutations) - 1; i >= 0; i-- {
		item := mutations[i]
		live, err := t.current(item)
		if err != nil {
			return err
		}
		if Same(live, item.Old) {
			continue
		}
		if !Same(live, item.New) {
			return fmt.Errorf("cannot recover %s: file changed", item.Path)
		}
		if item.SkillMirror && item.Old != nil {
			err = t.root.Symlink(string(item.Old), item.Path)
			if err == nil {
				err = flushDir(filepath.Join(t.repo, filepath.Dir(item.Path)))
			}
		} else {
			err = t.install(item.Path, item.Old, item.Mode)
		}
		if err != nil {
			return err
		}
	}
	for _, item := range mutations {
		if item.Stage != "" {
			if err := t.root.Remove(item.Stage); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	if err := os.Remove(file); err != nil {
		return err
	}
	return flushDir(t.meta)
}

// Commit publishes an expected set of file replacements or removals as one transaction.
func (t *Transaction) Commit(mutations ...Mutation) error {
	t.mutations = mutations
	return t.commit()
}

// CheckReady reports an incomplete transaction without changing the repository.
func CheckReady(repo string) error {
	meta, err := transactionDir(repo)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(meta, journalName)); err == nil {
		return errors.New("an interrupted policy write needs recovery; run waypost sync --apply")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (t *Transaction) commit() error {
	if len(t.mutations) == 0 {
		return nil
	}
	if len(t.mutations) > MaxMutations {
		return errors.New("too many policy files in one transaction")
	}
	seen := make(map[string]bool)
	for _, item := range t.mutations {
		if !item.valid() || seen[item.Path] || len(item.New) > repopath.MaxPolicyBytes {
			return fmt.Errorf("invalid policy publication %q", item.Path)
		}
		seen[item.Path] = true
		// Recovery refuses a linked folder too, so one must stop the write before
		// the journal exists.
		if err := t.realParents(item.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if err := t.expect(); err != nil {
		return err
	}
	for i := range t.mutations {
		item := &t.mutations[i]
		item.Mode = 0o644
		if item.Old != nil {
			info, err := t.root.Lstat(item.Path)
			if err != nil {
				return err
			}
			item.Mode = info.Mode().Perm()
		}
		if item.New != nil && !item.SkillMirror {
			item.Stage = filepath.ToSlash(filepath.Join(filepath.Dir(item.Path), ".waypost-stage-"+rand.Text()))
		}
	}

	raw, err := json.Marshal(t.mutations)
	if err != nil {
		return err
	}
	if len(raw) > maxJournalBytes {
		return errors.New("transaction exceeds journal limit")
	}
	journal, err := stage(t.meta, raw, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(journal)
	key := filepath.Join(t.meta, journalName)
	if err := os.Rename(journal, key); err != nil {
		return err
	}
	if err := flushDir(t.meta); err != nil {
		return errors.Join(err, t.recover())
	}
	for _, item := range t.mutations {
		if item.Stage != "" {
			if err := t.root.MkdirAll(filepath.Dir(item.Stage), 0o755); err != nil {
				return errors.Join(err, t.recover())
			}
			if err := t.stage(item.Stage, item.New, item.Mode); err != nil {
				return errors.Join(err, t.recover())
			}
		}
	}
	if err := t.expect(); err != nil {
		return errors.Join(err, t.recover())
	}
	for _, item := range t.mutations {
		live, err := t.current(item)
		if err == nil && !Same(live, item.Old) {
			err = fmt.Errorf("%s changed before publication", item.Path)
		}
		if err == nil && item.SkillMirror && item.New != nil {
			if err = t.root.MkdirAll(filepath.Dir(item.Path), 0o755); err == nil {
				err = t.root.Symlink(string(item.New), item.Path)
			}
		} else if err == nil && item.New == nil {
			err = t.root.Remove(item.Path)
		} else if err == nil {
			err = t.publishFile(item.Stage, item.Path)
		}
		if err == nil {
			err = flushDir(filepath.Join(t.repo, filepath.Dir(item.Path)))
		}
		if err != nil {
			return errors.Join(err, t.recover())
		}
	}
	if err := os.Remove(key); err != nil {
		return errors.Join(err, t.recover())
	}
	return flushDir(t.meta)
}

func (t *Transaction) install(rel string, data []byte, mode fs.FileMode) error {
	if data == nil {
		if err := t.root.Remove(rel); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	} else {
		temp := filepath.ToSlash(filepath.Join(filepath.Dir(rel), ".waypost-stage-"+rand.Text()))
		if err := t.stage(temp, data, mode); err != nil {
			return err
		}
		defer t.root.Remove(temp)
		if err := t.root.Rename(temp, rel); err != nil {
			return err
		}
	}
	return flushDir(filepath.Join(t.repo, filepath.Dir(rel)))
}

func (t *Transaction) stage(rel string, data []byte, mode fs.FileMode) error {
	f, err := t.root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Chmod(mode), f.Sync(), f.Close()); err != nil {
		_ = t.root.Remove(rel)
		return err
	}
	return nil
}

func stage(dir string, data []byte, mode fs.FileMode) (string, error) {
	f, err := os.CreateTemp(dir, ".waypost-stage-*")
	if err != nil {
		return "", err
	}
	name := f.Name()
	if err := f.Chmod(mode); err != nil {
		f.Close()
		os.Remove(name)
		return "", err
	}
	_, writeErr := f.Write(data)
	err = errors.Join(writeErr, f.Sync(), f.Close())
	if err != nil {
		os.Remove(name)
		return "", err
	}
	return name, nil
}
