package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"github.com/Farzin312/waypost/internal/upgrade"
)

func runUpgrade(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("upgrade", flag.ContinueOnError)
	dir := fs.String("dir", ".", "repository root directory")
	to := fs.String("to", "", "new exact preset reference")
	target := fs.String("target", "", "optional new extends reference (e.g., builtin:app-ts@1.0.0, github:org/repo/preset.yaml@v1, or ../preset.yaml)")
	dryRun := fs.Bool("dry-run", true, "preview upgrade plan without modifying files")
	apply := fs.Bool("apply", false, "write updated .waypost.yaml and .waypost.lock, and refresh an existing Waypost block in AGENTS.md")
	offline := fs.Bool("offline", false, "restrict remote preset resolution to verified local cache")
	format := fs.String("format", "text", "output format: text or json")
	if err := parseCommandFlags(fs, args, stdout); err != nil {
		return err
	}
	_ = dryRun // --apply overrides default dry-run
	if *to != "" {
		if *target != "" && *target != *to {
			return errors.New("--to and --target differ")
		}
		*target = *to
	}

	absDir, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}

	plan, err := upgrade.Run(absDir, upgrade.Options{
		Target:  *target,
		Apply:   *apply,
		Offline: *offline,
	})
	if err != nil {
		return err
	}

	agentsStatus := ""
	if plan.Changed {
		// Any policy write is already published, so a pointer problem only warns.
		agentsStatus, err = refreshAgentsPointer(absDir, plan.Applied)
		if err != nil {
			if plan.Applied {
				agentsStatus = "not refreshed"
				plan.Warnings = append(plan.Warnings, fmt.Sprintf("AGENTS.md was not refreshed: %v. Fix it, then run waypost prepare --apply", err))
			} else {
				agentsStatus = "would not be refreshed"
				plan.Warnings = append(plan.Warnings, fmt.Sprintf("AGENTS.md would not be refreshed: %v. Fix it before running --apply", err))
			}
		}
	}

	if *format == "json" {
		return writeJSON(stdout, struct {
			*upgrade.Plan
			AgentsMD string `json:"agents_md,omitempty"`
		}{plan, agentsStatus})
	}

	modeLabel := "DRY-RUN"
	if plan.Applied {
		modeLabel = "APPLIED"
	}
	fmt.Fprintf(stdout, "Waypost Upgrade [%s] (changed=%v)\n", modeLabel, plan.Changed)
	fmt.Fprintf(stdout, "  extends:       %s -> %s\n", nonEmpty(plan.PreviousExtends, "(none)"), nonEmpty(plan.TargetExtends, "(none)"))
	fmt.Fprintf(stdout, "  policy_digest: %s -> %s\n", shortHash(plan.PreviousPolicyDigest), shortHash(plan.NewPolicyDigest))
	if plan.NewLockDigest != "" {
		fmt.Fprintf(stdout, "  lock_digest:   %s -> %s\n", shortHash(plan.PreviousLockDigest), shortHash(plan.NewLockDigest))
	}
	if agentsStatus != "" {
		fmt.Fprintf(stdout, "  AGENTS.md:     %s\n", agentsStatus)
	}
	printList(stdout, "  added_rules", plan.AddedRules)
	printList(stdout, "  removed_rules", plan.RemovedRules)
	printList(stdout, "  changed_rules", plan.ChangedRules)
	printList(stdout, "  added_checks", plan.AddedChecks)
	printList(stdout, "  removed_checks", plan.RemovedChecks)
	printList(stdout, "  changed_checks", plan.ChangedChecks)
	if len(plan.Warnings) > 0 {
		fmt.Fprintln(stdout, "  Warnings:")
		for _, wn := range plan.Warnings {
			fmt.Fprintf(stdout, "    ! %s\n", wn)
		}
	}
	if len(plan.PermissionChanges) > 0 {
		fmt.Fprintln(stdout, "  WARNING — permission/authorization changes:")
		for _, pc := range plan.PermissionChanges {
			fmt.Fprintf(stdout, "    ! %s\n", pc)
		}
	}
	if !plan.Applied && plan.Changed {
		fmt.Fprintln(stdout, "\nRe-run with --apply to update .waypost.yaml and .waypost.lock.")
	}
	return nil
}

func printList(w io.Writer, label string, items []string) {
	if len(items) == 0 {
		return
	}
	fmt.Fprintf(w, "%s:\n", label)
	for _, it := range items {
		fmt.Fprintf(w, "    - %s\n", it)
	}
}
