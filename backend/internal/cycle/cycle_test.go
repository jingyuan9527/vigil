package cycle

import (
	"context"
	"testing"
)

type fakeScanner struct {
	calls  int
	force  bool
	panics bool
}

func (f *fakeScanner) Run(ctx context.Context, force bool) bool {
	f.calls++
	f.force = force
	if f.panics {
		panic("scanner boom")
	}
	return true
}

type fakeUpdater struct {
	calls  int
	panics bool
}

func (f *fakeUpdater) Run(ctx context.Context) bool {
	f.calls++
	if f.panics {
		panic("updater boom")
	}
	return true
}

func (f *fakeUpdater) IsRunning() bool { return false }

func TestRunnerUpdateBeforeScan(t *testing.T) {
	order := make([]string, 0, 2)
	sc := &orderScanner{order: &order}
	up := &orderUpdater{order: &order}
	r := New(sc, up)
	if !r.Run(context.Background(), false) {
		t.Fatal("Run returned false")
	}
	if len(order) != 2 || order[0] != "update" || order[1] != "scan" {
		t.Fatalf("order=%v, want [update scan]", order)
	}
}

func TestRunnerForceAndStartupSkipUpdate(t *testing.T) {
	sc := &fakeScanner{}
	up := &fakeUpdater{}
	r := New(sc, up)

	if !r.Run(context.Background(), true) {
		t.Fatal("force Run returned false")
	}
	if up.calls != 0 {
		t.Fatalf("force scan ran updater %d time(s)", up.calls)
	}

	if !r.RunStartup(context.Background()) {
		t.Fatal("startup Run returned false")
	}
	if up.calls != 0 {
		t.Fatalf("startup scan ran updater %d time(s)", up.calls)
	}
	if sc.calls != 2 {
		t.Fatalf("scanner calls=%d, want 2", sc.calls)
	}
}

func TestRunnerUpdatePanicDoesNotBlockScan(t *testing.T) {
	sc := &fakeScanner{}
	up := &fakeUpdater{panics: true}
	r := New(sc, up)

	if !r.Run(context.Background(), false) {
		t.Fatal("Run returned false")
	}
	if sc.calls != 1 {
		t.Fatalf("scanner calls=%d, want 1", sc.calls)
	}
}

type blockingScanner struct {
	started chan struct{}
	release chan struct{}
}

func (b *blockingScanner) Run(ctx context.Context, force bool) bool {
	close(b.started)
	<-b.release
	return true
}

type stateUpdater struct {
	running bool
}

func (s *stateUpdater) Run(ctx context.Context) bool { return true }
func (s *stateUpdater) IsRunning() bool              { return s.running }

func TestRunnerConcurrentRunIsSkipped(t *testing.T) {
	sc := &blockingScanner{started: make(chan struct{}), release: make(chan struct{})}
	r := New(sc, nil)

	done := make(chan bool, 1)
	go func() { done <- r.Run(context.Background(), true) }()
	<-sc.started

	if !r.IsRunning() {
		t.Error("IsRunning should be true while the cycle runs")
	}
	if r.Run(context.Background(), true) {
		t.Error("concurrent Run should be skipped and return false")
	}

	close(sc.release)
	if !<-done {
		t.Error("first Run should return true")
	}
	if r.IsRunning() {
		t.Error("IsRunning should be false after the cycle finished")
	}
}

func TestRunnerWithoutUpdaterStillScans(t *testing.T) {
	sc := &fakeScanner{}
	r := New(sc, nil)

	if !r.Run(context.Background(), false) {
		t.Fatal("Run returned false")
	}
	if sc.calls != 1 {
		t.Fatalf("scanner calls=%d, want 1", sc.calls)
	}
	if r.UpdateRunning() {
		t.Error("UpdateRunning should be false without an updater")
	}

	busy := New(&fakeScanner{}, &stateUpdater{running: true})
	if !busy.UpdateRunning() {
		t.Error("UpdateRunning should follow the updater state")
	}

	var nilRunner *Runner
	if nilRunner.IsRunning() || nilRunner.UpdateRunning() {
		t.Error("nil runner should report not running")
	}
	if New(nil, nil).Run(context.Background(), false) {
		t.Error("Run without scanner should return false")
	}
}

type orderScanner struct {
	order *[]string
}

func (o *orderScanner) Run(ctx context.Context, force bool) bool {
	*o.order = append(*o.order, "scan")
	return true
}

type orderUpdater struct {
	order *[]string
}

func (o *orderUpdater) Run(ctx context.Context) bool {
	*o.order = append(*o.order, "update")
	return true
}

func (o *orderUpdater) IsRunning() bool { return false }
