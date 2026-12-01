package cycle

import (
	"context"
	"log"
	"runtime/debug"
	"sync/atomic"
)

// ScanRunner 是镜像扫描器的最小接口（scanner.Scanner 满足）。
type ScanRunner interface {
	Run(ctx context.Context, force bool) bool
}

// UpdateRunner 是容器更新器的最小接口（updater.Updater 满足）。
type UpdateRunner interface {
	Run(ctx context.Context) bool
	IsRunning() bool
}

// Runner 编排一个扫描周期：先容器自动更新，再镜像扫描。
// 这样成功更新的镜像会以新摘要进入扫描，避免先报「有新版本」又立刻更新造成重复提醒。
type Runner struct {
	scanner ScanRunner
	updater UpdateRunner
	running atomic.Bool
}

func New(scanner ScanRunner, updater UpdateRunner) *Runner {
	return &Runner{scanner: scanner, updater: updater}
}

// Run 执行定时/手动扫描周期。force=true 时只重新广播，不执行自动更新。
func (r *Runner) Run(ctx context.Context, force bool) bool {
	return r.run(ctx, force, false)
}

// RunStartup 执行进程启动首扫：只扫描，不自动更新，避免每次重启都重建容器。
func (r *Runner) RunStartup(ctx context.Context) bool {
	return r.run(ctx, false, true)
}

func (r *Runner) run(ctx context.Context, force, startup bool) bool {
	if r == nil || r.scanner == nil {
		return false
	}
	if !r.running.CompareAndSwap(false, true) {
		log.Printf("scan cycle requested while already running, skipping")
		return false
	}
	defer r.running.Store(false)
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("scan cycle panic: %v\n%s", rec, debug.Stack())
		}
	}()

	if !force && !startup && r.updater != nil {
		if !r.runUpdater(ctx) && r.updater.IsRunning() {
			// 手动更新已持有更新锁：本轮不扫描，避免对重建中的镜像重复告警。
			log.Printf("skip scan cycle: container update in progress")
			return false
		}
	}
	return r.scanner.Run(ctx, force)
}

// runUpdater 隔离 updater 的 panic，保证镜像扫描仍然执行。
func (r *Runner) runUpdater(ctx context.Context) bool {
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("container auto-update panic: %v\n%s", rec, debug.Stack())
		}
	}()
	return r.updater.Run(ctx)
}

// IsRunning 报告整个周期是否在跑（供 /api/scans 与顶栏轮询使用）。
func (r *Runner) IsRunning() bool {
	return r != nil && r.running.Load()
}

// UpdateRunning 报告自动更新子任务是否在跑。
func (r *Runner) UpdateRunning() bool {
	return r != nil && r.updater != nil && r.updater.IsRunning()
}
