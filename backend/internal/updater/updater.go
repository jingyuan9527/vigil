package updater

import (
	"context"
	"fmt"
	"log"
	"os"
	"runtime/debug"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"vigil/internal/config"
	"vigil/internal/docker"
	"vigil/internal/models"
	"vigil/internal/notification"
	"vigil/internal/registry"
	"vigil/internal/store"
)

const (
	pullTimeout        = 20 * time.Minute
	staleRunningAfter  = time.Minute
	maxHistoryRetained = 500
	// 失败原因要放下「阶段 + 降级说明 + 最近日志片段 + 备份容器名」。
	maxErrorRunes = 800
	// 备份容器名 = 原名 + "-vigil-old-" + 纳秒时间戳；Docker 名称上限 128，
	// 原名过长时截断会让启动对账还原出错误的名字，因此直接跳过这类容器。
	maxBackupBaseLen = 90
)

// 内部跳过原因码。安全检查拒绝重建时用它写一条 skipped 历史，
// 让页面能直接说明「为什么勾了自动更新却没有更新」，而不是只留在日志里。
const (
	skipNotRunning          = "not-running"
	skipNameTooLong         = "name-too-long"
	skipDigestPinned        = "digest-pinned"
	skipRegistryUnavailable = "registry-unavailable"
)

// SkipReasonText 把内部跳过原因翻译成可直接展示的中文。
func SkipReasonText(reason string) string {
	switch reason {
	case "":
		return ""
	case skipNotRunning:
		return "容器未运行，自动更新只重建运行中的容器"
	case skipNameTooLong:
		return fmt.Sprintf("容器名超过 %d 个字符，无法生成备份名", maxBackupBaseLen)
	case skipDigestPinned:
		return "镜像引用固定到 digest，重建后无法跟踪新版本"
	case skipRegistryUnavailable:
		return "注册表客户端不可用"
	}
	switch {
	case strings.HasPrefix(reason, "AutoRemove"):
		return "容器设置了 AutoRemove=true，重建后无法回滚"
	case strings.Contains(reason, "cannot be recreated safely"):
		return "容器共享了其它容器的网络/进程/IPC 命名空间，重建后无法还原"
	}
	return reason
}

// Updater 执行容器级自动更新：只处理目标列表中 mode=auto 的容器。
// 串行执行，单个容器失败只记录历史并继续，不阻断扫描。
type Updater struct {
	docker     *docker.Client
	store      *store.Store
	settings   *config.LiveSettings
	reg        atomic.Pointer[registry.Client]
	dispatcher *notification.Dispatcher
	running    atomic.Bool
	selfID     string
}

// New 构造更新器；reg 可后续通过 SetRegistry 热替换（与 scanner 保持同源设置）。
func New(dcli *docker.Client, st *store.Store, settings *config.LiveSettings, reg *registry.Client, dispatcher *notification.Dispatcher) *Updater {
	u := &Updater{
		docker:     dcli,
		store:      st,
		settings:   settings,
		dispatcher: dispatcher,
		selfID:     detectSelfID(),
	}
	u.reg.Store(reg)
	return u
}

// SetRegistry 在设置页修改注册表后热替换客户端。
func (u *Updater) SetRegistry(reg *registry.Client) { u.reg.Store(reg) }

// IsRunning 报告是否已有自动更新在跑（供 API 提前返回 409）。
func (u *Updater) IsRunning() bool { return u.running.Load() }

// IsSelf 判断容器是否为 Vigil 自身（HOSTNAME 通常是容器短 ID）。
// 只允许「容器 ID 以自身 ID 为前缀」这一个方向：反向前缀会让任意短字符串
// 都被当成自身，反而在自识别错误时给出虚假的安全感。
func (u *Updater) IsSelf(id string) bool {
	if u.selfID == "" || id == "" || len(u.selfID) < 12 {
		return false
	}
	return id == u.selfID || strings.HasPrefix(id, u.selfID)
}

// SelfID 返回识别到的自身容器 ID 前缀；供页面标注。
func (u *Updater) SelfID() string { return u.selfID }

