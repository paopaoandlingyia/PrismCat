package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/paopaoandlingyia/PrismCat/internal/config"
)

type startupOptions struct {
	DataFlag   string
	ConfigFlag string
	DataDirEnv string
	WorkDir    string
}

type startupPaths struct {
	DataDir          string
	ExplicitDataDir  bool
	ConfigPath       string
	AutoCreateConfig bool
	LegacyRootConfig string
}

func resolveStartupPaths(opts startupOptions) (startupPaths, error) {
	workDir := strings.TrimSpace(opts.WorkDir)
	if workDir == "" {
		var err error
		workDir, err = os.Getwd()
		if err != nil {
			return startupPaths{}, fmt.Errorf("获取当前目录失败: %w", err)
		}
	}
	absWorkDir, err := filepath.Abs(workDir)
	if err != nil {
		return startupPaths{}, fmt.Errorf("解析工作目录失败: %w", err)
	}

	defaultDataDir := filepath.Join(absWorkDir, "data")
	defaultConfigPath := filepath.Join(defaultDataDir, "config.yaml")

	resolvePath := func(raw string) (string, error) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return "", nil
		}
		if filepath.IsAbs(trimmed) {
			return filepath.Clean(trimmed), nil
		}
		return filepath.Abs(filepath.Join(absWorkDir, trimmed))
	}

	rawDataDir := strings.TrimSpace(opts.DataFlag)
	if rawDataDir == "" {
		rawDataDir = strings.TrimSpace(opts.DataDirEnv)
	}

	var dataDir string
	explicitDataDir := false
	if rawDataDir != "" {
		dataDir, err = resolvePath(rawDataDir)
		if err != nil {
			return startupPaths{}, fmt.Errorf("解析数据目录失败: %w", err)
		}
		explicitDataDir = true
	} else {
		dataDir = defaultDataDir
	}

	rawConfig := strings.TrimSpace(opts.ConfigFlag)
	if rawConfig != "" {
		configPath, err := resolvePath(rawConfig)
		if err != nil {
			return startupPaths{}, fmt.Errorf("解析配置文件路径失败: %w", err)
		}
		if !explicitDataDir {
			dataDir = filepath.Dir(configPath)
		}
		isDefaultConfig := filepath.Clean(configPath) == filepath.Clean(defaultConfigPath)
		legacyRoot := ""
		if isDefaultConfig {
			legacyRoot = filepath.Join(absWorkDir, "config.yaml")
		}
		return startupPaths{
			DataDir:          dataDir,
			ExplicitDataDir:  explicitDataDir,
			ConfigPath:       configPath,
			AutoCreateConfig: isDefaultConfig,
			LegacyRootConfig: legacyRoot,
		}, nil
	}

	legacyRoot := ""
	if !explicitDataDir {
		legacyRoot = filepath.Join(absWorkDir, "config.yaml")
	}
	return startupPaths{
		DataDir:          dataDir,
		ExplicitDataDir:  explicitDataDir,
		ConfigPath:       filepath.Join(dataDir, "config.yaml"),
		AutoCreateConfig: true,
		LegacyRootConfig: legacyRoot,
	}, nil
}

func ensureConfigFile(paths startupPaths) error {
	// Migrate legacy ./config.yaml -> ./data/config.yaml only when using default layout.
	if paths.LegacyRootConfig != "" {
		if _, err := os.Stat(paths.LegacyRootConfig); err == nil {
			if _, err := os.Stat(paths.ConfigPath); os.IsNotExist(err) {
				log.Printf("检测到旧版配置文件 %s，正在迁移到 %s...", paths.LegacyRootConfig, paths.ConfigPath)
				if err := os.MkdirAll(filepath.Dir(paths.ConfigPath), 0755); err == nil {
					if err := os.Rename(paths.LegacyRootConfig, paths.ConfigPath); err == nil {
						log.Printf("迁移成功: %s -> %s", paths.LegacyRootConfig, paths.ConfigPath)
						return nil
					} else {
						log.Printf("迁移失败: %v，将继续初始化默认配置", err)
					}
				}
			}
		}
	}

	if _, err := os.Stat(paths.ConfigPath); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("检查配置文件失败: %w", err)
	}

	if !paths.AutoCreateConfig {
		return fmt.Errorf("指定的配置文件不存在: %s", paths.ConfigPath)
	}

	log.Printf("未找到配置文件 %q，使用默认配置初始化...", paths.ConfigPath)
	if err := config.WriteDefaultConfig(paths.ConfigPath); err != nil {
		return err
	}
	return nil
}
