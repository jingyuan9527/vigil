package updater

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"vigil/internal/docker"
)

type rebuildOutcome struct {
	stage             string
	rolledBack        bool
	rollbackAttempted bool
	backup            string
	err               error
}

// rebuild 停止旧容器、改名备份、用原配置创建并启动新容器、等待健康检查。
// 任何一步失败后都尝试恢复旧容器（删除新容器 + 改回原名 + 启动）。
func (u *Updater) rebuild(ctx context.Context, c docker.ContainerSummary, insp *docker.ContainerInspect, cfg, hostCfg map[string]any, newImageID string) rebuildOutcome {
	body, err := buildCreateRequest(insp, cfg, hostCfg, newImageID)
	if err != nil {
		return rebuildOutcome{stage: "create-request", err: err}
	}

	opCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	defer cancel()

	stopTimeout := intValue(cfg["StopTimeout"], 10)
	if err := u.docker.StopContainer(opCtx, c.ID, stopTimeout); err != nil {
		return rebuildOutcome{stage: "stop", err: err}
	}

	backup := backupName(c.Name)
	if err := u.docker.RenameContainer(opCtx, c.ID, backup); err != nil {
		// 改名可能已经在 daemon 生效、只是响应丢失：以 inspect 的真实名字为准。
		// 若旧容器已经叫备份名，直接 restart 会让服务停在 <原名>-vigil-old-* 下。
		if insp2, ierr := u.docker.InspectContainer(opCtx, c.ID); ierr == nil {
			if actual := strings.TrimPrefix(insp2.Name, "/"); actual != "" && actual != c.Name {
				rolledBack := u.rollback(ctx, c.ID, c.Name, "")
				return rebuildOutcome{stage: "rename", rolledBack: rolledBack, rollbackAttempted: true, backup: actual, err: err}
			}
		}
		// 旧容器仍保留原名，直接重新启动即可，不能再次 rename 到同名。
		rolledBack := u.restartOld(ctx, c.ID)
		return rebuildOutcome{stage: "rename", rolledBack: rolledBack, rollbackAttempted: true, err: err}
	}

	newID, err := u.docker.CreateContainer(opCtx, c.Name, body)
	if err != nil {
		// 响应可能在 daemon 已创建容器后丢失（连接中断/超时）；按名补偿删除，
		// 否则新容器占着原名，回滚 rename 必然 409。opCtx 可能已耗尽，
		// 用独立短 context 保证清理能执行。
		orphanCtx, orphanCancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		u.removeOrphanByName(orphanCtx, c.Name, c.ID)
		orphanCancel()
		rolledBack := u.rollback(ctx, c.ID, c.Name, "")
		return rebuildOutcome{stage: "create", rolledBack: rolledBack, rollbackAttempted: true, backup: backup, err: err}
	}
	if err := u.docker.StartContainer(opCtx, newID); err != nil {
		rolledBack := u.rollback(ctx, c.ID, c.Name, newID)
		return rebuildOutcome{stage: "start", rolledBack: rolledBack, rollbackAttempted: true, backup: backup, err: err}
	}

	healthCtx, healthCancel := context.WithTimeout(context.WithoutCancel(ctx), 6*time.Minute)
	healthErr := u.docker.WaitContainerHealthy(healthCtx, newID)
	healthCancel()
	if healthErr != nil {
		rolledBack := u.rollback(ctx, c.ID, c.Name, newID)
		return rebuildOutcome{stage: "health", rolledBack: rolledBack, rollbackAttempted: true, backup: backup, err: healthErr}
	}

	// 新容器已健康，备份容器只是收尾失败，不影响本次更新结果。
	cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	if err := u.docker.RemoveContainer(cleanupCtx, c.ID, true); err != nil {
		log.Printf("remove backup container %s (%s) after update: %v", backup, c.ID, err)
	}
	cleanupCancel()
	return rebuildOutcome{}
}

