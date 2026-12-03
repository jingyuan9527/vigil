package updater

import (
	"context"
	"strings"
	"testing"

	"vigil/internal/models"
)

// branchTagRef 是「用户填写 tag」场景下使用的目标引用，对应 fake 中的 inspect 路由。
const branchTagRef = "nginx:1.27"

// 指定镜像引用时：跳过远端摘要比对与一致性校验，直接拉取该引用并重建，
// 重建后的容器必须改用新引用（而不是沿用原来的 nginx:latest）。
func TestUpdateWithExplicitImageRef(t *testing.T) {
	s := newBranchStub(t)
	// 远端摘要与拉取结果刻意不一致：若仍走一致性校验就会失败。
	s.remoteHeader = "sha256:unrelated"
	u, st := s.updater(t, false)

	if ok := u.UpdateOneWithImage(context.Background(), "nginx", branchTagRef); !ok {
		t.Fatal("UpdateOneWithImage should run for an existing container")
	}
	if got := s.pullCalls.Load(); got != 1 {
		t.Fatalf("pull calls=%d, want 1", got)
	}
	raw, _ := s.createBody.Load().(string)
	if !strings.Contains(raw, `"Image":"`+branchTagRef+`"`) {
		t.Fatalf("create body=%s, want image %q", raw, branchTagRef)
	}

	list, err := st.ListContainerUpdates(10)
	if err != nil {
		t.Fatalf("list updates: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("updates=%d, want 1", len(list))
	}
	if list[0].Status != models.ContainerUpdateSuccess || list[0].ImageRef != branchTagRef {
		t.Fatalf("update=%+v, want success with ref %q", list[0], branchTagRef)
	}
}
