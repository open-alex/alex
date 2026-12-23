package hub

import (
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func TestPlansAreSaidInWords(t *testing.T) {
	now := evening(30) // Wednesday
	for _, c := range []struct{ kind, expr, want string }{
		{"cron", "0 8 * * *", "每天 08:00"},
		{"cron", "@daily", "每天 00:00"},
		{"cron", "0 9,18 * * *", "每天 09:00、18:00"},
		{"cron", "30 9 * * 1-5", "工作日 09:30"},
		{"cron", "0 9 * * 0,3", "每周三、日 09:00"},
		{"cron", "0 9 * * 1", "每周一 09:00"},
		{"cron", "0 10 1,15 * *", "每月 1、15 日 10:00"},
		{"cron", "0 0 24 12 *", "每年 12 月 24 日 00:00"},
		{"cron", "*/30 * * * *", "每隔 30 分钟"},
		{"cron", "0 */2 * * *", "每隔 2 小时"},
		{"cron", "*/20 * * * 1-5", "工作日 每隔 20 分钟"},
		{"cron", "@hourly", "每小时一次，第 0 分钟"},
		{"cron", "@every 90m", "每隔 90 分钟"},
		{"interval", "2h", "每隔 2 小时"},
		{"interval", "@every 48h", "每隔 2 天"},
		{"cron", "CRON_TZ=America/New_York 0 9 * * *", "每天 09:00（America/New_York 时间）"},
		{"cron", "0 9 1 * 1", "0 9 1 * 1"}, // both have to hold, and nobody says it like that
		{"cron", "7,9,30 9-12 * * *", "7,9,30 9-12 * * *"},
	} {
		if got := sayPlan(domain.Trigger{Kind: c.kind, ScheduleExpr: c.expr}, now); got != c.want {
			t.Errorf("%s %q is %q, want %q", c.kind, c.expr, got, c.want)
		}
	}
	for _, c := range []struct {
		at          time.Time
		want, dated string
	}{
		{evening(59), "今天 20:59", "今天（12-23 周三）20:59"},
		{time.Date(2026, 12, 24, 0, 5, 0, 0, time.Local), "明天 00:05", "明天（12-24 周四）00:05"},
		{time.Date(2026, 12, 25, 9, 0, 0, 0, time.Local), "12-25 周五 09:00", "12-25 周五 09:00"},
		{time.Date(2027, 1, 3, 9, 0, 0, 0, time.Local), "2027-01-03 周日 09:00", "2027-01-03 周日 09:00"},
	} {
		if got := sayMoment(c.at, now, false); got != c.want {
			t.Errorf("%s is %q, want %q", c.at, got, c.want)
		}
		if got := sayMoment(c.at, now, true); got != c.dated {
			t.Errorf("%s is %q, want %q", c.at, got, c.dated)
		}
	}
}