// Run 执行一轮自动更新。返回是否真正启动。
func (u *Updater) Run(ctx context.Context) bool {
	if u.docker == nil || u.store == nil {
		return false
	}
	if !u.running.CompareAndSwap(false, true) {
		log.Printf("container auto-update requested while already running, skipping")
		return false
	}
	defer u.running.Store(false)
	u.ReapStale()
	u.trimHistory()
	if !u.CanManage() {
		// fail-closed：无法确认哪个容器是自己时，宁可不更新，也不能把自己停掉。
		log.Printf("self container id undetected; auto-update disabled to avoid self-rebuild")
		return true
	}

	targets, err := u.store.ListContainerTargets()
	if err != nil {
		log.Printf("list container targets: %v", err)
		return false
	}
	auto := make([]models.ContainerTarget, 0, len(targets))
	for _, t := range targets {
		if t.Mode == models.ContainerModeAuto {
			auto = append(auto, t)
		}
	}
	if len(auto) == 0 {
		return true
	}
	sort.Slice(auto, func(i, j int) bool { return auto[i].Name < auto[j].Name })

	containers, err := u.docker.ListContainers(ctx, true)
	if err != nil {
		log.Printf("auto-update list containers: %v", err)
		return false
	}
	byName := make(map[string]docker.ContainerSummary, len(containers))
	for _, c := range containers {
		if c.Name != "" {
			byName[c.Name] = c
		}
	}

	log.Printf("container auto-update: %d target(s)", len(auto))
	for _, t := range auto {
		if ctx.Err() != nil {
			log.Printf("container auto-update canceled before %q: %v", t.Name, ctx.Err())
			break
		}
		c, ok := byName[t.Name]
		if !ok {
			log.Printf("container target %q no longer exists, skipping", t.Name)
			continue
		}
		_ = u.updateOne(ctx, c, "", false)
	}

	return true
}

func (u *Updater) trimHistory() {
	if u.store == nil {
		return
	}
	if n, err := u.store.TrimContainerUpdates(maxHistoryRetained); err == nil && n > 0 {
		log.Printf("trimmed %d container update record(s) (keep latest %d)", n, maxHistoryRetained)
	}
}

// ReapStale 回收进程重启后遗留的 running 历史；启动首扫/强制扫描不会调用 Run，
// 因此在进程启动与手动更新入口都显式执行一次。
func (u *Updater) ReapStale() {
	if u.store == nil {
		return
	}
	if n, err := u.store.FailStaleContainerUpdates(staleRunningAfter); err != nil {
		log.Printf("mark stale container updates failed: %v", err)
	} else if n > 0 {
		log.Printf("marked %d interrupted container update(s) as failed", n)
	}
}

