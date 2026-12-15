package docker

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ContainerSummary 是 GET /containers/json 的一行。
// Name 是 Names 去掉前导 "/" 后的结果，便于直接与页面配置的名称比较。
type ContainerSummary struct {
	ID          string            `json:"Id"`
	Names       []string          `json:"Names"`
	Name        string            `json:"-"`
	Image       string            `json:"Image"`
	ImageID     string            `json:"ImageID"`
	Command     string            `json:"Command"`
	Created     int64             `json:"Created"`
	State       string            `json:"State"`
	Status      string            `json:"Status"`
	Labels      map[string]string `json:"Labels"`
	NetworkMode string            `json:"NetworkMode"`
}

// ContainerInspect 是 GET /containers/{id}/json 的裁剪结果。
// Config/HostConfig 保留原始 JSON，重建时按白名单清理后原样回传，
// 避免维护一份随 Docker API 版本变化的巨型结构体。
type ContainerInspect struct {
	ID              string                   `json:"Id"`
	Name            string                   `json:"Name"`
	Image           string                   `json:"Image"`
	State           ContainerState           `json:"State"`
	Config          json.RawMessage          `json:"Config"`
	HostConfig      json.RawMessage          `json:"HostConfig"`
	Mounts          []ContainerMount         `json:"Mounts"`
	NetworkSettings ContainerNetworkSettings `json:"NetworkSettings"`
}

// ContainerState 只保留健康检查与存活判断所需字段。
// RestartCount/StartedAt 用于识别「起来后又被 restart policy 拉起」的崩溃循环。
type ContainerState struct {
	Status       string           `json:"Status"`
	Running      bool             `json:"Running"`
	Paused       bool             `json:"Paused"`
	Restarting   bool             `json:"Restarting"`
	OOMKilled    bool             `json:"OOMKilled"`
	Dead         bool             `json:"Dead"`
	Pid          int              `json:"Pid"`
	ExitCode     int              `json:"ExitCode"`
	Error        string           `json:"Error"`
	RestartCount int              `json:"RestartCount"`
	StartedAt    string           `json:"StartedAt"`
	Health       *ContainerHealth `json:"Health"`
}

// ContainerHealth 是 Docker healthcheck 的当前状态。
type ContainerHealth struct {
	Status        string            `json:"Status"`
	FailingStreak int               `json:"FailingStreak"`
	Log           []json.RawMessage `json:"Log"`
}

