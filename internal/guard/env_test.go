package guard

import (
	"slices"
	"strings"
	"testing"

	"github.com/Farzin312/waypost/internal/config"
	"github.com/Farzin312/waypost/internal/gitdiff"
	"github.com/Farzin312/waypost/internal/repoview"
)

func TestTrackedEnvFiles(t *testing.T) {
	want := []string{".env", "app/.env.development", "app/.env.local", "app/.env.prod", "app/.env.production", "app/.env.staging"}
	files := map[string]string{
		"untracked/.env": "KEY=local\n", "app/.env.test": "", "app/.env.sample": "", "app/.env.template": "",
		"app/.env.production.example": "", "app/.envrc": "", "app/settings.env": "",
	}
	alsoTracked := []string{"app/.env.test", "app/.env.sample", "app/.env.template", "app/.env.production.example", "app/.envrc", "app/settings.env"}
	for _, rel := range want {
		files[rel] = "KEY=placeholder\n"
	}
	dir := fixture(t, files).Repo
	if _, err := gitdiff.Git(dir, "init"); err != nil {
		t.Fatal(err)
	}
	args := append([]string{"add", "--"}, want...)
	if _, err := gitdiff.Git(dir, append(args, alsoTracked...)...); err != nil {
		t.Fatal(err)
	}
	view, err := repoview.Working(dir)
	if err != nil {
		t.Fatal(err)
	}
	report := Analyze(view, &config.GuardPolicyConfig{Mode: "enforce"}, nil)
	var got []string
	for _, f := range report.Findings {
		if f.Code == TrackedEnvFile {
			got = append(got, f.Path)
		}
	}
	if !slices.Equal(got, want) || report.Blocking != len(want) {
		t.Fatalf("tracked env findings: %+v", report)
	}
	ratchet := Analyze(view, &config.GuardPolicyConfig{Mode: "ratchet"}, nil)
	raw, err := report.CurrentBaseline().Encode()
	if err != nil {
		t.Fatal(err)
	}
	baseline, err := ParseBaseline(raw)
	if err != nil {
		t.Fatal(err)
	}
	ratchet.ApplyBaseline(baseline)
	if ratchet.Blocking != 0 || ratchet.Grandfathered != len(want) {
		t.Fatalf("ratcheted env findings: %+v", ratchet)
	}
	for _, policy := range []*config.GuardPolicyConfig{
		nil, {EnvHygiene: config.BoolPtr(false)}, {Security: &config.SecurityGuardConfig{Enabled: config.BoolPtr(false)}},
	} {
		if report := Analyze(view, policy, nil); len(report.Findings) != 0 {
			t.Fatalf("disabled env hygiene: %+v", report)
		}
	}
}

func TestEnvTemplateDrift(t *testing.T) {
	v := fixture(t, map[string]string{
		"app/.env.example":            "# IGNORED=1\n \t # ALSO_IGNORED=1\nCOMMON=dev-value\nONLY_DEV=\n",
		"app/.env.staging.example":    "\uFEFF export COMMON = staging-value\r\n# ONLY_DEV=disabled\r\n",
		"app/.env.production.example": "COMMON=prod-value\nONLY_DEV=x\nONLY_PROD=prod-value\n",
		"other/.env.example":          "UNRELATED=ignore\n",
		".env.production":             "REAL_ONLY=ignore\n",
	})
	policy := &config.GuardPolicyConfig{Mode: "enforce", EnvHygiene: config.BoolPtr(true),
		Security: &config.SecurityGuardConfig{Enabled: config.BoolPtr(false)}}
	report := Analyze(v, policy, nil)
	if report.Blocking != 0 || len(report.Findings) != 3 || !slices.Equal(report.Findings, Analyze(v, policy, nil).Findings) {
		t.Fatalf("expected three deterministic advisories: %+v", report)
	}
	want := map[string][]string{
		"app/.env.example": {"ONLY_PROD"}, "app/.env.staging.example": {"ONLY_DEV", "ONLY_PROD"},
	}
	for _, f := range report.Findings {
		_, key, _ := strings.Cut(f.Message, "missing ")
		key, _, _ = strings.Cut(key, " ")
		i := slices.Index(want[f.Path], key)
		if f.Code != EnvTemplateDrift || !f.Advisory || i == -1 {
			t.Fatalf("unexpected advisory: %+v", f)
		}
		want[f.Path] = slices.Delete(want[f.Path], i, i+1)
	}
	policy.Mode = "ratchet"
	ratchet := Analyze(v, policy, nil)
	ratchet.ApplyBaseline(report.CurrentBaseline())
	if ratchet.Blocking != 0 || ratchet.Grandfathered != 3 {
		t.Fatalf("ratcheted drift: %+v", ratchet)
	}
}
