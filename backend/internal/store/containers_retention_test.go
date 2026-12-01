package store

import (
	"fmt"
	"testing"
	"time"

	"vigil/internal/models"
)

// 本文件补充 containers_test.go 未覆盖的保留策略细节：
//   - 历史裁剪到 500 条时只丢最旧的记录；
//   - 中断回收只命中「陈旧且 running」的行，不碰其它状态。

// maxRetainedUpdates 与 updater.maxHistoryRetained 保持一致。
const maxRetainedUpdates = 500

func TestTrimContainerUpdatesKeepsLatest500(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	const total = maxRetainedUpdates + 5
	for i := 1; i <= total; i++ {
		if _, err := s.CreateContainerUpdate(&models.ContainerUpdate{
			ContainerName: fmt.Sprintf("c%d", i),
			ImageRef:      "nginx:latest",
			Status:        models.ContainerUpdateSuccess,
		}); err != nil {
			t.Fatalf("create record %d: %v", i, err)
		}
	}

	n, err := s.TrimContainerUpdates(maxRetainedUpdates)
	if err != nil || n != 5 {
		t.Fatalf("trim = (%d,%v), want (5,nil)", n, err)
	}

	list, err := s.ListContainerUpdates(maxRetainedUpdates + 10)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != maxRetainedUpdates {
		t.Fatalf("remaining=%d, want %d", len(list), maxRetainedUpdates)
	}
	// 列表按 id 倒序：最新的仍然是最后插入的那条，最旧的保留 6..total
	if list[0].ContainerName != fmt.Sprintf("c%d", total) {
		t.Errorf("newest=%q, want c%d", list[0].ContainerName, total)
	}
	oldest := list[len(list)-1]
	if oldest.ContainerName != fmt.Sprintf("c%d", total-maxRetainedUpdates+1) {
		t.Errorf("oldest kept=%q, want c%d", oldest.ContainerName, total-maxRetainedUpdates+1)
	}
	if oldest.ID != int64(total-maxRetainedUpdates+1) {
		t.Errorf("oldest kept id=%d, want %d", oldest.ID, total-maxRetainedUpdates+1)
	}

	// 再裁剪一次应无事可做
	if n, err := s.TrimContainerUpdates(maxRetainedUpdates); err != nil || n != 0 {
		t.Fatalf("second trim = (%d,%v), want (0,nil)", n, err)
	}
}

func TestFailStaleContainerUpdatesOnlyTouchesStaleRunning(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	old := time.Now().Add(-2 * time.Hour)
	seed := []struct {
		name   string
		status models.ContainerUpdateStatus
		start  time.Time
	}{
		{"stale-running", models.ContainerUpdateRunning, old},
		{"stale-success", models.ContainerUpdateSuccess, old},
		{"stale-rolled-back", models.ContainerUpdateRolledBack, old},
		{"fresh-running", models.ContainerUpdateRunning, time.Now()},
	}
	for _, row := range seed {
		if _, err := s.CreateContainerUpdate(&models.ContainerUpdate{
			ContainerName: row.name,
			ImageRef:      "nginx:latest",
			Status:        row.status,
			StartedAt:     row.start,
		}); err != nil {
			t.Fatalf("create %s: %v", row.name, err)
		}
	}

	n, err := s.FailStaleContainerUpdates(time.Hour)
	if err != nil || n != 1 {
		t.Fatalf("fail stale = (%d,%v), want (1,nil)", n, err)
	}

	latest, err := s.LatestContainerUpdateByName()
	if err != nil {
		t.Fatalf("latest: %v", err)
	}
	if got := latest["stale-running"]; got.Status != models.ContainerUpdateFailed {
		t.Errorf("stale running status=%q, want failed", got.Status)
	} else {
		if got.Error == "" {
			t.Error("stale running record should explain the interruption")
		}
		if got.FinishedAt == nil {
			t.Error("stale running record should get finished_at")
		}
	}
	for name, want := range map[string]models.ContainerUpdateStatus{
		"stale-success":     models.ContainerUpdateSuccess,
		"stale-rolled-back": models.ContainerUpdateRolledBack,
		"fresh-running":     models.ContainerUpdateRunning,
	} {
		got, ok := latest[name]
		if !ok {
			t.Fatalf("record %q missing", name)
		}
		if got.Status != want {
			t.Errorf("%s status=%q, want %q", name, got.Status, want)
		}
		if got.Error != "" {
			t.Errorf("%s error=%q, want empty", name, got.Error)
		}
		if got.FinishedAt != nil {
			t.Errorf("%s finished_at=%v, want nil", name, got.FinishedAt)
		}
	}

	// 未过期的 running 行在第二次回收中依然不会被改
	if n, err := s.FailStaleContainerUpdates(time.Hour); err != nil || n != 0 {
		t.Fatalf("second fail stale = (%d,%v), want (0,nil)", n, err)
	}
	list, _ := s.ListContainerUpdates(1)
	if len(list) != 1 || list[0].ContainerName != "fresh-running" || list[0].Status != models.ContainerUpdateRunning {
		t.Fatalf("newest record=%+v, want the fresh running one", list)
	}
}

// 整体替换是一个事务：中途失败必须回滚，页面不能看到「先清空后写入失败」的中间态。
func TestReplaceContainerTargetsRollsBackOnFailure(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	original := []models.ContainerTarget{
		{Name: "nginx", Mode: models.ContainerModeAuto},
		{Name: "redis", Mode: models.ContainerModeNotify},
	}
	if err := s.ReplaceContainerTargets(original); err != nil {
		t.Fatalf("seed: %v", err)
	}
	before, err := s.ListContainerTargets()
	if err != nil || len(before) != 2 {
		t.Fatalf("seed targets=%+v err=%v", before, err)
	}

	// name 是主键：重复项在写入阶段失败，DELETE 必须一起回滚
	err = s.ReplaceContainerTargets([]models.ContainerTarget{
		{Name: "postgres", Mode: models.ContainerModeAuto},
		{Name: "postgres", Mode: models.ContainerModeNotify},
	})
	if err == nil {
		t.Fatal("duplicate target names should fail on the primary key")
	}
	after, err := s.ListContainerTargets()
	if err != nil {
		t.Fatalf("list after failure: %v", err)
	}
	if len(after) != 2 {
		t.Fatalf("targets after failed replace=%+v, want the original two", after)
	}
	for i := range after {
		if after[i].Name != before[i].Name || after[i].Mode != before[i].Mode {
			t.Errorf("target %d changed after failed replace: %+v -> %+v", i, before[i], after[i])
		}
		if !after[i].CreatedAt.Equal(before[i].CreatedAt) {
			t.Errorf("target %q created_at changed", after[i].Name)
		}
	}
}