// ReconcileOrphans 在启动时恢复「stop/rename 后进程退出」留下的备份容器。
// 命名约定：<原名>-vigil-old-<纳秒时间戳>。
// 若原名容器正在运行，说明新容器已接管，仅告警保留备份；否则删除失败的占名容器，
// 把备份改回原名并启动，写一条 rolled-back 历史。
func (u *Updater) ReconcileOrphans(ctx context.Context) {
	if u.docker == nil || u.store == nil {
		return
	}
	// 顺序很重要：必须先对账、后回收陈旧 running 行。ReapStale 会把超过 1 分钟的
	// running 标记为 failed，若先执行，HasRunningContainerUpdate 永远为 false，
	// 进程在 stop/rename 后崩溃的容器就再也不会被恢复。
	defer u.ReapStale()
	containers, err := u.docker.ListContainers(ctx, true)
	if err != nil {
		log.Printf("reconcile orphans: list containers: %v", err)
		return
	}
	byName := make(map[string]docker.ContainerSummary, len(containers))
	for _, c := range containers {
		byName[c.Name] = c
	}
	for _, backup := range containers {
		original, ok := splitBackupName(backup.Name)
		if !ok {
			continue
		}
		// 只有当历史里还有该容器未完成的更新（进程在更新中途退出）时才允许介入。
		// 成功更新后备份容器删除失败、用户随后手动停止新容器时，若在此强删新容器
		// 并复活旧镜像，等于静默撤销一次更新，风险高于保留备份。
		interrupted, herr := u.store.HasRunningContainerUpdate(original)
		if herr != nil {
			log.Printf("reconcile orphans: check interrupted update for %q: %v", original, herr)
			continue
		}
		if !interrupted {
			log.Printf("reconcile orphans: backup %q for %q has no interrupted update record; leaving for manual cleanup", backup.Name, original)
			continue
		}
		target, exists := byName[original]
		if exists && target.State == "running" {
			log.Printf("reconcile orphans: %q is running; backup %q left for manual cleanup", original, backup.Name)
			// 备份容器的静态 IP 仍处于断开状态；快照不再自动使用，但把内容打到日志里
			// 便于人工按原地址重接（否则这份信息就此丢失）。
			u.discardNetworkStash(original)
			continue
		}
		if exists {
			// 这是上一次更新创建但未能启动的新容器，占着原名，必须先移除。
			// 只删带本次升级标记（label 指向备份容器 ID）的容器：名字可能是人手重
			// 新创建的，删掉就是数据事故。
			if !ownedByUpgrade(target.Labels, backup.ID) {
				log.Printf("reconcile orphans: refuse to remove %q (%s): not created by this update; backup %q left for manual cleanup",
					original, target.ID, backup.Name)
				continue
			}
			if err := u.docker.RemoveContainer(ctx, target.ID, true); err != nil {
				log.Printf("reconcile orphans: remove failed new container %q (%s): %v", original, target.ID, err)
				continue
			}
		}
		// 新容器（占着同一地址）已删除，按快照把旧容器接回原网络与地址。
		if warning := u.restoreContainerNetworks(ctx, backup.ID, original); warning != "" {
			log.Printf("reconcile orphans: %q %s", original, warning)
		}
		if err := u.docker.RenameContainer(ctx, backup.ID, original); err != nil {
			log.Printf("reconcile orphans: rename %q to %q: %v", backup.Name, original, err)
			continue
		}
		if err := u.docker.StartContainer(ctx, backup.ID); err != nil {
			log.Printf("reconcile orphans: start %q: %v", original, err)
			continue
		}
		log.Printf("reconcile orphans: restored %q from interrupted update (backup %s)", original, backup.Name)

		if n, cerr := u.store.FinishRunningContainerUpdates(original, models.ContainerUpdateRolledBack,
			"启动对账：已恢复中断更新前的旧容器"); cerr != nil {
			log.Printf("reconcile orphans: close interrupted update record for %q: %v", original, cerr)
		} else if n == 0 {
			log.Printf("reconcile orphans: restored %q but found no running history row to close", original)
		}
		u.dispatcher.Fanout(
			notification.ContainerUpdateFailedMessage(original, backup.Image, "reconcile",
				"Vigil 启动时发现中断的更新，已恢复旧容器", notification.RollbackDone),
			"container-update-failed", original)
	}
}

