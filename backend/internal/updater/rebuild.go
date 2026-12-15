package updater

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sort"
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
	warning           string
	logs              string
	err               error
}

// rebuild 停止旧容器、改名备份、用原配置创建并启动新容器、等待启动稳定。
// 任何一步失败后都尝试恢复旧容器（删除新容器 + 接回网络 + 改回原名 + 启动）。
func (u *Updater) rebuild(ctx context.Context, c docker.ContainerSummary, insp *docker.ContainerInspect, cfg, hostCfg map[string]any, newImageID string) rebuildOutcome {
	// 给新容器打上「这次重建由 Vigil 发起」的标记，补偿删除与启动对账只认它。
	setUpgradeOwnerLabel(cfg, c.ID)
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
				rolledBack, warning := u.rollback(ctx, c.ID, c.Name, "")
				return rebuildOutcome{stage: "rename", rolledBack: rolledBack, rollbackAttempted: true, backup: actual, warning: warning, err: err}
			}
		}
		// 旧容器仍保留原名，直接重新启动即可，不能再次 rename 到同名。
		rolledBack := u.restartOld(ctx, c.ID)
		return rebuildOutcome{stage: "rename", rolledBack: rolledBack, rollbackAttempted: true, err: err}
	}

	// 地址冲突不只来自显式静态 IP：小地址池、macvlan/ipvlan 驱动、端点 DriverOpts
	// 都可能让 create 撞上旧端点。停止和改名都不会释放已分配的地址，只有
	// disconnect / 删除容器才会，所以重建前先断开所有非默认网络，并把端点快照
	// 落库——进程在中途退出时由启动对账接回去。
	if _, err := u.detachContainerNetworks(opCtx, c.Name, insp); err != nil {
		rolledBack, warning := u.rollback(ctx, c.ID, c.Name, "")
		return rebuildOutcome{stage: "detach", rolledBack: rolledBack, rollbackAttempted: true, backup: backup, warning: warning, err: err}
	}

	newID, err := u.docker.CreateContainer(opCtx, c.Name, body)
	if err != nil {
		// 响应可能在 daemon 已创建容器后丢失（连接中断/超时）；按名补偿删除，
		// 否则新容器占着原名，回滚 rename 必然 409。opCtx 可能已耗尽，
		// 用独立短 context 保证清理能执行。
		orphanCtx, orphanCancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		u.removeOrphanByName(orphanCtx, c.Name, c.ID)
		orphanCancel()
		rolledBack, warning := u.rollback(ctx, c.ID, c.Name, "")
		return rebuildOutcome{stage: "create", rolledBack: rolledBack, rollbackAttempted: true, backup: backup, warning: warning, err: err}
	}
	if err := u.docker.StartContainer(opCtx, newID); err != nil {
		rolledBack, warning := u.rollback(ctx, c.ID, c.Name, newID)
		return rebuildOutcome{stage: "start", rolledBack: rolledBack, rollbackAttempted: true, backup: backup, warning: warning, logs: u.startupLogs(ctx, newID), err: err}
	}

	healthCtx, healthCancel := context.WithTimeout(context.WithoutCancel(ctx), 6*time.Minute)
	healthErr := u.docker.WaitContainerHealthy(healthCtx, newID)
	healthCancel()
	if healthErr != nil {
		rolledBack, warning := u.rollback(ctx, c.ID, c.Name, newID)
		return rebuildOutcome{stage: "health", rolledBack: rolledBack, rollbackAttempted: true, backup: backup, warning: warning, logs: u.startupLogs(ctx, newID), err: healthErr}
	}

	// 新容器已健康，备份容器只是收尾失败，不影响本次更新结果。
	cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	if err := u.docker.RemoveContainer(cleanupCtx, c.ID, true); err != nil {
		log.Printf("remove backup container %s (%s) after update: %v", backup, c.ID, err)
	}
	cleanupCancel()
	u.clearNetworkStash(c.Name)
	return rebuildOutcome{}
}

