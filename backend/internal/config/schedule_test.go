package config

import (
	"strings"
	"testing"
	"time"
)

func TestParseScanCron(t *testing.T) {
	valid := []string{
		"0 3 * * *",
		"30 3 * * 1,3,5",
		"*/15 * * * *",
		"0 0 1 * *",
		"  0 9 * * 1-5  ",
	}
	for _, expr := range valid {
		if _, err := ParseScanCron(expr); err != nil {
			t.Errorf("ParseScanCron(%q) unexpected error: %v", expr, err)
		}
	}

	invalid := []struct {
		expr string
		want string
	}{
		{"", "不能为空"},
		{"@daily", "不支持 @ 描述符"},
		{"0 3 * *", "需要 5 段"},
		{"0 3 * * * *", "需要 5 段"},
		{"99 3 * * *", "超出允许范围"},
		{"0 9 * * abc", "无法识别"},
		{"0 0 31 2 *", "不会产生任何运行时间"},
	}
	for _, c := range invalid {
		_, err := ParseScanCron(c.expr)
		if err == nil {
			t.Errorf("ParseScanCron(%q) expected error containing %q", c.expr, c.want)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("ParseScanCron(%q) error = %q, want contains %q", c.expr, err.Error(), c.want)
		}
	}
}

func TestCronNextRuns(t *testing.T) {
	// 2026-12-04 是周五 10:00
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.Local)
	runs, err := CronNextRuns("0 9 * * 1,3,5", now, 3)
	if err != nil {
		t.Fatalf("CronNextRuns error: %v", err)
	}
	want := []time.Time{
		time.Date(2026, 12, 7, 9, 0, 0, 0, time.Local),  // 周一
		time.Date(2026, 12, 9, 9, 0, 0, 0, time.Local),  // 周三
		time.Date(2026, 12, 11, 9, 0, 0, 0, time.Local), // 周五
	}
	if len(runs) != len(want) {
		t.Fatalf("got %d runs, want %d", len(runs), len(want))
	}
	for i := range want {
		if !runs[i].Equal(want[i]) {
			t.Errorf("run %d = %v, want %v", i, runs[i], want[i])
		}
	}
}

func TestDailyCron(t *testing.T) {
	cases := map[string]string{
		"03:30": "30 3 * * *",
		"3:5":   "5 3 * * *",
		"00:00": "0 0 * * *",
		"23:59": "59 23 * * *",
		"bad":   "",
	}
	for in, want := range cases {
		if got := DailyCron(in); got != want {
			t.Errorf("DailyCron(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPreviewScanPlan(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.Local)

	// 间隔模式：从现在起按间隔推 3 次
	p := PreviewScanPlan(Settings{ScanMode: ScanModeInterval, ScanInterval: 3600}, now, 3)
	if !p.Valid || p.Disabled || len(p.NextRuns) != 3 {
		t.Fatalf("interval preview wrong: %+v", p)
	}
	if !p.NextRuns[0].Equal(now.Add(time.Hour)) || !p.NextRuns[2].Equal(now.Add(3*time.Hour)) {
		t.Errorf("interval next runs wrong: %v", p.NextRuns)
	}

	// 间隔填 0：自动扫描关闭，不是错误
	p = PreviewScanPlan(Settings{ScanMode: ScanModeInterval, ScanInterval: 0}, now, 3)
	if !p.Valid || !p.Disabled || len(p.NextRuns) != 0 {
		t.Fatalf("disabled interval preview wrong: %+v", p)
	}

	// 每天定时：表达式回显 + 3 次连续
	p = PreviewScanPlan(Settings{ScanMode: ScanModeDaily, ScanDailyTime: "09:00"}, now, 3)
	if !p.Valid || p.Expression != "0 9 * * *" || len(p.NextRuns) != 3 {
		t.Fatalf("daily preview wrong: %+v", p)
	}
	if !p.NextRuns[0].Equal(time.Date(2026, 12, 5, 9, 0, 0, 0, time.Local)) {
		t.Errorf("daily first run = %v", p.NextRuns[0])
	}

	// Cron 合法 / 非法
	p = PreviewScanPlan(Settings{ScanMode: ScanModeCron, ScanCron: "0 9 * * 1"}, now, 3)
	if !p.Valid || len(p.NextRuns) != 3 {
		t.Fatalf("cron preview wrong: %+v", p)
	}
	p = PreviewScanPlan(Settings{ScanMode: ScanModeCron, ScanCron: "0 9 * *"}, now, 3)
	if p.Valid || p.Error == "" || len(p.NextRuns) != 0 {
		t.Fatalf("invalid cron preview should be valid=false: %+v", p)
	}
}

func TestNextScanRun(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.Local)

	next, ok := NextScanRun(Settings{ScanMode: ScanModeCron, ScanCron: "0 9 * * 1,3,5"}, now)
	if !ok || !next.Equal(time.Date(2026, 12, 7, 9, 0, 0, 0, time.Local)) {
		t.Errorf("cron next = %v ok=%v", next, ok)
	}

	next, ok = NextScanRun(Settings{ScanMode: ScanModeDaily, ScanDailyTime: "23:00"}, now)
	if !ok || !next.Equal(time.Date(2026, 12, 4, 23, 0, 0, 0, time.Local)) {
		t.Errorf("daily next = %v ok=%v", next, ok)
	}

	if _, ok := NextScanRun(Settings{ScanMode: ScanModeCron, ScanCron: "bogus"}, now); ok {
		t.Error("invalid cron should return ok=false")
	}
	if _, ok := NextScanRun(Settings{ScanMode: ScanModeInterval, ScanInterval: 60}, now); ok {
		t.Error("interval mode is handled by the scheduler, NextScanRun should return ok=false")
	}
}
