package verify

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Farzin312/waypost/internal/changeplan"
	"github.com/Farzin312/waypost/internal/shellcmd"
	"github.com/Farzin312/waypost/internal/uiprovision"
)

const (
	// maxCapturedOutputBytes bounds per-check captured stdout/stderr in memory (64 KiB)
	// so noisy builds cannot exhaust RAM while still retaining both head and tail context.
	maxCapturedOutputBytes = 64 * 1024
	maxExcerptBytes        = 1200
)

// ValidateWorkdir reports whether a check's workdir is a real repository directory.
func ValidateWorkdir(repo, rel string) error {
	if rel == "" || rel == "." {
		return nil
	}
	root, err := os.OpenRoot(repo)
	if err != nil {
		return err
	}
	defer root.Close()
	for name := filepath.FromSlash(rel); name != "."; name = filepath.Dir(name) {
		info, err := root.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("workdir %q does not exist", rel)
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("workdir %q must be a repository directory", rel)
		}
	}
	return nil
}

func checkResult(sc changeplan.Check, lane string) CheckResult {
	return CheckResult{ID: sc.Check.ID, Command: sc.Check.Command, Workdir: sc.Check.Workdir,
		Required: sc.Check.IsRequired(), FromBaseFloor: sc.Source == "base" || sc.BaseRequired, Lane: lane,
		DefinitionSource: sc.Source, SelectionReason: sc.Reason, Reason: sc.Reason}
}

func executeCheckContext(parent context.Context, repoDir string, sc changeplan.Check, lane string, input handoff) CheckResult {
	chk := sc.Check
	req := chk.IsRequired()
	cr := checkResult(sc, lane)
	if !sc.Selected {
		cr.Status = StatusSkip
		return cr
	}

	uiPath := ""
	if chk.RequiresBin == uiprovision.Binary {
		uiPath = input.uiPath
	}
	if chk.RequiresBin != "" && uiPath == "" {
		if _, err := shellcmd.LookPath(filepath.Join(repoDir, chk.Workdir), chk.RequiresBin); err != nil || chk.RequiresBin == uiprovision.Binary && input.uiError != nil {
			cr.ExitCode = 127
			cr.Reason = fmt.Sprintf("required executable %q not found in PATH", chk.RequiresBin)
			if chk.RequiresBin == uiprovision.Binary && input.uiError != nil {
				cr.Reason = input.uiError.Error()
			}
			if req {
				cr.Status = StatusFail
			} else {
				cr.Status = StatusWarn
			}
			return cr
		}
	}

	timeout := time.Duration(chk.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	cmd := shellcmd.CommandContext(ctx, chk.Command)
	workDir := repoDir
	if chk.Workdir != "" {
		workDir = filepath.Join(repoDir, chk.Workdir)
	}
	cmd.Dir = workDir
	cmd.Env = slices.DeleteFunc(input.env(), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return strings.EqualFold(key, "WAYPOST_REPORT_PATH")
	})
	if uiPath != "" {
		cmd.Env = uiprovision.PrependPath(cmd.Env, uiPath)
	}
	var reportRoot *os.Root
	var reportName string
	if chk.Report != "" {
		reportDir, err := os.MkdirTemp("", "waypost-report-")
		if err == nil {
			defer os.RemoveAll(reportDir)
			reportRoot, err = os.OpenRoot(reportDir)
		}
		if err != nil {
			cr.ReportError = "cannot create a private report directory"
			cr.Status = requiredStatus(req)
			cr.Reason = cr.ReportError
			return cr
		}
		defer reportRoot.Close()
		reportName = filepath.Base(chk.Report)
		cmd.Env = append(cmd.Env, "WAYPOST_REPORT_PATH="+filepath.Join(reportDir, reportName))
	}

	buf := newCappedBuffer(maxCapturedOutputBytes)
	cmd.Stdout = buf
	cmd.Stderr = buf

	start := time.Now()
	err := shellcmd.Run(cmd)
	cr.DurationMS = time.Since(start).Milliseconds()
	cr.OutputExcerpt = RedactAndTrim(buf.String(), maxExcerptBytes)
	if reportRoot != nil {
		cr.Report, cr.ReportError = readCheckReport(reportRoot, reportName)
	}

	if ctx.Err() == nil && (err == nil || errors.Is(err, exec.ErrWaitDelay)) {
		if errors.Is(err, exec.ErrWaitDelay) {
			cr.Reason += "; closed leaked child stdio"
		}
		cr.Status = StatusPass
		cr.ExitCode = 0
		switch {
		case cr.ReportError != "":
			cr.Status = requiredStatus(req)
			cr.Reason = cr.ReportError
		case cr.Report != nil && cr.Report.Counts.Error > 0:
			cr.Status = requiredStatus(req)
			cr.Reason = fmt.Sprintf("report contains %d error finding(s)", cr.Report.Counts.Error)
		case cr.Report != nil && cr.Report.Counts.Warning > 0:
			cr.Status = StatusWarn
			cr.Reason = fmt.Sprintf("report contains %d warning finding(s)", cr.Report.Counts.Warning)
		}
		return cr
	}

	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		cr.ExitCode = 124
		cr.Reason = fmt.Sprintf("timed out after %s", timeout)
	} else if ctx.Err() != nil {
		cr.ExitCode = 130
		cr.Reason = ctx.Err().Error()
	} else if exitErr, ok := err.(*exec.ExitError); ok {
		cr.ExitCode = exitErr.ExitCode()
	} else {
		cr.ExitCode = 1
		cr.Reason = err.Error()
	}

	cr.Status = requiredStatus(req)
	return cr
}
