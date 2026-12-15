package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"vigil/internal/docker"
	"vigil/internal/models"
	"vigil/internal/updater"
)

var containerNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

// 镜像引用：允许 registry:port/repo:tag 与 @sha256 摘要，拒绝空白与控制字符。
// 具体合法性最终由 Docker 校验，这里只挡住明显非法的输入。
var imageRefPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._\-/:@]*$`)

const (
	maxContainerTargets = 200
	maxContainerNameLen = 128
	maxImageRefLen      = 255
)

// handleContainers 返回 Docker 实时容器、已保存目标、最近更新记录的合并视图。
// Docker 不可达时仍返回 200 + docker_available=false，页面可以保留已保存目标。
func (a *api) handleContainers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	targets, err := a.store.ListContainerTargets()
	if err != nil {
		serverError(w, r, err)
		return
	}
	targetMap := make(map[string]models.ContainerTarget, len(targets))
	for _, t := range targets {
		targetMap[t.Name] = t
	}
	latest, err := a.store.LatestContainerUpdateByName()
	if err != nil {
		log.Printf("api %s %s: latest container updates: %v", r.Method, r.URL.Path, err)
		latest = map[string]models.ContainerUpdate{}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	dockerAvailable := false
	var containers []docker.ContainerSummary
	if a.docker != nil {
		if err := a.docker.Ping(ctx); err != nil {
			log.Printf("api %s %s: docker ping: %v", r.Method, r.URL.Path, err)
		} else {
			dockerAvailable = true
			containers, err = a.docker.ListContainers(ctx, true)
			if err != nil {
				log.Printf("api %s %s: list containers: %v", r.Method, r.URL.Path, err)
				dockerAvailable = false
			}
		}
	}

	imageStatus := map[string]string{}
	if imgs, ierr := a.store.ListImages(""); ierr == nil {
		for _, img := range imgs {
			imageStatus[img.Reference] = string(img.Status)
		}
	}

	infos := make([]models.ContainerInfo, 0, len(containers)+len(targets))
	seen := make(map[string]bool, len(containers))
	for _, c := range containers {
		if c.Name == "" {
			continue
		}
		info := models.ContainerInfo{
			Name: c.Name, ID: c.ID, Image: c.Image, State: c.State, Status: c.Status,
		}
		if t, ok := targetMap[c.Name]; ok {
			info.Target = true
			info.Mode = t.Mode
		}
		if a.updater != nil {
			info.Self = a.updater.IsSelf(c.ID)
		}
		info.ImageStatus = imageStatus[c.Image]
		infos = append(infos, info)
		seen[c.Name] = true
	}

	// 已配置但当前不存在/已停止且未被 Docker 列出的目标保留在页面上，避免配置消失。
	for name, t := range targetMap {
		if seen[name] {
			continue
		}
		infos = append(infos, models.ContainerInfo{
			Name: name, State: "missing", Target: true, Mode: t.Mode,
		})
	}
	for i := range infos {
		if u, ok := latest[infos[i].Name]; ok {
			uu := u
			infos[i].LastUpdate = &uu
		}
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].Name < infos[j].Name })

	self := ""
	if a.updater != nil {
		self = a.updater.SelfID()
	}
	updating := a.updater != nil && a.updater.IsRunning()
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"docker_available": dockerAvailable,
		"self_container":   self,
		"updating":         updating,
		"containers":       infos,
	})
}

// handleContainerAction 处理 /api/containers/targets（PUT）与 /api/containers/{name}/update（POST）。
func (a *api) handleContainerAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/containers/"), "/")
	if rest == "targets" {
		a.handleContainerTargets(w, r)
		return
	}
	if strings.HasSuffix(rest, "/update") {
		rawName := strings.TrimSuffix(rest, "/update")
		name, err := url.PathUnescape(rawName)
		if err != nil || name == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid container name"})
			return
		}
		a.handleContainerUpdate(w, r, name)
		return
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
}

func (a *api) handleContainerTargets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		methodNotAllowed(w)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	var body struct {
		Targets []struct {
			Name string `json:"name"`
			Mode string `json:"mode"`
		} `json:"targets"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	if len(body.Targets) > maxContainerTargets {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "容器目标不能超过 200 个"})
		return
	}

	if a.updater != nil && !a.updater.CanManage() {
		// 无法识别自身容器时禁止保存 auto 目标；notify 目标仍可保存。
		for _, item := range body.Targets {
			if strings.TrimSpace(item.Mode) == string(models.ContainerModeAuto) {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "无法识别 Vigil 自身容器，已禁用自动更新"})
				return
			}
		}
	}
	seen := make(map[string]bool, len(body.Targets))
	targets := make([]models.ContainerTarget, 0, len(body.Targets))
	for _, item := range body.Targets {
		name := strings.TrimSpace(item.Name)
		if name == "" || len(name) > maxContainerNameLen || !containerNamePattern.MatchString(name) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "容器名不合法: " + name})
			return
		}
		if seen[name] {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "容器名重复: " + name})
			return
		}
		seen[name] = true
		mode := models.ContainerMode(strings.TrimSpace(item.Mode))
		if mode == "" {
			mode = models.ContainerModeNotify
		}
		if mode != models.ContainerModeNotify && mode != models.ContainerModeAuto {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "更新模式仅支持 notify / auto"})
			return
		}
		targets = append(targets, models.ContainerTarget{Name: name, Mode: mode})
	}
	if err := a.store.ReplaceContainerTargets(targets); err != nil {
		serverError(w, r, err)
		return
	}
	saved, err := a.store.ListContainerTargets()
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"targets": saved, "count": len(saved)})
}

