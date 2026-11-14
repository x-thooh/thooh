package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestFeatures_AgentsFileDefaultsOnWhenAbsent(t *testing.T) {
	withTempDir(t, func(dir string) {
		t.Setenv("HOME", dir)
		writeFile(t, filepath.Join(dir, "thooh.yaml"), "model: m\n")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if !cfg.AgentsFileEnabled() {
			t.Fatal("expected agents_file to default on when omitted")
		}
	})
}

func TestFeatures_AgentsFileExplicitFalseDisables(t *testing.T) {
	withTempDir(t, func(dir string) {
		t.Setenv("HOME", dir)
		writeFile(t, filepath.Join(dir, "thooh.yaml"), "model: m\nfeatures:\n  agents_file: false\n")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if cfg.AgentsFileEnabled() {
			t.Fatal("expected agents_file disabled when set to false")
		}
	})
}

func TestFeatures_SkillsDefaultsOnExplicitFalseDisables(t *testing.T) {
	withTempDir(t, func(dir string) {
		t.Setenv("HOME", dir)
		writeFile(t, filepath.Join(dir, "thooh.yaml"), "model: m\n")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if !cfg.SkillsEnabled() {
			t.Fatal("expected skills to default on when omitted")
		}

		writeFile(t, filepath.Join(dir, "thooh.yaml"), "model: m\nfeatures:\n  skills: false\n")
		cfg, err = Load()
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if cfg.SkillsEnabled() {
			t.Fatal("expected skills disabled when set to false")
		}
	})
}

func TestOutput_VerboseDefaultsOffWhenAbsent(t *testing.T) {
	withTempDir(t, func(dir string) {
		t.Setenv("HOME", dir)
		writeFile(t, filepath.Join(dir, "thooh.yaml"), "model: m\n")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if cfg.VerboseEnabled() {
			t.Fatal("expected output.verbose to default off when omitted")
		}
	})
}

func TestOutput_VerboseExplicitTrueEnables(t *testing.T) {
	withTempDir(t, func(dir string) {
		t.Setenv("HOME", dir)
		writeFile(t, filepath.Join(dir, "thooh.yaml"), "model: m\noutput:\n  verbose: true\n")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if !cfg.VerboseEnabled() {
			t.Fatal("expected output.verbose: true to enable verbose output")
		}
	})
}

func TestOutput_VerboseExplicitFalseStaysOff(t *testing.T) {
	withTempDir(t, func(dir string) {
		t.Setenv("HOME", dir)
		writeFile(t, filepath.Join(dir, "thooh.yaml"), "model: m\noutput:\n  verbose: false\n")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if cfg.VerboseEnabled() {
			t.Fatal("expected output.verbose: false to stay off")
		}
	})
}

func TestFeatures_LegacyMemoryKeyIsIgnored(t *testing.T) {
	withTempDir(t, func(dir string) {
		t.Setenv("HOME", dir)
		writeFile(t, filepath.Join(dir, "thooh.yaml"), "model: m\nfeatures:\n  memory: true\n")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if cfg.Model != "m" {
			t.Fatalf("model = %q, want m", cfg.Model)
		}
	})
}

func TestFeatures_PromptCachingDefaultsOnExplicitFalseDisables(t *testing.T) {
	withTempDir(t, func(dir string) {
		t.Setenv("HOME", dir)
		writeFile(t, filepath.Join(dir, "thooh.yaml"), "model: m\n")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if !cfg.PromptCachingEnabled() {
			t.Fatal("expected prompt_caching to default on when omitted")
		}

		writeFile(t, filepath.Join(dir, "thooh.yaml"), "model: m\nfeatures:\n  prompt_caching: false\n")
		cfg, err = Load()
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if cfg.PromptCachingEnabled() {
			t.Fatal("expected prompt_caching disabled when set to false")
		}
	})
}

func TestToolApprovals_DefaultsEmpty(t *testing.T) {
	withTempDir(t, func(dir string) {
		t.Setenv("HOME", dir)
		writeFile(t, filepath.Join(dir, "thooh.yaml"), "model: m\n")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if len(cfg.ToolApprovals) != 0 {
			t.Fatalf("tool_approvals = %#v, want empty", cfg.ToolApprovals)
		}
	})
}

func TestToolApprovals_TrimsAndDeduplicates(t *testing.T) {
	withTempDir(t, func(dir string) {
		t.Setenv("HOME", dir)
		writeFile(t, filepath.Join(dir, "thooh.yaml"), "model: m\ntool_approvals:\n  - ' git '\n  - write_file\n  - git\n")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if len(cfg.ToolApprovals) != 2 || cfg.ToolApprovals[0] != "git" || cfg.ToolApprovals[1] != "write_file" {
			t.Fatalf("tool_approvals = %#v", cfg.ToolApprovals)
		}
	})
}

func TestToolApprovals_RejectsEmptyEntry(t *testing.T) {
	withTempDir(t, func(dir string) {
		t.Setenv("HOME", dir)
		writeFile(t, filepath.Join(dir, "thooh.yaml"), "model: m\ntool_approvals:\n  - '   '\n")
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "must not be empty") {
			t.Fatalf("error = %v, want empty-entry error", err)
		}
	})
}

func TestPermissions_RejectsRemovedConfigWithMigration(t *testing.T) {
	withTempDir(t, func(dir string) {
		t.Setenv("HOME", dir)
		writeFile(t, filepath.Join(dir, "thooh.yaml"), "model: m\npermissions:\n  mode: readonly\n")
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "use tool_approvals") {
			t.Fatalf("error = %v, want migration error", err)
		}
	})
}
