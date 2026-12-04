package config

import (
	"fmt"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

// scheduleParser 只接受标准 5 段 Cron（分 时 日 月 周）。
// 不启用 Descriptor：@daily / @every 等写法在页面上没有对应的可视化预设，
// 统一要求 5 段可以让「预设 ↔ 表达式」保持一一对应。
var scheduleParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

// ParseScanCron 解析并校验扫描用的 Cron 表达式。
func ParseScanCron(expr string) (cron.Schedule, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return nil, fmt.Errorf("Cron 表达式不能为空")
	}
	if strings.HasPrefix(expr, "@") {
		return nil, fmt.Errorf("不支持 @ 描述符，请使用 5 段表达式（如 0 3 * * *）")
	}
	if n := len(strings.Fields(expr)); n != 5 {
		return nil, fmt.Errorf("需要 5 段（分 时 日 月 周），当前 %d 段", n)
	}
	sch, err := scheduleParser.Parse(expr)
	if err != nil {
		return nil, fmt.Errorf("表达式格式不正确：%s", cronErrText(err))
	}
	// 某些合法语法永远不会触发（如 2 月 31 日），提前拒绝，避免保存后调度静默停摆。
	if sch.Next(time.Now()).IsZero() {
		return nil, fmt.Errorf("该表达式不会产生任何运行时间")
	}
	return sch, nil
}

// cronErrText 把 robfig 的英文解析错误收敛成页面可用的中文提示。
func cronErrText(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "expected exactly 5 fields"):
		return "需要 5 段（分 时 日 月 周）"
	case strings.Contains(msg, "end of range"), strings.Contains(msg, "above maximum"), strings.Contains(msg, "below minimum"):
		return "数值超出允许范围（分 0-59 / 时 0-23 / 日 1-31 / 月 1-12 / 周 0-6）"
	case strings.Contains(msg, "failed to parse int"):
		return "存在无法识别的字符"
	case strings.Contains(msg, "unrecognized descriptor"):
		return "不支持 @ 描述符"
	default:
		return msg
	}
}

// CronNextRuns 返回 from 之后连续 n 次运行时刻。
func CronNextRuns(expr string, from time.Time, n int) ([]time.Time, error) {
	sch, err := ParseScanCron(expr)
	if err != nil {
		return nil, err
	}
	out := make([]time.Time, 0, n)
	cur := from
	for i := 0; i < n; i++ {
		next := sch.Next(cur)
		if next.IsZero() {
			break
		}
		cur = next
		out = append(out, next)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("该表达式不会产生任何运行时间")
	}
	return out, nil
}

// DailyCron 把 HH:MM 转成等价的 Cron 表达式，便于页面统一展示。
func DailyCron(dailyTime string) string {
	h, m, ok := ParseDailyTime(dailyTime)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%d %d * * *", m, h)
}

// NextScanRun 按「每天定时 / Cron」配置计算下一次运行时刻。
// 间隔模式由调度循环直接使用 ScanIntervalDuration，不在此处理。
func NextScanRun(s Settings, from time.Time) (time.Time, bool) {
	switch s.ScanMode {
	case ScanModeDaily:
		return NextDailyRun(s.ScanDailyTime, from)
	case ScanModeCron:
		runs, err := CronNextRuns(s.ScanCron, from, 1)
		if err != nil {
			return time.Time{}, false
		}
		return runs[0], true
	default:
		return time.Time{}, false
	}
}

// ScanPreview 是设置页「下次运行」预览的响应体。
type ScanPreview struct {
	Valid            bool        `json:"valid"`
	Error            string      `json:"error,omitempty"`
	Mode             string      `json:"mode"`
	Expression       string      `json:"expression,omitempty"`
	NextRuns         []time.Time `json:"next_runs"`
	Timezone         string      `json:"timezone"`
	UTCOffsetMinutes int         `json:"utc_offset_minutes"`
	Disabled         bool        `json:"disabled"` // 间隔模式填 0：自动扫描已关闭
}

// PreviewScanPlan 计算当前调度配置的未来 n 次运行时间，供页面即时预览。
// 校验失败时返回 Valid=false，而不是让接口报 4xx——页面需要边输入边展示原因。
func PreviewScanPlan(s Settings, now time.Time, n int) ScanPreview {
	_, offset := now.Zone()
	out := ScanPreview{
		Valid:            true,
		Mode:             s.ScanMode,
		NextRuns:         make([]time.Time, 0, n),
		Timezone:         now.Location().String(),
		UTCOffsetMinutes: offset / 60,
	}

	switch s.ScanMode {
	case ScanModeDaily:
		out.Expression = DailyCron(s.ScanDailyTime)
		cur := now
		for i := 0; i < n; i++ {
			next, ok := NextDailyRun(s.ScanDailyTime, cur)
			if !ok {
				return invalidPreview(out, "每日时间格式应为 HH:MM（如 03:30）")
			}
			out.NextRuns = append(out.NextRuns, next)
			cur = next
		}

	case ScanModeCron:
		out.Expression = strings.TrimSpace(s.ScanCron)
		runs, err := CronNextRuns(s.ScanCron, now, n)
		if err != nil {
			return invalidPreview(out, err.Error())
		}
		out.NextRuns = runs

	default:
		out.Mode = ScanModeInterval
		if s.ScanInterval <= 0 {
			out.Disabled = true
			return out
		}
		cur := now
		for i := 0; i < n; i++ {
			cur = cur.Add(time.Duration(s.ScanInterval) * time.Second)
			out.NextRuns = append(out.NextRuns, cur)
		}
	}
	return out
}

func invalidPreview(p ScanPreview, msg string) ScanPreview {
	p.Valid = false
	p.Error = msg
	p.NextRuns = make([]time.Time, 0)
	return p
}
