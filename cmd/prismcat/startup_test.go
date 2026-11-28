package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paopaoandlingyia/PrismCat/internal/config"
)

func TestResolveStartupPathsAndEnsureConfigFile(t *testing.T) {
	t.Run("default_layout_initializes_canonical_config", func(t *testing.T) {
		workDir := t.TempDir()
		paths, err := resolveStartupPaths(startupOptions{WorkDir: workDir})
		if err != nil {
			t.Fatalf("resolveStartupPaths error: %v", err)
		}
		wantDir := filepath.Join(workDir, "data")
		wantConfig := filepath.Join(wantDir, "config.yaml")
		if paths.DataDir != wantDir || paths.ConfigPath != wantConfig || !paths.AutoCreateConfig {
			t.Fatalf("unexpected paths: %+v", paths)
		}
		if err := ensureConfigFile(paths); err != nil {
			t.Fatalf("ensureConfigFile error: %v", err)
		}
		cfg, err := config.LoadWithOptions(paths.ConfigPath, config.LoadOptions{
			DataDir:         paths.DataDir,
			ExplicitDataDir: paths.ExplicitDataDir,
		})
		if err != nil {
			t.Fatalf("LoadWithOptions error: %v", err)
		}
		if cfg.Storage.RetentionDays != config.DefaultRetentionDaysForInit {
			t.Fatalf("RetentionDays = %d, want %d", cfg.Storage.RetentionDays, config.DefaultRetentionDaysForInit)
		}
		if len(cfg.Upstreams) != 0 {
			t.Fatalf("fresh default config should have no sample upstreams, got %d", len(cfg.Upstreams))
		}
	})

	t.Run("data_flag_overrides_env", func(t *testing.T) {
		workDir := t.TempDir()
		paths, err := resolveStartupPaths(startupOptions{
			WorkDir:    workDir,
			DataFlag:   "custom-flag",
			DataDirEnv: "custom-env",
		})
		if err != nil {
			t.Fatalf("resolveStartupPaths error: %v", err)
		}
		wantDir := filepath.Join(workDir, "custom-flag")
		if paths.DataDir != wantDir || !paths.ExplicitDataDir {
			t.Fatalf("paths = %+v, want DataDir=%q ExplicitDataDir=true", paths, wantDir)
		}
	})

	t.Run("explicit_missing_config_fails_fast", func(t *testing.T) {
		workDir := t.TempDir()
		paths, err := resolveStartupPaths(startupOptions{
			WorkDir:    workDir,
			ConfigFlag: filepath.Join(workDir, "typo.yaml"),
		})
		if err != nil {
			t.Fatalf("resolveStartupPaths error: %v", err)
		}
		if paths.AutoCreateConfig {
			t.Fatalf("custom -config should not auto-create")
		}
		err = ensureConfigFile(paths)
		if err == nil || !strings.Contains(err.Error(), "不存在") {
			t.Fatalf("ensureConfigFile error = %v, want missing file error", err)
		}
	})

	t.Run("legacy_default_config_flag_still_auto_creates", func(t *testing.T) {
		workDir := t.TempDir()
		paths, err := resolveStartupPaths(startupOptions{
			WorkDir:    workDir,
			ConfigFlag: filepath.Join("data", "config.yaml"),
		})
		if err != nil {
			t.Fatalf("resolveStartupPaths error: %v", err)
		}
		if !paths.AutoCreateConfig {
			t.Fatalf("legacy default -config data/config.yaml should allow auto-create")
		}
		if err := ensureConfigFile(paths); err != nil {
			t.Fatalf("ensureConfigFile error: %v", err)
		}
	})

	t.Run("legacy_root_config_migrates_to_data_dir", func(t *testing.T) {
		workDir := t.TempDir()
		legacyPath := filepath.Join(workDir, "config.yaml")
		if err := os.WriteFile(legacyPath, []byte("server:\n  port: 8899\n"), 0600); err != nil {
			t.Fatalf("write legacy config: %v", err)
		}
		paths, err := resolveStartupPaths(startupOptions{WorkDir: workDir})
		if err != nil {
			t.Fatalf("resolveStartupPaths error: %v", err)
		}
		if err := ensureConfigFile(paths); err != nil {
			t.Fatalf("ensureConfigFile error: %v", err)
		}
		if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
			t.Fatalf("legacy config was not moved away")
		}
		cfg, err := config.Load(paths.ConfigPath)
		if err != nil {
			t.Fatalf("Load migrated config error: %v", err)
		}
		if cfg.Server.Port != 8899 {
			t.Fatalf("migrated port = %d, want 8899", cfg.Server.Port)
		}
	})
}
