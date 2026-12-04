package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"vigil/internal/api"
	"vigil/internal/auth"
	"vigil/internal/config"
	"vigil/internal/cycle"
	"vigil/internal/docker"
	"vigil/internal/mcp"
	"vigil/internal/notification"
	"vigil/internal/registry"
	"vigil/internal/scanner"
	"vigil/internal/store"
	"vigil/internal/updater"
)

func main() {
	cfg := config.Load()

	// MCP stdio 模式：`vigil mcp` 面向本机 AI 助手（Claude/CodeBuddy 等），
	// 提供只读 + 标记类工具。与 Web 服务共用同一 SQLite 库（WAL 支持多进程），
	// stdout 只承载协议帧，日志走 stderr。
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		st, err := store.Open(cfg.DBPath)
		if err != nil {
			log.Fatalf("open store: %v", err)
		}
		if err := mcp.RunStdio(os.Stdin, os.Stdout, st); err != nil {
			log.Fatalf("mcp stdio: %v", err)
		}
		return
	}

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}

	// 旧版钉钉通知（settings 表 / 环境变量）迁移为「通知渠道」表的一条 dingtalk 渠道。
	// 此后通知配置以渠道表为唯一来源，页面「设置 → 通知渠道」统一管理。
	if migrated, merr := st.MigrateDingtalkToChannel(strings.TrimSpace(cfg.DingTalkWebhook), strings.TrimSpace(cfg.DingTalkSecret)); merr != nil {
		log.Printf("dingtalk channel migration failed: %v", merr)
	} else if migrated {
		log.Printf("migrated legacy dingtalk config to notification channel")
	}

	// JWT 密钥：优先使用环境变量，否则从数据库加载或自动生成。
	var jwtSecret []byte
	if cfg.JWTSecret != "" {
		jwtSecret = []byte(cfg.JWTSecret)
	} else if dbSecret := st.GetJWTSecret(); dbSecret != "" {
		jwtSecret = []byte(dbSecret)
	} else {
		jwtSecret = auth.GenerateSecret()
		_ = st.SaveJWTSecret(string(jwtSecret))
	}

	// 若环境变量设置了管理员账号且数据库中尚无管理员，自动创建。
	if cfg.AdminUser != "" && cfg.AdminPassword != "" {
		has, err := st.HasAdmin()
		if err != nil {
			log.Fatalf("check admin existence: %v", err) // 启动期 DB 不可用必须终止，避免带病运行
		}
		if !has {
			hash := auth.HashPassword(cfg.AdminPassword)
			if err := st.SetAdmin(cfg.AdminUser, hash); err != nil {
				log.Printf("auto-create admin failed: %v", err)
			} else {
				log.Printf("admin account created from env vars (user=%q)", cfg.AdminUser)
			}
		}
	}

	var dcli *docker.Client
	if c, err := docker.NewClient(cfg.DockerHost); err == nil {
		dcli = c
		log.Printf("docker client configured (DOCKER_HOST=%q)", cfg.DockerHost)
	} else {
		log.Printf("docker client unavailable: %v (continuing with watch list only)", err)
	}

	// 运行时可变配置：以环境变量为初值，并以数据库中持久化的设置覆盖（页面可改）。
	live := config.NewLiveSettings(int(cfg.ScanInterval.Seconds()), cfg.RegistryInsecure, cfg.RegistryMirror, cfg.DisableDefault)
	if m, err := st.LoadSettingsMap(); err == nil {
		live.ApplyMap(m)
	}

	// 启动自愈：若生效设置是「关闭演示监控列表」，清理旧版本遗留的演示镜像行
	// （source=manual 纯远端形态，见 store.DeleteDefaultWatchImages），
	// 避免升级后不保存设置时 nginx/redis/postgres 等演示镜像仍出现在列表中。
	if live.Snapshot().DisableDefaultWatch {
		if n, err := st.DeleteDefaultWatchImages(cfg.DefaultWatch); err != nil {
			log.Printf("startup cleanup of default-watch images failed: %v", err)
		} else if n > 0 {
			log.Printf("startup: removed %d leftover default-watch image row(s)", n)
		}
	}

	// 注册表客户端以「生效设置」构造，确保页面修改后重启仍生效。
	liveSnap := live.Snapshot()
	reg := registry.NewClientWithMirror(liveSnap.RegistryInsecure, liveSnap.RegistryMirror)
	sc := scanner.New(cfg, st, dcli, reg, live)
	dispatcher := notification.NewDispatcher(st)
	sc.SetDispatcher(dispatcher)
	up := updater.New(dcli, st, live, reg, dispatcher)
	// ReconcileOrphans 内部先对账、收尾后再回收陈旧 running 行：
	// 若在它之前调用 ReapStale，中断记录会先被标记失败，备份容器将永远得不到恢复。
	reconcileCtx, reconcileCancel := context.WithTimeout(context.Background(), 2*time.Minute)
	up.ReconcileOrphans(reconcileCtx) // 恢复上次进程在 stop/rename 后退出留下的备份容器
	reconcileCancel()
	cy := cycle.New(sc, up)

	// 启动时立即扫描一次；首扫只做镜像检测，避免每次重启都触发容器重建。
	go cy.RunStartup(context.Background())

	// 周期/每日定时扫描：调度参数可由页面动态调整，变化时自动重新计时。
	go func() {
		for {
			// 先取变更通道再读快照：若变更落在快照后、取通道前，会错过广播死等一整轮
			ch := live.Changed()
			snap := live.Snapshot()
			var tm *time.Timer
			if snap.ScanMode == config.ScanModeDaily || snap.ScanMode == config.ScanModeCron {
				// 日历调度（每天定时 / Cron）：算出下一个触发点（服务器本地时区）
				next, ok := config.NextScanRun(snap, time.Now())
				if !ok {
					if snap.ScanMode == config.ScanModeCron {
						log.Printf("invalid scan_cron %q, auto scan suspended until settings change", snap.ScanCron)
					} else {
						log.Printf("invalid scan_daily_time %q, daily scan suspended until settings change", snap.ScanDailyTime)
					}
					<-ch
					continue
				}
				log.Printf("next %s scan scheduled at %s", snap.ScanMode, next.Format("2006-01-02 15:04"))
				tm = time.NewTimer(time.Until(next))
			} else {
				d := live.ScanIntervalDuration()
				if d <= 0 {
					<-ch // 自动扫描已禁用，等待重新启用
					continue
				}
				tm = time.NewTimer(d)
			}
			select {
			case <-tm.C:
				cy.Run(context.Background(), false)
				// 扫描结束后重新读取调度参数（可能已被页面修改）
			case <-ch:
				tm.Stop()
			}
		}
	}()

	router := api.NewRouterWithDeps(cfg.StaticDir, st, sc, reg, live, jwtSecret, api.Deps{
		Docker: dcli, Updater: up, Cycle: cy,
	})
	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	go func() {
		log.Printf("vigil listening on :%s", cfg.Port)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server: %v", err)
		}
	}()

	// 优雅退出
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	log.Println("shutting down...")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)

	// 容器重建使用 WithoutCancel，退出时给它最多 90 秒收尾，避免停在 stop/rename 中间。
	drainUntil := time.Now().Add(90 * time.Second)
	for up.IsRunning() && time.Now().Before(drainUntil) {
		time.Sleep(200 * time.Millisecond)
	}
	if up.IsRunning() {
		log.Printf("shutdown with container update in flight; a target may be stopped under its -vigil-old-* backup name")
	}
}
