//go:build darwin

package main

import (
	"log"
	"os"
	"path/filepath"
	"strings"
)

// defaultBaseDir 在以 PrismCat.app 形式运行时返回 ~/Library/Application Support/PrismCat，
// 直接运行裸二进制时返回空字符串（使用当前工作目录）。
func defaultBaseDir() (string, bool, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", false, err
	}
	if !strings.Contains(exe, ".app/Contents/MacOS/") {
		return "", false, nil
	}

	base, err := os.UserConfigDir()
	if err != nil {
		return "", false, err
	}
	return filepath.Join(base, "PrismCat"), true, nil
}

// prepareAppLogging 在以 PrismCat.app 形式运行时，把日志写到 <dataDir>/prismcat.log
// （每次启动覆盖）：.app 没有终端，标准输出会被丢弃。
func prepareAppLogging(dataDir string, isAppBundle bool) error {
	if !isAppBundle {
		return nil
	}
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		return err
	}
	logFile, err := os.Create(filepath.Join(dataDir, "prismcat.log"))
	if err != nil {
		return err
	}
	log.SetOutput(logFile)
	log.Printf("数据目录: %s", dataDir)
	return nil
}