// rollback 在独立 context 中执行，父 context 被取消（进程退出）时仍尽量恢复旧容器。
func (u *Updater) rollback(ctx context.Context, oldID, originalName, newID string) bool {
	rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()

	ok := true
	if newID != "" {
		if err := u.docker.RemoveContainer(rbCtx, newID, true); err != nil {
			log.Printf("rollback remove new container %s: %v", newID, err)
			ok = false
		}
	}
	if err := u.docker.RenameContainer(rbCtx, oldID, originalName); err != nil {
		if docker.IsConflict(err) {
			// 新容器刚删除时名称可能尚未释放，短退避后重试一次。
			time.Sleep(200 * time.Millisecond)
			err = u.docker.RenameContainer(rbCtx, oldID, originalName)
		}
		if err != nil {
			log.Printf("rollback rename %s back to %s: %v", oldID, originalName, err)
			ok = false
		}
	}
	if err := u.docker.StartContainer(rbCtx, oldID); err != nil {
		log.Printf("rollback start old container %s: %v", oldID, err)
		ok = false
	}
	return ok
}

func (u *Updater) restartOld(ctx context.Context, oldID string) bool {
	rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := u.docker.StartContainer(rbCtx, oldID); err != nil {
		log.Printf("restart old container %s: %v", oldID, err)
		return false
	}
	return true
}

// buildCreateRequest 用 inspect 的原始 Config/HostConfig 生成创建请求。
// 顶层是 Config 字段，HostConfig/NetworkingConfig 作为嵌套字段（Docker create 的格式）。
func buildCreateRequest(insp *docker.ContainerInspect, cfg, hostCfg map[string]any, newImageID string) ([]byte, error) {
	if cfg == nil {
		return nil, fmt.Errorf("container config is empty")
	}
	if hostCfg == nil {
		hostCfg = map[string]any{}
	}
	cleanCreateConfig(cfg, insp, newImageID)
	delete(hostCfg, "ContainerIDFile")
	ensureVolumeMounts(hostCfg, insp.Mounts)

	body := make(map[string]any, len(cfg)+2)
	for k, v := range cfg {
		body[k] = v
	}
	body["HostConfig"] = hostCfg
	if nc := buildNetworkingConfig(insp, hostCfg); nc != nil {
		body["NetworkingConfig"] = nc
	}
	return json.Marshal(body)
}

func cleanCreateConfig(cfg map[string]any, insp *docker.ContainerInspect, newImageID string) {
	hostname := stringValue(cfg["Hostname"])
	if hostname != "" && (hostname == insp.ID || hostname == shortID(insp.ID)) {
		// Docker 默认把 hostname 设为容器 ID；保留旧值会让新容器继续使用旧 ID 的 hostname。
		// 用户显式设置的自定义 hostname（即使等于容器名）必须保留。
		delete(cfg, "Hostname")
	}
	// Config.MacAddress 只在用户显式指定 MAC 时才有值（自动分配的 MAC 只出现在
	// NetworkSettings 端点里），因此必须原样保留：删掉会让依赖 MAC 的静态 DHCP
	// 租约/网络 ACL 在重建后失效。旧容器已停止，端点已释放，不会与新容器冲突。

	if labels, ok := cfg["Labels"].(map[string]any); ok {
		if _, exists := labels["com.docker.compose.image"]; exists && newImageID != "" {
			labels["com.docker.compose.image"] = newImageID
		}
	}
}

