package api

import (
	"context"
	"log"
	"net/http"
	"sort"
	"time"

	"vigil/internal/models"
)

// handleMonitor 返回监控页的统一视图：以容器为主体（含镜像监控信息），
// 外加未被任何容器引用的孤立镜像引用。让「镜像」与「容器更新」两个概念在
// 单一列表里自洽：更新一个服务时，镜像引用、版本状态、更新模式、手动更新
// 都集中在一行。
func (a *api) handleMonitor(w http.ResponseWriter, r *http.Request) {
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

	// 镜像表富对象：reference -> 监控信息，供容器行挂载与孤立镜像分组使用。
	imageMap := map[string]*models.MonitoredImage{}
	var images []models.Image
	if imgs, ierr := a.store.ListImages(""); ierr == nil {
		images = imgs
		for _, img := range imgs {
			imageMap[img.Reference] = imageToMonitor(&img)
		}
	} else {
		log.Printf("api %s %s: list images: %v", r.Method, r.URL.Path, ierr)
	}

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	dockerAvailable := false
	if a.docker != nil {
		if err := a.docker.Ping(ctx); err != nil {
			log.Printf("api %s %s: docker ping: %v", r.Method, r.URL.Path, err)
		} else {
			dockerAvailable = true
		}
	}

	items := make([]models.MonitorItem, 0)
	seenImages := map[string]bool{}

	if a.docker != nil && dockerAvailable {
		summaries, err := a.docker.ListContainers(ctx, true)
		if err != nil {
			log.Printf("api %s %s: list containers: %v", r.Method, r.URL.Path, err)
			dockerAvailable = false
		} else {
			seen := map[string]bool{}
			for _, c := range summaries {
				if c.Name == "" {
					continue
				}
				item := models.MonitorItem{
					Name: c.Name, ID: c.ID, Image: c.Image, State: c.State, Status: c.Status,
				}
				if t, ok := targetMap[c.Name]; ok {
					item.Target = true
					item.Mode = t.Mode
				}
				if a.updater != nil {
					item.Self = a.updater.IsSelf(c.ID)
				}
				if mi, ok := imageMap[c.Image]; ok {
					item.ImageInfo = mi
					seenImages[c.Image] = true
				}
				if u, ok := latest[c.Name]; ok {
					uu := u
					item.LastUpdate = &uu
				}
				items = append(items, item)
				seen[c.Name] = true
			}
			// 已配置但当前不存在/已停止且未被 Docker 列出的目标保留在页面上。
			for name, t := range targetMap {
				if seen[name] {
					continue
				}
				items = append(items, models.MonitorItem{
					Name: name, State: "missing", Target: true, Mode: t.Mode,
				})
			}
		}
	} else {
		// Docker 不可达时仍保留已保存目标，避免配置消失。
		for name, t := range targetMap {
			items = append(items, models.MonitorItem{
				Name: name, State: "missing", Target: true, Mode: t.Mode,
			})
		}
	}

	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })

	// 孤立镜像：未被任何运行容器引用的镜像监控行，保留「检测模式/忽略/对比」能力。
	orphans := make([]models.MonitoredImage, 0, len(images))
	for _, img := range images {
		if seenImages[img.Reference] {
			continue
		}
		if mi, ok := imageMap[img.Reference]; ok {
			orphans = append(orphans, *mi)
		}
	}
	sort.Slice(orphans, func(i, j int) bool { return orphans[i].Reference < orphans[j].Reference })

	self := ""
	if a.updater != nil {
		self = a.updater.SelfID()
	}
	updating := a.updater != nil && a.updater.IsRunning()

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"docker_available": dockerAvailable,
		"self_container":   self,
		"updating":         updating,
		"containers":       items,
		"orphan_images":    orphans,
	})
}

// imageToMonitor 把镜像表行转换为监控页使用的精简富对象。
func imageToMonitor(img *models.Image) *models.MonitoredImage {
	if img == nil {
		return nil
	}
	return &models.MonitoredImage{
		ID:            img.ID,
		Reference:     img.Reference,
		Status:        img.Status,
		Ignored:       img.Ignored,
		Mode:          img.Mode,
		EffectiveMode: img.EffectiveMode,
		LocalDigest:   img.LocalDigest,
		RemoteDigest:  img.RemoteDigest,
		Source:        img.Source,
		LastCheck:     img.LastCheck,
	}
}
