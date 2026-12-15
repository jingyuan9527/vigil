package notification

import (
	"context"
	"log"
	"regexp"
	"time"

	"vigil/internal/store"
)

var (
	secretQueryPattern = regexp.MustCompile(`(?i)(access_token|bot_token|secret|token|sign|key)=([^&\s"']+)`)
	telegramBotPattern = regexp.MustCompile(`/bot[0-9]+:[A-Za-z0-9_-]+`)
)

// RedactError 在日志/API 响应前抹掉 URL 查询串与 Telegram bot token，
// 避免网络错误把渠道凭据带进日志。
func RedactError(err error) string {
	if err == nil {
		return ""
	}
	return RedactText(err.Error())
}

// RedactText 对任意文本抹掉同样的凭据片段。
// 容器启动日志也会被写进更新记录，那里同样可能出现带 token 的 URL。
func RedactText(s string) string {
	s = secretQueryPattern.ReplaceAllString(s, "$1=<redacted>")
	return telegramBotPattern.ReplaceAllString(s, "/bot<redacted>")
}

// Dispatcher 把一条消息异步扇出到所有启用的通知渠道。
// 扫描器与容器更新器共用同一实现，避免两套「读渠道 + 并发发送 + 失败日志」逻辑漂移。
type Dispatcher struct {
	store *store.Store
}

// NewDispatcher 构造发送器；store 为 nil 时发送为空操作（测试/MCP 场景）。
func NewDispatcher(st *store.Store) *Dispatcher {
	return &Dispatcher{store: st}
}

// Fanout 并行发送到全部启用渠道；单渠道失败只记日志，不影响调用方。
func (d *Dispatcher) Fanout(msg Message, notifType, ref string) {
	if d == nil || d.store == nil {
		return
	}
	channels, err := d.store.ListChannels(true)
	if err != nil || len(channels) == 0 {
		return
	}
	for _, c := range channels {
		go func(c store.Channel) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := Send(ctx, c.Kind, c.Config, msg); err != nil {
				log.Printf("notify %s(%s) %s failed for %s: %s", c.Kind, c.Name, notifType, ref, RedactError(err))
			}
		}(c)
	}
}