// splitBackupName 解析 <name>-vigil-old-<digits>，用于启动对账。
func splitBackupName(name string) (string, bool) {
	const marker = "-vigil-old-"
	i := strings.LastIndex(name, marker)
	if i <= 0 {
		return "", false
	}
	suffix := name[i+len(marker):]
	if suffix == "" {
		return "", false
	}
	for _, r := range suffix {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	return name[:i], true
}

// CanManage 报告是否能可靠识别自身容器；识别失败时采用 fail-closed，禁用自动更新。
func (u *Updater) CanManage() bool { return u.selfID != "" }

// UpdateOne 手动更新单个容器（绕过目标模式的 auto 限制，但仍要求容器存在）。
// 同步执行，供测试与需要等待结果的调用方使用。
func (u *Updater) UpdateOne(ctx context.Context, name string) bool {
	return u.UpdateOneWithImage(ctx, name, "")
}

// UpdateOneWithImage 同 UpdateOne，但允许指定目标镜像引用（如 nginx:1.27）。
// imageRef 为空时沿用容器当前引用，行为与自动更新一致。
func (u *Updater) UpdateOneWithImage(ctx context.Context, name, imageRef string) bool {
	return u.updateOneWithImage(ctx, name, imageRef, false)
}

// UpdateOneWithImageForce 同 UpdateOneWithImage；force=true 时跳过「本地已是最新」
// 与「拉取后镜像未变化」两道短路，无条件拉取并重建（同步执行，供测试使用）。
func (u *Updater) UpdateOneWithImageForce(ctx context.Context, name, imageRef string, force bool) bool {
	return u.updateOneWithImage(ctx, name, imageRef, force)
}

func (u *Updater) updateOneWithImage(ctx context.Context, name, imageRef string, force bool) bool {
	if u.docker == nil || u.store == nil {
		return false
	}
	if !u.running.CompareAndSwap(false, true) {
		return false
	}
	defer u.running.Store(false)
	u.ReapStale()
	return u.runByName(ctx, name, imageRef, force)
}

// StartOne 先抢占单飞锁，再异步执行手动更新；返回 false 表示已有任务在跑。
// API 用它避免「已返回 202，但 goroutine 里抢锁失败静默不执行」。
func (u *Updater) StartOne(ctx context.Context, name string) bool {
	return u.StartOneWithImage(ctx, name, "")
}

// StartOneWithImage 同 StartOne，但可指定目标镜像引用；用于「更新到指定 tag」。
func (u *Updater) StartOneWithImage(ctx context.Context, name, imageRef string) bool {
	return u.startOneWithImage(ctx, name, imageRef, false)
}

// StartOneWithImageForce 同 StartOneWithImage，force=true 时强制拉取并重建：
// 即使本地摘要已与远端一致、即使拉取后镜像未变化，也照常走完 pull + rebuild。
func (u *Updater) StartOneWithImageForce(ctx context.Context, name, imageRef string, force bool) bool {
	return u.startOneWithImage(ctx, name, imageRef, force)
}

func (u *Updater) startOneWithImage(ctx context.Context, name, imageRef string, force bool) bool {
	if u.docker == nil || u.store == nil {
		return false
	}
	if !u.running.CompareAndSwap(false, true) {
		return false
	}
	go func() {
		defer u.running.Store(false)
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("manual container update panic: %v\n%s", rec, debug.Stack())
			}
		}()
		u.ReapStale()
		u.runByName(ctx, name, imageRef, force)
	}()
	return true
}

func (u *Updater) runByName(ctx context.Context, name, imageRef string, force bool) bool {
	defer u.trimHistory()
	containers, err := u.docker.ListContainers(ctx, true)
	if err != nil {
		log.Printf("manual update %q list containers: %v", name, err)
		return false
	}
	for _, c := range containers {
		if c.Name == name {
			_ = u.updateOne(ctx, c, imageRef, force)
			return true
		}
	}
	log.Printf("manual update target %q not found", name)
	return false
}