// ContainerMount 是容器当前生效的挂载点（含命名卷与匿名卷）。
type ContainerMount struct {
	Type        string `json:"Type"`
	Name        string `json:"Name"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
	Driver      string `json:"Driver"`
	Mode        string `json:"Mode"`
	RW          bool   `json:"RW"`
	Propagation string `json:"Propagation"`
}

// ContainerNetworkSettings 只保留网络端点，重建时用于生成 NetworkingConfig。
type ContainerNetworkSettings struct {
	Networks map[string]*NetworkEndpoint `json:"Networks"`
}

// NetworkEndpoint 是某个网络上的容器端点配置。
// 运行时字段（IP/网关/端点 ID 等）在重建前会被清理，这里保留用于静态 IP 判定。
type NetworkEndpoint struct {
	IPAMConfig          *EndpointIPAMConfig `json:"IPAMConfig"`
	Links               []string            `json:"Links"`
	Aliases             []string            `json:"Aliases"`
	MacAddress          string              `json:"MacAddress"`
	DriverOpts          map[string]string   `json:"DriverOpts"`
	GwPriority          int                 `json:"GwPriority"`
	NetworkID           string              `json:"NetworkID"`
	EndpointID          string              `json:"EndpointID"`
	Gateway             string              `json:"Gateway"`
	IPAddress           string              `json:"IPAddress"`
	IPPrefixLen         int                 `json:"IPPrefixLen"`
	IPv6Gateway         string              `json:"IPv6Gateway"`
	GlobalIPv6Address   string              `json:"GlobalIPv6Address"`
	GlobalIPv6PrefixLen int                 `json:"GlobalIPv6PrefixLen"`
	DNSNames            []string            `json:"DNSNames"`
}

// EndpointIPAMConfig 是用户显式固定的地址（静态 IP）。
// 重建时必须先 disconnect 释放地址再绑同一地址，见 updater.detachContainerNetworks。
type EndpointIPAMConfig struct {
	IPv4Address  string   `json:"IPv4Address,omitempty"`
	IPv6Address  string   `json:"IPv6Address,omitempty"`
	LinkLocalIPs []string `json:"LinkLocalIPs,omitempty"`
}

// ImageInspect 是 GET /images/{name}/json 的裁剪结果。
type ImageInspect struct {
	ID          string   `json:"Id"`
	RepoTags    []string `json:"RepoTags"`
	RepoDigests []string `json:"RepoDigests"`
}

// APIError 是 Docker Engine 返回的非 2xx 响应。
type APIError struct {
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("docker api %d: %s", e.StatusCode, e.Message)
}

// IsNotFound 报告错误是否为 Docker 的 404。
func IsNotFound(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound
}

// IsConflict 报告错误是否为 Docker 的 409（名称/端口/网络冲突）。
func IsConflict(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusConflict
}

// ListContainers 列举容器；all=false 只返回运行中的容器。
func (c *Client) ListContainers(ctx context.Context, all bool) ([]ContainerSummary, error) {
	q := "0"
	if all {
		q = "1"
	}
	resp, err := c.doRequest(ctx, http.MethodGet, "/containers/json?all="+q, nil, false)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, readAPIError(resp)
	}
	var out []ContainerSummary
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode containers: %w", err)
	}
	for i := range out {
		if len(out[i].Names) > 0 {
			out[i].Name = strings.TrimPrefix(out[i].Names[0], "/")
		}
	}
	return out, nil
}

// InspectContainer 读取容器完整配置。
func (c *Client) InspectContainer(ctx context.Context, id string) (*ContainerInspect, error) {
	resp, err := c.doRequest(ctx, http.MethodGet, "/containers/"+escapePath(id)+"/json", nil, false)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, readAPIError(resp)
	}
	var out ContainerInspect
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode container inspect: %w", err)
	}
	out.Name = strings.TrimPrefix(out.Name, "/")
	return &out, nil
}

// InspectImage 读取本地镜像的 RepoTags/RepoDigests。
func (c *Client) InspectImage(ctx context.Context, ref string) (*ImageInspect, error) {
	resp, err := c.doRequest(ctx, http.MethodGet, "/images/"+escapePath(ref)+"/json", nil, false)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, readAPIError(resp)
	}
	var out ImageInspect
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode image inspect: %w", err)
	}
	return &out, nil
}

// PullImage 拉取镜像并消费 Docker 的逐行 JSON 流。
// 空鉴权头表示匿名拉取；私有仓库需由 Docker 守护进程侧配置凭据。
func (c *Client) PullImage(ctx context.Context, ref string) error {
	repo, tag := splitImageRef(ref)
	q := url.Values{}
	q.Set("fromImage", repo)
	q.Set("tag", tag)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/images/create?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	// Docker 要求该头存在；e30= 是 JSON 对象 {} 的 base64。
	req.Header.Set("X-Registry-Auth", base64.StdEncoding.EncodeToString([]byte("{}")))
	resp, err := c.write.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return readAPIError(resp)
	}

	dec := json.NewDecoder(resp.Body)
	for {
		var frame struct {
			Error       string `json:"error"`
			ErrorDetail *struct {
				Message string `json:"message"`
			} `json:"errorDetail"`
		}
		if err := dec.Decode(&frame); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("decode pull stream: %w", err)
		}
		// errorDetail 通常比顶层 error 更具体（顶层常是 "denied"），优先使用。
		if frame.ErrorDetail != nil && frame.ErrorDetail.Message != "" {
			return fmt.Errorf("pull %s: %s", ref, frame.ErrorDetail.Message)
		}
		if frame.Error != "" {
			return fmt.Errorf("pull %s: %s", ref, frame.Error)
		}
	}
}

// StopContainer 停止容器；timeout 为 SIGTERM 后的等待秒数。
func (c *Client) StopContainer(ctx context.Context, id string, timeout int) error {
	path := "/containers/" + escapePath(id) + "/stop"
	if timeout > 0 {
		path += "?t=" + strconv.Itoa(timeout)
	}
	resp, err := c.doRequest(ctx, http.MethodPost, path, nil, true)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotModified {
		return nil
	}
	return readAPIError(resp)
}

// RenameContainer 给容器改名（用于更新前保留旧容器）。
func (c *Client) RenameContainer(ctx context.Context, id, newName string) error {
	q := url.Values{}
	q.Set("name", newName)
	resp, err := c.doRequest(ctx, http.MethodPost, "/containers/"+escapePath(id)+"/rename?"+q.Encode(), nil, true)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusOK {
		return nil
	}
	return readAPIError(resp)
}

// CreateContainer 按原始 JSON 请求体创建容器，返回新容器 ID。
func (c *Client) CreateContainer(ctx context.Context, name string, body []byte) (string, error) {
	if len(body) == 0 {
		body = []byte("{}")
	}
	q := url.Values{}
	q.Set("name", name)
	resp, err := c.doRequest(ctx, http.MethodPost, "/containers/create?"+q.Encode(), bytes.NewReader(body), true)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return "", readAPIError(resp)
	}
	var out struct {
		ID       string   `json:"Id"`
		Warnings []string `json:"Warnings"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("decode create container: %w", err)
	}
	if out.ID == "" {
		return "", fmt.Errorf("create container: empty id in response")
	}
	return out.ID, nil
}

