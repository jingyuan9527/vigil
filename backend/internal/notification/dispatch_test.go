package notification

import (
	"errors"
	"strings"
	"testing"
)

func TestRedactErrorHidesChannelSecrets(t *testing.T) {
	cases := []string{
		`Post "https://oapi.dingtalk.com/robot/send?access_token=abc123&sign=xyz": dial tcp: timeout`,
		`Post "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=wecom-key": connection refused`,
		`Post "https://api.telegram.org/bot123456:abcdefghij/sendMessage": EOF`,
	}
	for _, raw := range cases {
		got := RedactError(errors.New(raw))
		for _, secret := range []string{"abc123", "wecom-key", "abcdefghij"} {
			if strings.Contains(got, secret) {
				t.Errorf("RedactError leaked %q: %s", secret, got)
			}
		}
	}
	if got := RedactError(nil); got != "" {
		t.Errorf("RedactError(nil)=%q, want empty", got)
	}
}