// updateOne 完成一个容器的「检查 → 拉取 → 重建」流程。
// imageRefOverride 非空表示用户显式指定了目标引用：跳过远端摘要比对，
// 直接以该引用拉取并重建，重建后容器的镜像引用即为该值。
// force 为真时忽略一切「无变化」判定（本地摘要已是最新、拉取后镜像未变），
// 无条件拉取并重建，用于怀疑本地镜像损坏或需要强制刷新的场景。
// 返回错误仅用于日志/测试；Run 会继续处理后续容器。
func (u *Updater) updateOne(ctx context.Context, c docker.ContainerSummary, imageRefOverride string, force bool) error {
	if !u.CanManage() {
		// 全局 fail-closed：手动更新入口已返回 503，这里只留日志，不写单容器记录。
		log.Printf("skip container %q: self container id undetected", c.Name)
		return nil
	}
	if c.State != "running" {
		log.Printf("container %q is %s, auto-update only supports running containers", c.Name, c.State)
		u.recordSkip(c, c.Image, skipNotRunning)
		return nil
	}
	if u.IsSelf(c.ID) {
		log.Printf("skip self container %q (%s)", c.Name, c.ID)
		return nil
	}
	if len(c.Name) > maxBackupBaseLen {
		log.Printf("skip container %q: name too long to rename as update backup", c.Name)
		u.recordSkip(c, c.Image, skipNameTooLong)
		return nil
	}

	insp, err := u.docker.InspectContainer(ctx, c.ID)
	if err != nil {
		log.Printf("inspect container %q: %v", c.Name, err)
		return err
	}
	cfg, err := decodeObject(insp.Config)
	if err != nil {
		log.Printf("decode container %q config: %v", c.Name, err)
		return err
	}
	hostCfg, err := decodeObject(insp.HostConfig)
	if err != nil {
		log.Printf("decode container %q host config: %v", c.Name, err)
		return err
	}
	if reason := unsafeContainerReason(hostCfg); reason != "" {
		log.Printf("skip container %q: %s", c.Name, reason)
		u.recordSkip(c, stringValue(cfg["Image"]), reason)
		return nil
	}

	imageRef := stringValue(cfg["Image"])
	pinned := imageRefOverride != ""
	if pinned {
		// 用户显式指定目标引用：以用户意图为准，重建后的容器改用该引用。
		imageRef = imageRefOverride
		cfg["Image"] = imageRef
	} else if imageRef == "" {
		imageRef = c.Image
	}
	if imageRef == "" || (!pinned && isDigestRef(imageRef)) {
		log.Printf("skip container %q: image reference %q is empty or digest-pinned", c.Name, imageRef)
		u.recordSkip(c, imageRef, skipDigestPinned)
		return nil
	}
	// 指定引用时无需注册表：拉取的 tag 本身就是目标，摘要一致性由 Docker 保证。
	remote := ""
	if !pinned {
		reg := u.reg.Load()
		if reg == nil {
			log.Printf("skip container %q: registry client unavailable", c.Name)
			u.recordSkip(c, imageRef, skipRegistryUnavailable)
			return nil
		}
		var err error
		remote, err = reg.ManifestDigest(ctx, registry.ParseRef(imageRef))
		if err != nil {
			// 检查阶段容器未被改动，不推送高优先级告警，避免 registry 故障时每周期刷屏。
			u.recordFailure(c, imageRef, insp.Image, "check", err, notification.RollbackNone, false, "", "")
			return err
		}
		if remote == "" {
			err = fmt.Errorf("registry returned empty digest")
			u.recordFailure(c, imageRef, insp.Image, "check", err, notification.RollbackNone, false, "", "")
			return err
		}
	}

	local, ierr := u.docker.InspectImage(ctx, imageRef)
	if ierr != nil {
		log.Printf("inspect local image %q for container %q: %v", imageRef, c.Name, ierr)
		local = &docker.ImageInspect{}
	}
	localDigest, localSet := digestInfo(local.RepoDigests)
	if !force && !pinned && localSet[normalizeDigest(remote)] {
		return nil
	}

	log.Printf("container %q image %s is stale (local=%q remote=%q, force=%v)", c.Name, imageRef, localDigest, remote, force)
	updateID, err := u.store.CreateContainerUpdate(&models.ContainerUpdate{
		ContainerName: c.Name,
		ImageRef:      imageRef,
		OldDigest:     localDigest,
		OldImageID:    insp.Image,
		Status:        models.ContainerUpdateRunning,
		StartedAt:     time.Now().UTC(),
	})
	if err != nil {
		log.Printf("create container update record for %q: %v", c.Name, err)
		return err
	}

	pullCtx, cancel := context.WithTimeout(ctx, pullTimeout)
	pullErr := u.docker.PullImage(pullCtx, imageRef)
	cancel()
	if pullErr != nil {
		u.finishFailure(updateID, c.Name, imageRef, "pull", pullErr, notification.RollbackNone, true, "", "")
		return pullErr
	}

	newLocal, err := u.docker.InspectImage(ctx, imageRef)
	if err != nil {
		u.finishFailure(updateID, c.Name, imageRef, "pull", fmt.Errorf("inspect pulled image: %w", err), notification.RollbackNone, true, "", "")
		return err
	}
	newDigest := firstDigest(newLocal.RepoDigests)
	newImageID := newLocal.ID
	if newImageID == "" {
		newImageID = c.ImageID
	}
	if newImageID == "" {
		newImageID = insp.Image
	}
	// 强制模式下即使镜像没变也继续重建：用户显式要求跳过「无变化」判定。
	if !force && (newImageID == "" || newImageID == insp.Image) {
		_ = u.store.FinishContainerUpdate(updateID, models.ContainerUpdateSkipped, "镜像未变化", newDigest, newImageID)
		return nil
	}
	if !pinned && (newDigest == "" || !digestInfoSet(newLocal.RepoDigests)[normalizeDigest(remote)]) {
		// 拉取结果与 registry 判定不一致：可能是镜像代理滞后或供应链替换，不能继续重建。
		err := fmt.Errorf("pulled image digest %q does not match registry %q", newDigest, remote)
		u.finishFailure(updateID, c.Name, imageRef, "verify", err, notification.RollbackNone, true, newDigest, newImageID)
		return err
	}

	outcome := u.rebuild(ctx, c, insp, cfg, hostCfg, newImageID)
	if outcome.err != nil {
		status := models.ContainerUpdateFailed
		rollback := notification.RollbackNone
		if outcome.rollbackAttempted {
			if outcome.rolledBack {
				status = models.ContainerUpdateRolledBack
				rollback = notification.RollbackDone
			} else {
				rollback = notification.RollbackFailed
			}
		}
		errMsg := notification.RedactError(fmt.Errorf("%s: %w", outcome.stage, outcome.err))
		if outcome.warning != "" {
			errMsg += "；" + outcome.warning
		}
		if outcome.logs != "" {
			errMsg += "；最近日志：" + outcome.logs
		}
		if outcome.rollbackAttempted && !outcome.rolledBack {
			errMsg += "；回滚未完成，请人工检查旧容器"
		}
		if outcome.backup != "" {
			errMsg += fmt.Sprintf("（备份容器: %s）", outcome.backup)
		}
		errMsg = truncate(notification.RedactText(errMsg), maxErrorRunes)
		_ = u.store.FinishContainerUpdate(updateID, status, errMsg, newDigest, newImageID)
		u.dispatcher.Fanout(
			notification.ContainerUpdateFailedMessage(c.Name, imageRef, outcome.stage, errMsg, rollback),
			"container-update-failed", c.Name)
		return outcome.err
	}

	_ = u.store.FinishContainerUpdate(updateID, models.ContainerUpdateSuccess, "", newDigest, newImageID)
	if newImageID != insp.Image {
		// 强制重建时新旧镜像相同，此时不能清理：新容器仍在使用它。
		u.cleanupOldImage(ctx, imageRef, insp.Image)
	}
	u.dispatcher.Fanout(notification.ContainerUpdatedMessage(c.Name, imageRef, localDigest, newDigest),
		"container-update", c.Name)
	log.Printf("container %q updated: image=%s old=%s new=%s", c.Name, imageRef, insp.Image, newImageID)
	return nil
}