// StartContainer 启动容器；304 表示已在运行，按成功处理。
func (c *Client) StartContainer(ctx context.Context, id string) error {
	resp, err := c.doRequest(ctx, http.MethodPost, "/containers/"+escapePath(id)+"/start", nil, true)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotModified {
		return nil
	}
	return readAPIError(resp)
}

// RemoveContainer 删除容器；404 按幂等成功处理。
func (c *Client) RemoveContainer(ctx context.Context, id string, force bool) error {
	f := "0"
	if force {
		f = "1"
	}
	resp, err := c.doRequest(ctx, http.MethodDelete, "/containers/"+escapePath(id)+"?force="+f+"&v=0", nil, true)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNotFound {
		return nil
	}
	return readAPIError(resp)
}

// RemoveImage 删除镜像；404 按幂等成功处理，409（仍被引用）保留为错误由调用方决定是否忽略。
func (c *Client) RemoveImage(ctx context.Context, id string, force bool) error {
	f := "0"
	if force {
		f = "1"
	}
	resp, err := c.doRequest(ctx, http.MethodDelete, "/images/"+escapePath(id)+"?force="+f+"&noprune=0", nil, true)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotFound {
		return nil
	}
	return readAPIError(resp)
}

// 无 healthcheck 时只能靠「没有崩溃重启」判断启动成功：配了 restart: always
// 的容器崩掉会被 daemon 立刻拉起，只看 Running 会把崩溃循环当成成功，
// 随后删掉备份容器、旧镜像再也回不去。因此观察 10 秒并要求 RestartCount
// 与 StartedAt 都不变（1Panel 的 waitContainerStable 用同样的判据）。
var (
	containerStartStabilization = 10 * time.Second
	containerStartPollInterval  = time.Second
	containerHealthPollInterval = 2 * time.Second
)

// WaitContainerHealthy 等待容器进入 healthy（或启动稳定）。
// 有 healthcheck：healthy 成功、unhealthy 失败、期间重启过也算失败；
// 无 healthcheck：启动后观察 10 秒，全程 running 且没有重启过才算成功。
// 内部上限 5 分钟，调用方 context 更短时以调用方为准。
func (c *Client) WaitContainerHealthy(ctx context.Context, id string) error {
	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	first, err := c.InspectContainer(waitCtx, id)
	if err != nil {
		return err
	}
	if first.State.Health == nil {
		return c.waitContainerStable(waitCtx, id, first.State)
	}

	baseline := first.State
	for {
		if err := exitedStateError(id, baseline); err != nil {
			return err
		}
		if err := restartedStateError(id, baseline, first.State); err != nil {
			return err
		}
		switch first.State.Health.Status {
		case "healthy":
			return nil
		case "unhealthy":
			return fmt.Errorf("container %s healthcheck unhealthy", id)
		}

		if err := sleepCtx(waitCtx, containerHealthPollInterval); err != nil {
			return fmt.Errorf("wait container %s healthy: %w", id, err)
		}
		if first, err = c.InspectContainer(waitCtx, id); err != nil {
			return err
		}
	}
}

