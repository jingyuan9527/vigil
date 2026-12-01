package models

import "time"

// ContainerMode 是容器目标的更新模式。
type ContainerMode string

const (
	// ContainerModeNotify 只通知，不自动重建容器（默认，风险最低）。
	ContainerModeNotify ContainerMode = "notify"
	// ContainerModeAuto 自动拉取并重建容器。
	ContainerModeAuto ContainerMode = "auto"
)

// ContainerTarget 是用户勾选的一个容器目标（按精确名称）。
type ContainerTarget struct {
	Name      string        `json:"name"`
	Mode      ContainerMode `json:"mode"`
	CreatedAt time.Time     `json:"created_at"`
	UpdatedAt time.Time     `json:"updated_at"`
}

// ContainerUpdateStatus 是容器更新记录的状态。
type ContainerUpdateStatus string

const (
	ContainerUpdateRunning    ContainerUpdateStatus = "running"
	ContainerUpdateSuccess    ContainerUpdateStatus = "success"
	ContainerUpdateFailed     ContainerUpdateStatus = "failed"
	ContainerUpdateRolledBack ContainerUpdateStatus = "rolled-back"
	ContainerUpdateSkipped    ContainerUpdateStatus = "skipped"
)

// ContainerUpdate 是一次容器更新尝试的记录。
// NewImageID/NewDigest 可能为空（拉取前失败或无需更新），页面按状态展示。
type ContainerUpdate struct {
	ID            int64                 `json:"id"`
	ContainerName string                `json:"container_name"`
	ImageRef      string                `json:"image_ref"`
	OldDigest     string                `json:"old_digest"`
	NewDigest     string                `json:"new_digest"`
	OldImageID    string                `json:"old_image_id"`
	NewImageID    string                `json:"new_image_id"`
	Status        ContainerUpdateStatus `json:"status"`
	Error         string                `json:"error,omitempty"`
	StartedAt     time.Time             `json:"started_at"`
	FinishedAt    *time.Time            `json:"finished_at"`
}

// ContainerInfo 是容器列表接口返回的合并视图：Docker 实时状态 + 用户目标 + 最近一次更新。
type ContainerInfo struct {
	Name        string           `json:"name"`
	ID          string           `json:"id,omitempty"`
	Image       string           `json:"image,omitempty"`
	State       string           `json:"state"`
	Status      string           `json:"status,omitempty"`
	Target      bool             `json:"target"`
	Mode        ContainerMode    `json:"mode,omitempty"`
	Self        bool             `json:"self"`
	ImageStatus string           `json:"image_status,omitempty"`
	LastUpdate  *ContainerUpdate `json:"last_update,omitempty"`
}

// MonitoredImage 是监控页里某个容器关联的镜像监控信息（镜像表富对象，供单页内做对比/忽略/模式等操作）。
type MonitoredImage struct {
	ID            int64       `json:"id"`
	Reference     string      `json:"reference"`
	Status        ImageStatus `json:"status"`
	Ignored       bool        `json:"ignored"`
	Mode          string      `json:"mode,omitempty"`
	EffectiveMode string      `json:"effective_mode,omitempty"`
	LocalDigest   string      `json:"local_digest,omitempty"`
	RemoteDigest  string      `json:"remote_digest,omitempty"`
	Source        string      `json:"source"`
	LastCheck     *time.Time  `json:"last_check,omitempty"`
}

// MonitorItem 是监控页主体行：一个容器（可运行/已停止/已配置但缺失），附其镜像监控信息。
type MonitorItem struct {
	Name       string           `json:"name"`
	ID         string           `json:"id,omitempty"`
	Image      string           `json:"image,omitempty"`
	State      string           `json:"state"`
	Status     string           `json:"status,omitempty"`
	Target     bool             `json:"target"`
	Mode       ContainerMode    `json:"mode,omitempty"`
	Self       bool             `json:"self"`
	ImageInfo  *MonitoredImage  `json:"image_info,omitempty"`
	LastUpdate *ContainerUpdate `json:"last_update,omitempty"`
}
