package docker

import (
	"context"
	"encoding/binary"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// logsTailLines 只取最后几行：目标是「新容器为什么起不来」，不是完整日志。
const logsTailLines = 100

// ContainerLogsTail 读取容器最后几行日志（stdout+stderr），用于把启动失败原因
// 写进更新记录。失败时返回空字符串而不是错误：拿日志本身不能影响回滚流程。
//
// 非 TTY 容器的 /containers/{id}/logs 是「8 字节帧头 + 内容」的多路复用流
// （1=stdout, 2=stderr）。无法解析时按裸流处理，这样 TTY 容器也能用。
func (c *Client) ContainerLogsTail(ctx context.Context, id string, maxBytes int) string {
	if id == "" {
		return ""
	}
	if maxBytes <= 0 {
		maxBytes = 2048
	}
	resp, err := c.doRequest(ctx, http.MethodGet,
		"/containers/"+escapePath(id)+"/logs?stdout=1&stderr=1&tail="+strconv.Itoa(logsTailLines), nil, false)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return ""
	}
	text := demuxLogStream(raw)
	if len(text) > maxBytes {
		// 保留尾部：最后几行才说明为什么退出。
		text = "…" + text[len(text)-maxBytes:]
	}
	return strings.TrimSpace(text)
}

// demuxLogStream 剥掉 Docker 的帧头；不是帧格式（TTY 容器）时原样返回。
func demuxLogStream(raw []byte) string {
	var b strings.Builder
	for len(raw) >= 8 {
		size := int(binary.BigEndian.Uint32(raw[4:8]))
		if raw[0] > 2 || size > len(raw)-8 {
			return string(raw)
		}
		b.Write(raw[8 : 8+size])
		raw = raw[8+size:]
	}
	if b.Len() == 0 {
		return string(raw)
	}
	return b.String()
}