// waitContainerStable 在固定窗口内反复确认容器仍然 running 且没有重启过。
// 窗口结束时的最后一次检查结果才是结论，避免「刚好在两次轮询之间崩掉」。
func (c *Client) waitContainerStable(ctx context.Context, id string, baseline ContainerState) error {
	deadline := time.Now().Add(containerStartStabilization)
	for {
		insp, err := c.InspectContainer(ctx, id)
		if err != nil {
			return err
		}
		if err := exitedStateError(id, insp.State); err != nil {
			return err
		}
		if err := restartedStateError(id, baseline, insp.State); err != nil {
			return err
		}
		if !time.Now().Before(deadline) {
			return nil
		}
		if err := sleepCtx(ctx, containerStartPollInterval); err != nil {
			return fmt.Errorf("wait container %s stable: %w", id, err)
		}
	}
}

// exitedStateError 报告容器已经退出/正在重启/OOM 被杀。
func exitedStateError(id string, st ContainerState) error {
	if st.OOMKilled && !st.Running {
		return fmt.Errorf("container %s was killed by the OOM killer (exit code %d)", id, st.ExitCode)
	}
	if st.Restarting {
		return fmt.Errorf("container %s is restarting after exit code %d", id, st.ExitCode)
	}
	if st.Dead || !st.Running {
		if st.Error != "" {
			return fmt.Errorf("container %s exited before becoming healthy (exit code %d): %s", id, st.ExitCode, st.Error)
		}
		return fmt.Errorf("container %s exited before becoming healthy (exit code %d)", id, st.ExitCode)
	}
	return nil
}

// restartedStateError 报告启动期间被 restart policy 拉起过。
func restartedStateError(id string, baseline, cur ContainerState) error {
	if cur.RestartCount != baseline.RestartCount {
		return fmt.Errorf("container %s restarted during startup (restart count %d → %d, last exit code %d)",
			id, baseline.RestartCount, cur.RestartCount, cur.ExitCode)
	}
	if baseline.StartedAt != "" && cur.StartedAt != "" && cur.StartedAt != baseline.StartedAt {
		return fmt.Errorf("container %s restarted during startup (start time changed)", id)
	}
	return nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *Client) doRequest(ctx context.Context, method, path string, body io.Reader, write bool) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := c.http
	if write && c.write != nil {
		hc = c.write
	}
	return hc.Do(req)
}

// readAPIError 读取不超过 4KB 的错误体，避免异常响应把日志撑爆。
func readAPIError(resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	msg := strings.TrimSpace(string(b))
	var payload struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(b, &payload) == nil && payload.Message != "" {
		msg = payload.Message
	}
	if msg == "" {
		msg = http.StatusText(resp.StatusCode)
	}
	return &APIError{StatusCode: resp.StatusCode, Message: msg}
}

// escapePath 保留镜像引用中的 "/"（Docker 的 /images/{name} 路由需要），
// 仅转义其它会破坏路径的字符。
func escapePath(s string) string {
	for _, seg := range strings.Split(s, "/") {
		if seg == "." || seg == ".." {
			// 不允许路径穿越；返回空段会让 Docker 返回 404，而不是打到别的 API。
			return ""
		}
	}
	return strings.ReplaceAll(url.PathEscape(s), "%2F", "/")
}

// splitImageRef 只做 pull 所需的 repo/tag 拆分：最后一个冒号且其后不含 "/" 才视为 tag。
func splitImageRef(ref string) (repo, tag string) {
	ref = strings.TrimSpace(ref)
	tag = "latest"
	if i := strings.LastIndex(ref, ":"); i > 0 && !strings.Contains(ref[i:], "/") {
		return ref[:i], ref[i+1:]
	}
	return ref, tag
}