// recordSkip 为「安全检查拒绝重建」写一条 skipped 历史，说明为什么没有更新。
// 此前这些分支只写日志：用户勾了自动更新却什么都看不到，只能翻容器日志。
// 同一容器当天同一原因只保留一条，避免每日扫描把历史表刷满。
func (u *Updater) recordSkip(c docker.ContainerSummary, imageRef, reason string) {
	if u.store == nil || reason == "" {
		return
	}
	text := SkipReasonText(reason)
	if u.skipRecordedToday(c.Name, text) {
		return
	}
	id, err := u.store.CreateContainerUpdate(&models.ContainerUpdate{
		ContainerName: c.Name,
		ImageRef:      imageRef,
		OldImageID:    c.ImageID,
		Status:        models.ContainerUpdateRunning,
		StartedAt:     time.Now().UTC(),
	})
	if err != nil {
		log.Printf("create skip record for %q: %v", c.Name, err)
		return
	}
	_ = u.store.FinishContainerUpdate(id, models.ContainerUpdateSkipped, text, "", "")
}

// skipRecordedToday 报告该容器今天是否已因同一原因被跳过，用于去重。
func (u *Updater) skipRecordedToday(name, text string) bool {
	latest, err := u.store.LatestContainerUpdateByName()
	if err != nil {
		return false
	}
	prev, ok := latest[name]
	if !ok || prev.Status != models.ContainerUpdateSkipped || prev.Error != text {
		return false
	}
	started := prev.StartedAt.UTC()
	now := time.Now().UTC()
	return started.Year() == now.Year() && started.YearDay() == now.YearDay()
}