// rollback 在独立 context 中执行，父 context 被取消（进程退出）时仍尽量恢复旧容器。
// 返回是否完整恢复，以及恢复过程中的降级说明（如静态 IP 未能接回）。
func (u *Updater) rollback(ctx context.Context, oldID, originalName, newID string) (bool, string) {
	rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()

	ok := true
	if newID != "" {
		if err := u.docker.RemoveContainer(rbCtx, newID, true); err != nil {
			log.Printf("rollback remove new container %s: %v", newID, err)
			ok = false
		}
	}
	// 新容器已删除，地址已释放，把旧容器接回原来的网络与地址。
	warning := u.restoreContainerNetworks(rbCtx, oldID, originalName)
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
	return ok, warning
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

// networkSnapshot 是重建期间需要「断开-重接」的网络端点快照。
// 先落库再断开：进程若在 disconnect 与 reconnect 之间退出，
// 启动对账靠它把备份容器接回原网络与原地址。
type networkSnapshot struct {
	Network    string            `json:"network"`
	IPv4       string            `json:"ipv4,omitempty"`
	IPv6       string            `json:"ipv6,omitempty"`
	LinkLocal  []string          `json:"link_local,omitempty"`
	MacAddress string            `json:"mac_address,omitempty"`
	Aliases    []string          `json:"aliases,omitempty"`
	Links      []string          `json:"links,omitempty"`
	DriverOpts map[string]string `json:"driver_opts,omitempty"`
	GwPriority int               `json:"gw_priority,omitempty"`
}

// defaultNetworks 是不做断开的网络：这些模式的连接由 HostConfig.NetworkMode
// 决定，断开会直接让旧容器失去唯一的网络。
var defaultNetworks = map[string]bool{"bridge": true, "host": true, "none": true}

func hasStaticAddr(ep *docker.NetworkEndpoint) bool {
	if ep == nil || ep.IPAMConfig == nil {
		return false
	}
	return ep.IPAMConfig.IPv4Address != "" || ep.IPAMConfig.IPv6Address != "" || len(ep.IPAMConfig.LinkLocalIPs) > 0
}

// snapshotNetworks 列出需要断开的全部端点（按网络名排序，行为确定）。
func snapshotNetworks(insp *docker.ContainerInspect) []networkSnapshot {
	if insp == nil {
		return nil
	}
	names := make([]string, 0, len(insp.NetworkSettings.Networks))
	for name := range insp.NetworkSettings.Networks {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]networkSnapshot, 0, len(names))
	for _, name := range names {
		ep := insp.NetworkSettings.Networks[name]
		if ep == nil || defaultNetworks[name] {
			continue
		}
		snap := networkSnapshot{
			Network:    name,
			MacAddress: ep.MacAddress,
			Aliases:    ep.Aliases,
			Links:      ep.Links,
			DriverOpts: ep.DriverOpts,
			GwPriority: ep.GwPriority,
		}
		if hasStaticAddr(ep) {
			snap.IPv4 = ep.IPAMConfig.IPv4Address
			snap.IPv6 = ep.IPAMConfig.IPv6Address
			snap.LinkLocal = ep.IPAMConfig.LinkLocalIPs
		}
		out = append(out, snap)
	}
	return out
}

func (e networkSnapshot) settings() docker.EndpointSettings {
	s := docker.EndpointSettings{
		MacAddress: e.MacAddress,
		Aliases:    e.Aliases,
		Links:      e.Links,
		DriverOpts: e.DriverOpts,
		GwPriority: e.GwPriority,
	}
	if e.IPv4 != "" || e.IPv6 != "" || len(e.LinkLocal) > 0 {
		s.IPAMConfig = &docker.EndpointIPAMConfig{
			IPv4Address:  e.IPv4,
			IPv6Address:  e.IPv6,
			LinkLocalIPs: e.LinkLocal,
		}
	}
	return s
}

// staticAddr 返回端点固定的地址（空表示动态分配），用于降级提示。
func (e networkSnapshot) staticAddr() string {
	if e.IPv4 != "" {
		return e.IPv4
	}
	if e.IPv6 != "" {
		return e.IPv6
	}
	if len(e.LinkLocal) > 0 {
		return e.LinkLocal[0]
	}
	return ""
}

// detachContainerNetworks 断开旧容器的全部非默认网络，让新容器能绑同一地址。
// 停止和改名都不会释放已分配的地址，只有 disconnect / 删除容器才会。
func (u *Updater) detachContainerNetworks(ctx context.Context, name string, insp *docker.ContainerInspect) ([]networkSnapshot, error) {
	eps := snapshotNetworks(insp)
	if len(eps) == 0 {
		return nil, nil
	}
	if u.store != nil {
		payload, err := json.Marshal(eps)
		if err != nil {
			return nil, fmt.Errorf("encode network stash: %w", err)
		}
		if err := u.store.SaveNetworkStash(name, string(payload)); err != nil {
			// 没有快照就无法保证崩溃后可恢复，宁可不做这次更新。
			return nil, fmt.Errorf("save network stash: %w", err)
		}
	}
	for _, ep := range eps {
		if err := u.docker.DisconnectNetwork(ctx, ep.Network, insp.ID, true); err != nil {
			return eps, fmt.Errorf("disconnect network %q: %w", ep.Network, err)
		}
	}
	return eps, nil
}

