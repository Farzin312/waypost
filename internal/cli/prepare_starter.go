package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/repoview"
)

// The two versions that a generated workflow pins.
var (
	starterCLIPin = regexp.MustCompile(`(?m)(github\.com/Farzin312/waypost/cmd/waypost@v)([^\s"']+)$`)
	starterUIPin  = regexp.MustCompile(`(?m)(--version\)" = ")([^"\n]*)(")$`)
	semverPin     = regexp.MustCompile(`^(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)$`)
)

// sameStarter compares complete workflows apart from the versions they pin. The
// pins come from the old file itself, so no release has to be listed here. Keep
// a working pin until the setup itself changes.
func sameStarter(old, current []byte) bool {
	if bytes.Equal(old, current) {
		return true
	}
	for _, pin := range []*regexp.Regexp{starterCLIPin, starterUIPin} {
		was, now := pin.FindAllSubmatchIndex(old, -1), pin.FindAllSubmatchIndex(current, -1)
		if len(was) != len(now) || len(was) > 1 {
			return false
		}
		if len(was) == 0 {
			continue
		}
		version := old[was[0][4]:was[0][5]]
		if !semverPin.Match(version) {
			return false
		}
		current = slices.Concat(current[:now[0][4]], version, current[now[0][5]:])
	}
	return bytes.Equal(old, current)
}

// Compare whole rendered files. A new manifest can change every installation
// step, even when the user has never edited their original workflow.
func matchesStarter(old []byte, view *repoview.View, checks, without []config.Check) bool {
	matches := func(v *repoview.View) bool {
		return sameStarter(old, starterWorkflow(v, without)) || sameStarter(old, starterWorkflow(v, checks)) ||
			sameStarter(old, legacyStarterWorkflow(v, without)) || sameStarter(old, legacyStarterWorkflow(v, checks))
	}
	if matches(view) {
		return true
	}
	if view.GitDir != "" {
		store := repoview.NewStore(view.Repo)
		defer store.Close()
		refs := []string{"HEAD"}
		if last, err := gitdiff.Git(view.Repo, "rev-list", "-1", "HEAD", "--", starterWorkflowPath); err == nil {
			if sha := strings.TrimSpace(string(last)); gitdiff.ValidSHA(sha) && sha != view.SHA {
				refs = append(refs, sha)
			}
		}
		for _, ref := range refs {
			head, err := store.Commit(ref)
			if err != nil {
				continue
			}
			head.GitDir = view.GitDir
			if matches(head) {
				return true
			}
		}
	}
	empty := &repoview.View{Repo: view.Repo, GitDir: view.GitDir}
	return sameStarter(old, starterWorkflow(empty, without)) || sameStarter(old, starterWorkflow(empty, checks))
}

// Project instructions belong to the chosen workspace. Do not turn a home
// directory into a global instruction file or fork an existing parent policy.
func checkPreparationRoot(dir string) error {
	root, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	if root == filepath.Dir(root) {
		return errors.New("prepare in a project directory, not a filesystem root")
	}
	if home, err := os.UserHomeDir(); err == nil {
		homeInfo, e1 := os.Stat(home)
		rootInfo, e2 := os.Stat(root)
		if e1 == nil && e2 == nil && os.SameFile(homeInfo, rootInfo) {
			return errors.New("choose a project directory under your home before preparing")
		}
	}
	for current := root; ; current = filepath.Dir(current) {
		if _, err := os.Lstat(filepath.Join(current, config.ConfigFileName)); err == nil {
			if current != root {
				return fmt.Errorf("parent project already uses Waypost. Run prepare --dir %q", current)
			}
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if _, err := os.Lstat(filepath.Join(current, ".git")); err == nil || current == filepath.Dir(current) {
			break
		}
	}
	return nil
}