// SkipReason 同步预检容器能否安全自动重建，返回内部原因码（空表示可以重建）。
// 供 API 在返回 202 之前直接拒绝并给出可读原因，避免「点了更新却毫无反应」。
func (u *Updater) SkipReason(ctx context.Context, c docker.ContainerSummary) (string, error) {
	if u.docker == nil {
		return "", nil
	}
	if len(c.Name) > maxBackupBaseLen {
		return skipNameTooLong, nil
	}
	insp, err := u.docker.InspectContainer(ctx, c.ID)
	if err != nil {
		return "", err
	}
	cfg, err := decodeObject(insp.Config)
	if err != nil {
		return "", err
	}
	hostCfg, err := decodeObject(insp.HostConfig)
	if err != nil {
		return "", err
	}
	if reason := unsafeContainerReason(hostCfg); reason != "" {
		return reason, nil
	}
	imageRef := stringValue(cfg["Image"])
	if imageRef == "" {
		imageRef = c.Image
	}
	if imageRef == "" || isDigestRef(imageRef) {
		return skipDigestPinned, nil
	}
	return "", nil
}

// recordFailure 在尚未进入拉取阶段时记录一条失败历史（如 registry 不可达）。
// notify=false 用于「检查阶段」：只留痕不推送，避免每周期刷屏。
func (u *Updater) recordFailure(c docker.ContainerSummary, imageRef, oldImageID, stage string, cause error, rollback string, notify bool, newDigest, newImageID string) {
	id, err := u.store.CreateContainerUpdate(&models.ContainerUpdate{
		ContainerName: c.Name,
		ImageRef:      imageRef,
		OldImageID:    oldImageID,
		Status:        models.ContainerUpdateRunning,
		StartedAt:     time.Now().UTC(),
	})
	if err != nil {
		log.Printf("create container failure record for %q: %v", c.Name, err)
		return
	}
	u.finishFailure(id, c.Name, imageRef, stage, cause, rollback, notify, newDigest, newImageID)
}

func (u *Updater) finishFailure(id int64, name, imageRef, stage string, cause error, rollback string, notify bool, newDigest, newImageID string) {
	errMsg := truncate(notification.RedactError(fmt.Errorf("%s: %w", stage, cause)), maxErrorRunes)
	status := models.ContainerUpdateFailed
	if rollback == notification.RollbackDone {
		status = models.ContainerUpdateRolledBack
	}
	_ = u.store.FinishContainerUpdate(id, status, errMsg, newDigest, newImageID)
	if !notify {
		return
	}
	u.dispatcher.Fanout(
		notification.ContainerUpdateFailedMessage(name, imageRef, stage, errMsg, rollback),
		"container-update-failed", name)
}