// ensureVolumeMounts 把 inspect 中的命名/匿名卷补进 HostConfig.Mounts。
// 只补体积挂载，bind 已经由 Binds/Mounts 保留；避免重建后卷指向空卷。
func ensureVolumeMounts(host map[string]any, mounts []docker.ContainerMount) {
	existing := map[string]bool{}
	var list []any
	if raw, ok := host["Mounts"].([]any); ok {
		list = raw
		for _, item := range raw {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if target := stringValue(m["Target"]); target != "" {
				existing[target] = true
			}
		}
	}
	if binds, ok := host["Binds"].([]any); ok {
		for _, raw := range binds {
			s, ok := raw.(string)
			if !ok {
				continue
			}
			if target := bindTarget(s); target != "" {
				existing[target] = true
			}
		}
	}
	for _, m := range mounts {
		if m.Type != "volume" || m.Name == "" || m.Destination == "" || existing[m.Destination] {
			continue
		}
		mount := map[string]any{
			"Type":   "volume",
			"Source": m.Name,
			"Target": m.Destination,
		}
		if !m.RW {
			mount["ReadOnly"] = true
		}
		list = append(list, mount)
		existing[m.Destination] = true
	}
	if len(list) > 0 {
		host["Mounts"] = list
	}
}

// buildNetworkingConfig 用 inspect 的网络端点生成 NetworkingConfig。
// 静态 IP 已在更新前跳过；这里只保留别名/链接/驱动参数等可重建字段。
func buildNetworkingConfig(insp *docker.ContainerInspect, host map[string]any) any {
	mode := stringValue(host["NetworkMode"])
	if mode == "host" || mode == "none" {
		return nil
	}
	endpoints := map[string]any{}
	for name, ep := range insp.NetworkSettings.Networks {
		if ep == nil {
			continue
		}
		m := map[string]any{}
		aliases := make([]string, 0, len(ep.Aliases))
		for _, a := range ep.Aliases {
			// 旧容器的短 ID 别名不应带到新容器上。
			if a == insp.ID || a == shortID(insp.ID) {
				continue
			}
			aliases = append(aliases, a)
		}
		if len(aliases) > 0 {
			m["Aliases"] = aliases
		}
		if len(ep.Links) > 0 {
			m["Links"] = ep.Links
		}
		if len(ep.DriverOpts) > 0 {
			m["DriverOpts"] = ep.DriverOpts
		}
		if ep.GwPriority != 0 {
			m["GwPriority"] = ep.GwPriority
		}
		endpoints[name] = m
	}
	if len(endpoints) == 0 {
		return nil
	}
	return map[string]any{"EndpointsConfig": endpoints}
}

// removeOrphanByName 处理「创建请求已生效但响应丢失」：删除占着原名的非旧容器。
func (u *Updater) removeOrphanByName(ctx context.Context, name, oldID string) {
	containers, err := u.docker.ListContainers(ctx, true)
	if err != nil {
		log.Printf("list containers to clean orphan %q: %v", name, err)
		return
	}
	for _, c := range containers {
		if c.Name != name || c.ID == oldID {
			continue
		}
		if err := u.docker.RemoveContainer(ctx, c.ID, true); err != nil {
			log.Printf("remove orphan container %s (%s): %v", name, c.ID, err)
		}
	}
}

func backupName(name string) string {
	// 纳秒后缀避免同一秒内多次更新/重启产生撞名。
	suffix := fmt.Sprintf("-vigil-old-%d", time.Now().UnixNano())
	const maxLen = 120
	base := strings.TrimSpace(name)
	if base == "" {
		base = "container"
	}
	if len(base)+len(suffix) > maxLen {
		base = base[:maxLen-len(suffix)]
	}
	return base + suffix
}

func bindTarget(bind string) string {
	parts := strings.Split(bind, ":")
	if len(parts) >= 2 {
		return parts[1]
	}
	return ""
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func decodeObject(raw json.RawMessage) (map[string]any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return map[string]any{}, nil
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("decode object: %w", err)
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}

func stringValue(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func boolValue(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x == "true" || x == "1"
	case float64:
		return x != 0
	case int:
		return x != 0
	default:
		return false
	}
}

func intValue(v any, def int) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	case string:
		if n, err := strconv.Atoi(x); err == nil {
			return n
		}
	}
	return def
}