// restoreContainerNetworks 按快照把容器接回原网络与原地址，返回降级说明（空表示全部还原）。
func (u *Updater) restoreContainerNetworks(ctx context.Context, containerID, name string) string {
	if u.store == nil || containerID == "" {
		return ""
	}
	payload, ok, err := u.store.LoadNetworkStash(name)
	if err != nil {
		log.Printf("load network stash for %q: %v", name, err)
		return ""
	}
	if !ok {
		return ""
	}
	var eps []networkSnapshot
	if err := json.Unmarshal([]byte(payload), &eps); err != nil {
		log.Printf("decode network stash for %q: %v", name, err)
		u.clearNetworkStash(name)
		return ""
	}
	var warnings []string
	failed := false
	for _, ep := range eps {
		if err := u.docker.ConnectNetwork(ctx, ep.Network, containerID, ep.settings()); err != nil {
			// 固定地址可能已被其它容器抢占：退回动态 IP，至少保证服务还有网络。
			if addr := ep.staticAddr(); addr != "" {
				fallback := ep.settings()
				fallback.IPAMConfig = nil
				if ferr := u.docker.ConnectNetwork(ctx, ep.Network, containerID, fallback); ferr == nil {
					warnings = append(warnings, fmt.Sprintf(
						"网络 %s 的静态 IP %s 未能恢复（地址可能已被占用），已用动态 IP 接入", ep.Network, addr))
					continue
				}
			}
			failed = true
			warnings = append(warnings, fmt.Sprintf("网络 %s 未能重新接入：%v", ep.Network, err))
		}
	}
	if failed {
		// 还有端点没接回去：保留快照，人工按它重接（否则这份信息就此丢失）。
		log.Printf("network stash for %q kept for manual recovery: %s", name, strings.Join(warnings, "；"))
		return strings.Join(warnings, "；")
	}
	u.clearNetworkStash(name)
	return strings.Join(warnings, "；")
}

// startupLogs 抓新容器最后几行日志塞进失败记录；拿不到就返回空，不影响回滚。
func (u *Updater) startupLogs(ctx context.Context, id string) string {
	if id == "" {
		return ""
	}
	logsCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return u.docker.ContainerLogsTail(logsCtx, id, 400)
}

// discardNetworkStash 在放弃自动恢复（备份容器留给人工处理）时，先把快照写进日志再删除，
// 避免陈旧快照在之后的某次回滚里把旧地址接到不该接的网络。
func (u *Updater) discardNetworkStash(name string) {
	if u.store == nil {
		return
	}
	if payload, ok, err := u.store.LoadNetworkStash(name); err == nil && ok {
		log.Printf("network stash for %q dropped without restore: %s", name, payload)
	}
	u.clearNetworkStash(name)
}

func (u *Updater) clearNetworkStash(name string) {
	if u.store == nil {
		return
	}
	if err := u.store.ClearNetworkStash(name); err != nil {
		log.Printf("clear network stash for %q: %v", name, err)
	}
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
// 静态 IP 也一并保留：重建前旧容器已按快照断网，地址可安全复用。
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
		if ep.IPAMConfig != nil {
			// 只有显式固定的地址才会出现在这里；快照已在 detach 时落库并断开。
			ipam := map[string]any{}
			if ep.IPAMConfig.IPv4Address != "" {
				ipam["IPv4Address"] = ep.IPAMConfig.IPv4Address
			}
			if ep.IPAMConfig.IPv6Address != "" {
				ipam["IPv6Address"] = ep.IPAMConfig.IPv6Address
			}
			if len(ep.IPAMConfig.LinkLocalIPs) > 0 {
				ipam["LinkLocalIPs"] = ep.IPAMConfig.LinkLocalIPs
			}
			if len(ipam) > 0 {
				m["IPAMConfig"] = ipam
			}
		}
		if ep.MacAddress != "" {
			// 端点 MAC 通常是按静态 IP 推导出来的，跟随地址一起还原。
			m["MacAddress"] = ep.MacAddress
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

// upgradeOwnerLabel 标在新容器上，记录「它替换的是哪个旧容器 ID」。
// 按名字补偿删除前必须验证这个标记，否则更新窗口里人手创建的同类名容器会被误删。
const upgradeOwnerLabel = "io.vigil.upgrade.original-id"

func setUpgradeOwnerLabel(cfg map[string]any, oldID string) {
	if cfg == nil || oldID == "" {
		return
	}
	labels, ok := cfg["Labels"].(map[string]any)
	if !ok || labels == nil {
		labels = map[string]any{}
	}
	labels[upgradeOwnerLabel] = oldID
	cfg["Labels"] = labels
}

func ownedByUpgrade(labels map[string]string, oldID string) bool {
	return oldID != "" && labels[upgradeOwnerLabel] == oldID
}

// removeOrphanByName 处理「创建请求已生效但响应丢失」：删除占着原名的非旧容器。
// 只删带本次重建标记的容器：名字可能是人手创建的，删掉就是数据事故。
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
		if !ownedByUpgrade(c.Labels, oldID) {
			log.Printf("refuse to remove container %q (%s): not created by this rebuild for %s", name, c.ID, oldID)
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