// cleanupOldImage 按全局开关删除被替换的旧镜像；只删没有其它 tag 的镜像。
func (u *Updater) cleanupOldImage(ctx context.Context, imageRef, oldImageID string) {
	if oldImageID == "" || u.settings == nil || !u.settings.Snapshot().AutoUpdateCleanup {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	insp, err := u.docker.InspectImage(cctx, oldImageID)
	if err != nil {
		log.Printf("inspect old image %s for cleanup: %v", oldImageID, err)
		return
	}
	for _, tag := range insp.RepoTags {
		if tag != imageRef {
			log.Printf("keep old image %s: still referenced by tag %q", oldImageID, tag)
			return
		}
	}
	if err := u.docker.RemoveImage(cctx, oldImageID, false); err != nil {
		log.Printf("remove old image %s: %v", oldImageID, err)
	}
}

func unsafeContainerReason(host map[string]any) string {
	if boolValue(host["AutoRemove"]) {
		return "AutoRemove=true cannot be rolled back safely"
	}
	for _, key := range []string{"NetworkMode", "PidMode", "IpcMode", "UTSMode", "UsernsMode"} {
		v := stringValue(host[key])
		if strings.HasPrefix(v, "container:") || strings.HasPrefix(v, "service:") {
			return key + "=" + v + " cannot be recreated safely"
		}
	}
	// 网络端点不在这里跳过：rebuild 会先把旧容器从所有非默认网络断开以释放地址，
	// 再用同一端点配置重建，快照落库以支持崩溃恢复（见 detachContainerNetworks）。
	return ""
}

func isDigestRef(ref string) bool {
	ref = strings.TrimSpace(ref)
	return strings.HasPrefix(ref, "sha256:") || strings.Contains(ref, "@sha256:")
}

func digestInfo(repoDigests []string) (string, map[string]bool) {
	set := digestInfoSet(repoDigests)
	for _, d := range repoDigests {
		if n := normalizeDigest(d); n != "" {
			return n, set
		}
	}
	return "", set
}

func digestInfoSet(repoDigests []string) map[string]bool {
	set := make(map[string]bool, len(repoDigests))
	for _, d := range repoDigests {
		if n := normalizeDigest(d); n != "" {
			set[n] = true
		}
	}
	return set
}

func firstDigest(repoDigests []string) string {
	d, _ := digestInfo(repoDigests)
	return d
}

func normalizeDigest(d string) string {
	d = strings.TrimSpace(d)
	if i := strings.Index(d, "@"); i >= 0 {
		d = d[i+1:]
	}
	return strings.TrimPrefix(d, "sha256:")
}

// detectSelfID 优先从 cgroup 提取容器 ID（自定义 hostname 时仍可靠），
// 再回退到 HOSTNAME/os.Hostname；只接受 12/64 位十六进制，避免把机器名当容器 ID。
func detectSelfID() string {
	if b, err := os.ReadFile("/proc/self/cgroup"); err == nil {
		if id := findContainerID(string(b)); id != "" {
			return id
		}
	}
	if b, err := os.ReadFile("/proc/1/cpuset"); err == nil {
		if id := findContainerID(string(b)); id != "" {
			return id
		}
	}
	// 不再从 /proc/self/mountinfo 猜测容器 ID：overlay2 的 upperdir 是镜像层 ID，
	// 与容器 ID 无关，误判会得到「CanManage=true 但永远匹配不到自己」的危险状态。
	for _, h := range []string{os.Getenv("HOSTNAME")} {
		h = strings.TrimSpace(h)
		if looksLikeContainerID(h) {
			return h
		}
	}
	if h, err := os.Hostname(); err == nil && looksLikeContainerID(strings.TrimSpace(h)) {
		return strings.TrimSpace(h)
	}
	return ""
}

// findContainerID 只接受 64 位十六进制，避免把 cgroup/mountinfo 里的 12 位
// 十六进制片段（如 UUID 尾段）误判为容器 ID。
func findContainerID(s string) string {
	for _, field := range strings.FieldsFunc(s, func(r rune) bool {
		return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f')
	}) {
		if len(field) == 64 {
			return field
		}
	}
	return ""
}

func looksLikeContainerID(s string) bool {
	if len(s) != 12 && len(s) != 64 {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

func truncate(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}
