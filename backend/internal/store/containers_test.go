package store

import (
	"testing"
	"time"

	"vigil/internal/models"
)

func TestContainerTargetsReplace(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := s.ReplaceContainerTargets([]models.ContainerTarget{
		{Name: "nginx", Mode: models.ContainerModeAuto},
		{Name: "redis", Mode: models.ContainerModeNotify},
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	list, err := s.ListContainerTargets()
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %+v, err=%v", list, err)
	}
	if list[0].Name != "nginx" || list[0].Mode != models.ContainerModeAuto {
		t.Fatalf("unexpected first target: %+v", list[0])
	}
	created := list[0].CreatedAt

	// 再替换：nginx 保留创建时间，redis 移除，新增 postgres
	time.Sleep(2 * time.Millisecond)
	if err := s.ReplaceContainerTargets([]models.ContainerTarget{
		{Name: "nginx", Mode: models.ContainerModeNotify},
		{Name: "postgres", Mode: models.ContainerModeAuto},
	}); err != nil {
		t.Fatalf("replace2: %v", err)
	}
	list, _ = s.ListContainerTargets()
	if len(list) != 2 {
		t.Fatalf("list2 = %+v", list)
	}
	for _, item := range list {
		switch item.Name {
		case "nginx":
			if !item.CreatedAt.Equal(created) {
				t.Errorf("nginx created_at changed: %v -> %v", created, item.CreatedAt)
			}
			if item.Mode != models.ContainerModeNotify {
				t.Errorf("nginx mode=%q", item.Mode)
			}
		case "postgres":
			if item.Mode != models.ContainerModeAuto {
				t.Errorf("postgres mode=%q", item.Mode)
			}
		}
	}
}

func TestContainerUpdateHistory(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	started := time.Now().Add(-2 * time.Hour)
	id, err := s.CreateContainerUpdate(&models.ContainerUpdate{
		ContainerName: "nginx", ImageRef: "nginx:latest",
		OldDigest: "sha256:old", OldImageID: "sha256:oldimg",
		Status: models.ContainerUpdateRunning, StartedAt: started,
	})
	if err != nil {
		t.Fatalf("create update: %v", err)
	}
	if id == 0 {
		t.Fatal("expected non-zero id")
	}
	if n, err := s.FailStaleContainerUpdates(time.Hour); err != nil || n != 1 {
		t.Fatalf("fail stale = (%d,%v), want 1,nil", n, err)
	}

	id2, _ := s.CreateContainerUpdate(&models.ContainerUpdate{
		ContainerName: "nginx", ImageRef: "nginx:latest",
		Status: models.ContainerUpdateRunning,
	})
	if err := s.FinishContainerUpdate(id2, models.ContainerUpdateSuccess, "", "sha256:new", "sha256:newimg"); err != nil {
		t.Fatalf("finish: %v", err)
	}

	list, err := s.ListContainerUpdates(10)
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %+v, err=%v", list, err)
	}
	if list[0].Status != models.ContainerUpdateSuccess || list[0].NewDigest != "sha256:new" {
		t.Fatalf("latest record = %+v", list[0])
	}
	if list[1].Status != models.ContainerUpdateFailed || list[1].Error == "" {
		t.Fatalf("stale record = %+v", list[1])
	}

	latest, err := s.LatestContainerUpdateByName()
	if err != nil || len(latest) != 1 || latest["nginx"].ID != id2 {
		t.Fatalf("latest = %+v, err=%v", latest, err)
	}

	// 裁剪：只保留 1 条
	if n, err := s.TrimContainerUpdates(1); err != nil || n != 1 {
		t.Fatalf("trim = (%d,%v), want 1,nil", n, err)
	}
	list, _ = s.ListContainerUpdates(10)
	if len(list) != 1 || list[0].ID != id2 {
		t.Fatalf("after trim = %+v", list)
	}
}

func TestContainerUpdateFinishKeepsPulledImage(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	// 拉取后才知道新镜像；结束时未传新的 digest/imageID 时不能把已有值清空
	id, err := s.CreateContainerUpdate(&models.ContainerUpdate{
		ContainerName: "nginx", ImageRef: "nginx:latest",
		OldDigest: "sha256:old", NewDigest: "sha256:new", NewImageID: "sha256:newimg",
		Status: models.ContainerUpdateRunning,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := s.FinishContainerUpdate(id, models.ContainerUpdateSkipped, "镜像未变化", "", ""); err != nil {
		t.Fatalf("finish: %v", err)
	}
	list, err := s.ListContainerUpdates(1)
	if err != nil || len(list) != 1 {
		t.Fatalf("list=%+v err=%v", list, err)
	}
	got := list[0]
	if got.NewDigest != "sha256:new" || got.NewImageID != "sha256:newimg" {
		t.Errorf("pulled image lost: %+v", got)
	}
	if got.OldDigest != "sha256:old" {
		t.Errorf("old digest changed: %+v", got)
	}
	if got.Status != models.ContainerUpdateSkipped || got.Error != "镜像未变化" {
		t.Errorf("status/error=%q/%q", got.Status, got.Error)
	}
	if got.FinishedAt == nil {
		t.Error("finished_at should be set")
	}
}

func TestContainerUpdateTrimAndStaleGuards(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	// keep <= 0 表示不裁剪
	if n, err := s.TrimContainerUpdates(0); err != nil || n != 0 {
		t.Fatalf("trim(0) = (%d,%v), want 0,nil", n, err)
	}

	// 刚开始的 running 记录不能被判为中断
	if _, err := s.CreateContainerUpdate(&models.ContainerUpdate{
		ContainerName: "redis", Status: models.ContainerUpdateRunning,
	}); err != nil {
		t.Fatalf("create: %v", err)
	}
	if n, err := s.FailStaleContainerUpdates(time.Hour); err != nil || n != 0 {
		t.Fatalf("fail stale = (%d,%v), want 0,nil", n, err)
	}
	latest, _ := s.LatestContainerUpdateByName()
	if latest["redis"].Status != models.ContainerUpdateRunning {
		t.Fatalf("recent running record was changed: %+v", latest["redis"])
	}
}
