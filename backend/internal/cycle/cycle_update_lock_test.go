package cycle

import (
	"context"
	"sync/atomic"
	"testing"
)

// lockedUpdater 模拟「手动更新持有更新锁」：Run 抢锁失败返回 false，IsRunning 为 true。
type lockedUpdater struct {
	runCalls   atomic.Int32
	lockHeld   bool
	runReturns bool
}

func (l *lockedUpdater) Run(ctx context.Context) bool {
	l.runCalls.Add(1)
	return l.runReturns
}

func (l *lockedUpdater) IsRunning() bool { return l.lockHeld }

// countingScanner 只记录调用次数与 force 参数。
type countingScanner struct {
	calls atomic.Int32
	force atomic.Bool
}

func (c *countingScanner) Run(ctx context.Context, force bool) bool {
	c.calls.Add(1)
	c.force.Store(force)
	return true
}

func TestRunnerSkipsScanWhileUpdateHoldsTheLock(t *testing.T) {
	sc := &countingScanner{}
	up := &lockedUpdater{lockHeld: true, runReturns: false}
	r := New(sc, up)

	if r.Run(context.Background(), false) {
		t.Fatal("Run should report false when a manual update holds the lock")
	}
	if got := sc.calls.Load(); got != 0 {
		t.Fatalf("scanner calls=%d, want 0 (must not scan while a container is being rebuilt)", got)
	}
	if got := up.runCalls.Load(); got != 1 {
		t.Fatalf("updater calls=%d, want 1", got)
	}
	if r.IsRunning() {
		t.Error("cycle must release its own lock even when it skips")
	}
	if !r.UpdateRunning() {
		t.Error("UpdateRunning should surface the held update lock")
	}
}

func TestRunnerScansWhenUpdaterDeclinesWithoutLock(t *testing.T) {
	// 上一轮更新失败/无目标时 updater 返回 false 但锁已释放：本轮扫描必须继续。
	sc := &countingScanner{}
	up := &lockedUpdater{lockHeld: false, runReturns: false}
	r := New(sc, up)

	if !r.Run(context.Background(), false) {
		t.Fatal("Run should report true when the updater declined without holding the lock")
	}
	if got := sc.calls.Load(); got != 1 {
		t.Fatalf("scanner calls=%d, want 1", got)
	}
	if r.IsRunning() {
		t.Error("cycle must not leak its lock")
	}
}

func TestRunnerStartupAndForceSkipUpdaterButStillScan(t *testing.T) {
	sc := &countingScanner{}
	up := &lockedUpdater{runReturns: true}
	r := New(sc, up)

	if !r.RunStartup(context.Background()) {
		t.Fatal("RunStartup returned false")
	}
	if !r.Run(context.Background(), true) {
		t.Fatal("force Run returned false")
	}
	if got := up.runCalls.Load(); got != 0 {
		t.Fatalf("updater calls=%d, want 0 for startup/force scans", got)
	}
	if got := sc.calls.Load(); got != 2 {
		t.Fatalf("scanner calls=%d, want 2", got)
	}
}

// force 扫描只重新广播，不应因为「手动更新正在跑」而被丢弃。
func TestRunnerForceScanIgnoresUpdateLock(t *testing.T) {
	sc := &countingScanner{}
	up := &lockedUpdater{lockHeld: true, runReturns: false}
	r := New(sc, up)

	if !r.Run(context.Background(), true) {
		t.Fatal("force scan should run even while an update holds the lock")
	}
	if got := sc.calls.Load(); got != 1 {
		t.Fatalf("scanner calls=%d, want 1", got)
	}
	if !sc.force.Load() {
		t.Error("force flag was not propagated to the scanner")
	}
	if got := up.runCalls.Load(); got != 0 {
		t.Errorf("updater calls=%d, want 0 for force scans", got)
	}
}

// 并发周期请求只允许一个进入：第二个请求必须原子地被拒绝，且不触发 updater。
func TestRunnerConcurrentCycleIsRejectedBeforeUpdater(t *testing.T) {
	sc := &blockingScanner{started: make(chan struct{}), release: make(chan struct{})}
	up := &lockedUpdater{runReturns: true}
	r := New(sc, up)

	done := make(chan bool, 1)
	go func() { done <- r.Run(context.Background(), false) }()
	<-sc.started // 第一轮已进入 scanner 阶段（updater 已跑完）

	if up.runCalls.Load() != 1 {
		t.Fatalf("updater calls=%d, want 1", up.runCalls.Load())
	}
	if r.Run(context.Background(), false) {
		t.Error("concurrent cycle should be rejected")
	}
	if got := up.runCalls.Load(); got != 1 {
		t.Errorf("rejected cycle still ran the updater (%d calls)", got)
	}

	close(sc.release)
	if !<-done {
		t.Error("first cycle should return true")
	}
}