func (a *api) handleContainerUpdate(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if len(name) > maxContainerNameLen || !containerNamePattern.MatchString(name) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "容器名不合法"})
		return
	}
	if a.docker == nil || a.updater == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "容器更新能力未启用"})
		return
	}
	if !a.updater.CanManage() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "无法识别 Vigil 自身容器，已禁用自动更新"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if err := a.docker.Ping(ctx); err != nil {
		log.Printf("api %s %s: docker unavailable: %v", r.Method, r.URL.Path, err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Docker 不可达"})
		return
	}
	if a.updater.IsRunning() || (a.cycle != nil && a.cycle.IsRunning()) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "已有更新或扫描在进行中"})
		return
	}
	// 请求体可选：{"image":"nginx:1.27","force_pull":true}。
	// image 指定目标引用；force_pull 强制跳过「已是最新」判定，重新拉取并重建。
	imageRef, forcePull, ok := decodeUpdateRequest(w, r)
	if !ok {
		return
	}
	containers, err := a.docker.ListContainers(ctx, true)
	if err != nil {
		// Ping 成功但列举失败通常是守护进程响应过慢/半可用，按 503 返回，
		// 页面才会提示「Docker 不可达」而不是通用服务器错误。
		log.Printf("api %s %s: list containers: %v", r.Method, r.URL.Path, err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Docker 容器列表不可用"})
		return
	}
	for _, c := range containers {
		if c.Name != name {
			continue
		}
		if a.updater.IsSelf(c.ID) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "不能更新 Vigil 自身容器"})
			return
		}
		if c.State != "running" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "容器未运行，无法更新"})
			return
		}
		// 同步预检：静态 IP / AutoRemove / 共享命名空间等无法安全重建的容器，
		// 直接给出可读原因，而不是先回 202 再在后台静默跳过。
		if reason, rerr := a.updater.SkipReason(ctx, c); rerr != nil {
			log.Printf("api %s %s: precheck %q: %v", r.Method, r.URL.Path, name, rerr)
		} else if reason != "" {
			writeJSON(w, http.StatusConflict, map[string]string{
				"error":  "无法重建该容器：" + updater.SkipReasonText(reason),
				"reason": reason,
			})
			return
		}
		if !a.updater.StartOneWithImageForce(context.Background(), name, imageRef, forcePull) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "已有更新或扫描在进行中"})
			return
		}
		resp := map[string]interface{}{"result": "update started", "name": name}
		if imageRef != "" {
			resp["image"] = imageRef
		}
		if forcePull {
			resp["force_pull"] = true
		}
		writeJSON(w, http.StatusAccepted, resp)
		return
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "容器不存在"})
}

// decodeUpdateRequest 解析可选的目标镜像引用与强制拉取开关。
// 空请求体视为「沿用当前引用、不强制」，保持旧客户端兼容。
func decodeUpdateRequest(w http.ResponseWriter, r *http.Request) (string, bool, bool) {
	if r.Body == nil {
		return "", false, true
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	var body struct {
		Image     string `json:"image"`
		ForcePull bool   `json:"force_pull"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求体格式不正确"})
		return "", false, false
	}
	imageRef := strings.TrimSpace(body.Image)
	if imageRef == "" {
		return "", body.ForcePull, true
	}
	if !validImageRef(imageRef) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "镜像引用不合法，示例 nginx:1.27"})
		return "", false, false
	}
	return imageRef, body.ForcePull, true
}

func validImageRef(ref string) bool {
	if len(ref) == 0 || len(ref) > maxImageRefLen || !imageRefPattern.MatchString(ref) {
		return false
	}
	switch ref[len(ref)-1] {
	case ':', '/', '@', '.':
		return false
	}
	return !strings.Contains(ref, "//")
}

func (a *api) handleContainerUpdates(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 200 {
		limit = 200
	}
	list, err := a.store.ListContainerUpdates(limit)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"updates": list, "count": len(list)})
}
