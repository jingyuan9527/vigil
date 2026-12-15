package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
)

// EndpointSettings 是 network connect 需要的端点配置。
// 只覆盖重建时要还原的字段：静态 IP、别名、MAC、驱动参数。
type EndpointSettings struct {
	IPAMConfig *EndpointIPAMConfig `json:"IPAMConfig,omitempty"`
	Links      []string            `json:"Links,omitempty"`
	Aliases    []string            `json:"Aliases,omitempty"`
	MacAddress string              `json:"MacAddress,omitempty"`
	DriverOpts map[string]string   `json:"DriverOpts,omitempty"`
	GwPriority int                 `json:"GwPriority,omitempty"`
}

// DisconnectNetwork 把容器从网络端点断开。
// 重建带静态 IP 的容器前必须先断开：停止/改名都不会释放地址，
// 新容器绑同一地址会被 daemon 以「Address already in use」拒绝。
// 403（容器本来就没连在该网络）按幂等成功处理，便于回滚时无条件重放。
func (c *Client) DisconnectNetwork(ctx context.Context, network, containerID string, force bool) error {
	body, err := json.Marshal(map[string]any{"Container": containerID, "Force": force})
	if err != nil {
		return err
	}
	resp, err := c.doRequest(ctx, http.MethodPost,
		"/networks/"+escapePath(network)+"/disconnect", bytes.NewReader(body), true)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK, http.StatusNoContent, http.StatusForbidden:
		return nil
	}
	return readAPIError(resp)
}

// ConnectNetwork 把端点接回网络；ep 带 IPAMConfig 时即为静态 IP。
func (c *Client) ConnectNetwork(ctx context.Context, network, containerID string, ep EndpointSettings) error {
	payload := map[string]any{"Container": containerID}
	if cfg := endpointConfigBody(ep); cfg != nil {
		payload["EndpointConfig"] = cfg
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	resp, err := c.doRequest(ctx, http.MethodPost,
		"/networks/"+escapePath(network)+"/connect", bytes.NewReader(body), true)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK, http.StatusNoContent, http.StatusForbidden:
		// 403 = 端点已存在（重放回滚时的正常情况），不算失败。
		return nil
	}
	return readAPIError(resp)
}

// endpointConfigBody 把端点配置转成 create/connect 都能用的 JSON 形态。
func endpointConfigBody(ep EndpointSettings) map[string]any {
	out := map[string]any{}
	if ep.IPAMConfig != nil {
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
			out["IPAMConfig"] = ipam
		}
	}
	if len(ep.Aliases) > 0 {
		out["Aliases"] = ep.Aliases
	}
	if len(ep.Links) > 0 {
		out["Links"] = ep.Links
	}
	if ep.MacAddress != "" {
		out["MacAddress"] = ep.MacAddress
	}
	if len(ep.DriverOpts) > 0 {
		out["DriverOpts"] = ep.DriverOpts
	}
	if ep.GwPriority != 0 {
		out["GwPriority"] = ep.GwPriority
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
