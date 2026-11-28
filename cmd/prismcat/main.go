package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/paopaoandlingyia/PrismCat/internal/config"
	"github.com/paopaoandlingyia/PrismCat/internal/server"
	"github.com/paopaoandlingyia/PrismCat/internal/storage"
)

func main() {
	dataDirFlag := flag.String("data", "", "实例数据目录（默认 ./data，包含 config.yaml、prismcat.db 和 blobs/）")
	configPathFlag := flag.String("config", "", "配置文件路径（可选，默认读取数据目录下的 config.yaml）")
	showConsole := flag.Bool("console", false, "是否显示控制台窗口")
	flag.Parse()

	baseDir, isAppBundle, err := defaultBaseDir()
	if err != nil {
		log.Fatalf("解析应用目录失败: %v", err)
	}
	if isAppBundle {
		if err := os.MkdirAll(baseDir, 0755); err != nil {
			log.Fatalf("创建应用目录失败: %v", err)
		}
		if err := os.Chdir(baseDir); err != nil {
			log.Fatalf("切换工作目录失败: %v", err)
		}
	}

	paths, err := resolveStartupPaths(startupOptions{
		DataFlag:   *dataDirFlag,
		ConfigFlag: *configPathFlag,
		DataDirEnv: os.Getenv("PRISMCAT_DATA_DIR"),
		WorkDir:    baseDir,
	})
	if err != nil {
		log.Fatalf("解析启动路径失败: %v", err)
	}
	if err := prepareAppLogging(paths.DataDir, isAppBundle); err != nil {
		log.Fatalf("初始化应用日志失败: %v", err)
	}
	if err := ensureConfigFile(paths); err != nil {
		log.Fatalf("准备配置文件失败: %v", err)
	}

	// 加载配置
	cfg, err := config.LoadWithOptions(paths.ConfigPath, config.LoadOptions{
		DataDir:         paths.DataDir,
		ExplicitDataDir: paths.ExplicitDataDir,
	})
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}
	log.Printf("PrismCat %s 启动中...", config.Version)
	log.Printf("数据目录: %s | 配置文件: %s", cfg.DataDir(), cfg.ConfigPath())
	if locked := cfg.EnvLockedFields(); len(locked) > 0 {
		keys := make([]string, 0, len(locked))
		for k := range locked {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, k+"="+locked[k])
		}
		log.Printf("环境变量覆盖生效（不会写回 config.yaml）: %s", strings.Join(parts, ", "))
	}
	if warning := cfg.StoragePathMismatchWarning(); warning != "" {
		log.Printf("警告: %s", warning)
	}
	log.Printf("配置已加载: DetachBodyOverBytes=%d, BodyPreviewBytes=%d",
		cfg.Logging.DetachBodyOverBytes, cfg.Logging.BodyPreviewBytes)

	// 初始化存储
	sqliteRepo, err := storage.NewSQLiteRepository(cfg.Storage.Database)
	if err != nil {
		log.Fatalf("初始化存储失败: %v", err)
	}

	// Blob store for detached bodies.
	var blobStore storage.BlobStore
	switch cfg.Storage.BlobStore {
	case "", "fs":
		bs, err := storage.NewFileBlobStore(cfg.Storage.BlobDir)
		if err != nil {
			log.Fatalf("初始化 blob 存储失败: %v", err)
		}
		blobStore = bs
	default:
		log.Fatalf("不支持的 blob_store: %s", cfg.Storage.BlobStore)
	}

	asyncRepo := storage.NewAsyncRepository(sqliteRepo, cfg, cfg.Storage.AsyncBuffer, blobStore)

	// Best-effort log retention cleanup.
	stopRetention := make(chan struct{})
	retentionDone := make(chan struct{})
	go func() {
		defer close(retentionDone)
		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()

		var lastRetention time.Time
		var lastBlobGC time.Time
		var lastSizeCheck time.Time
		for {
			storageCfg := cfg.StorageSnapshot()
			var totalDeleted int64

			// 1. Time-based retention.
			if storageCfg.RetentionDays > 0 && (lastRetention.IsZero() || time.Since(lastRetention) >= 6*time.Hour) {
				before := time.Now().Add(-time.Duration(storageCfg.RetentionDays) * 24 * time.Hour)
				n, err := asyncRepo.DeleteLogsBefore(before)
				if err != nil {
					log.Printf("log retention cleanup failed: %v", err)
				} else if n > 0 {
					log.Printf("deleted %d logs older than %d days", n, storageCfg.RetentionDays)
				}
				totalDeleted += n
				ignoredDeleted, ignoredErr := asyncRepo.DeleteIgnoredPathsBefore(before)
				if ignoredErr != nil {
					log.Printf("ignored path retention cleanup failed: %v", ignoredErr)
				} else if ignoredDeleted > 0 {
					log.Printf("deleted %d ignored paths older than %d days", ignoredDeleted, storageCfg.RetentionDays)
				}
				totalDeleted += ignoredDeleted
				lastRetention = time.Now()
			}

			// 2. Size-based cleanup. Reclaim orphaned blobs/free DB pages first;
			// delete logs only if the storage limit is still exceeded.
			if storageCfg.MaxStorageBytes > 0 && (lastSizeCheck.IsZero() || time.Since(lastSizeCheck) >= 6*time.Hour) {
				var fsStore *storage.FileBlobStore
				if s, ok := blobStore.(*storage.FileBlobStore); ok {
					fsStore = s
				}
				result, err := cleanupStorageLimit(context.Background(), storageCfg, asyncRepo, sqliteRepo, fsStore, nil, log.Printf)
				if err != nil {
					log.Printf("size-based cleanup failed: %v", err)
				}
				totalDeleted += result.DeletedLogs
				if result.RanBlobGC {
					lastBlobGC = time.Now()
				}
				lastSizeCheck = time.Now()
			}

			// 3. Blob GC (independent of retention setting).
			if fsStore, ok := blobStore.(*storage.FileBlobStore); ok {
				if lastBlobGC.IsZero() || time.Since(lastBlobGC) >= 24*time.Hour {
					if refs, err := sqliteRepo.ListBlobRefs(); err != nil {
						log.Printf("blob GC list refs failed: %v", err)
					} else if n, err := fsStore.GarbageCollect(context.Background(), refs, time.Hour); errors.Is(err, storage.ErrRefSetEmpty) {
						log.Printf("blob GC skipped: %v — check that storage.database points at the database these blobs belong to (blob dir: %s)", err, cfg.Storage.BlobDir)
					} else if err != nil {
						log.Printf("blob GC failed: %v", err)
					} else if n > 0 {
						log.Printf("deleted %d unreferenced blobs", n)
					}
					lastBlobGC = time.Now()
				}
			}

			// 4. WAL checkpoint after significant deletions.
			if totalDeleted >= 500 {
				if err := asyncRepo.WALCheckpoint(); err != nil {
					log.Printf("WAL checkpoint failed: %v", err)
				}
			}

			select {
			case <-ticker.C:
			case <-stopRetention:
				return
			}
		}
	}()

	// 停止后台清理并把异步队列里的日志写完。macOS 菜单栏模式下进程在托盘
	// 退出回调里就结束了，不会回到这里执行 defer，所以同时交给 platformRun。
	shutdown := sync.OnceFunc(func() {
		close(stopRetention)
		<-retentionDone
		if err := asyncRepo.Close(); err != nil {
			log.Printf("关闭存储失败: %v", err)
		}
	})
	defer shutdown()

	// 启动服务器
	srv := server.New(cfg, asyncRepo, blobStore)

	// 平台相关的运行逻辑（Windows: 系统托盘, macOS: 菜单栏, 其他: 直接运行）
	if err := platformRun(srv, cfg, *showConsole, shutdown); err != nil {
		log.Fatalf("运行失败: %v", err)
	}
}
