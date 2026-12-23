package hub

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

const zonePrefix = "CRON_TZ=" // before a cron expression that goes by the clock of another place

// inZone splits off the place whose clock an expression goes by, if it names one.
func inZone(expr string) (zone, rest string) {
	if after, ok := strings.CutPrefix(strings.TrimSpace(expr), zonePrefix); ok {
		zone, rest, _ = strings.Cut(after, " ")
		return zone, rest
	}
	return "", expr
}

// sayPlan is when a scheduled task goes off, the way one says it. An expression that
// has no such words is shown as it is.
func sayPlan(tr domain.Trigger, now time.Time) string {
	if tr.Kind == "once" {
		return say.T("%s，一次", sayMoment(tr.NextRunAt, now, false))
	}
	zone, expr := inZone(tr.ScheduleExpr)
	expr = strings.TrimSpace(expr)
	words := ""
	if span, ok := strings.CutPrefix(expr, "@every "); ok || tr.Kind == "interval" && !strings.HasPrefix(expr, "@") {
		if d, err := time.ParseDuration(strings.TrimSpace(span)); err == nil && d > 0 {
			words = saySpan(d)
		}
	} else {
		words = sayCron(cmp.Or(map[string]string{"@hourly": "0 * * * *", "@daily": "0 0 * * *"}[expr], expr))
	}
	if words == "" {
		return tr.ScheduleExpr
	}
	if zone != "" {
		words = say.T("%s（%s 时间）", words, zone)
	}
	return words
}

func saySpan(d time.Duration) string {
	switch {
	case d%(24*time.Hour) == 0:
		return say.T("每隔 %d 天", d/(24*time.Hour))
	case d%time.Hour == 0:
		return say.T("每隔 %d 小时", d/time.Hour)
	case d%time.Minute == 0:
		return say.T("每隔 %d 分钟", d/time.Minute)
	}
	return ""
}

func sayCron(expr string) string {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return ""
	}
	var set [5][]int
	full := [5]int{60, 24, 31, 12, 7}
	for i, lowest := range []int{0, 0, 1, 1, 0} {
		on, err := parseCronField(fields[i], lowest, lowest+full[i]-1)
		if err != nil {
			return ""
		}
		for n := range on {
			set[i] = append(set[i], n)
		}
		slices.Sort(set[i])
	}
	all := func(i int) bool { return len(set[i]) == full[i] }
	list := func(ns []int, word func(int) string) string {
		var out []string
		for _, n := range ns {
			out = append(out, word(n))
		}
		return strings.Join(out, say.T("、"))
	}
	number := func(n int) string { return fmt.Sprint(n) }
	days := ""
	switch {
	case all(2) && all(3) && all(4):
		days = say.T("每天")
	case all(2) && all(3) && slices.Equal(set[4], []int{1, 2, 3, 4, 5}):
		days = say.T("工作日")
	case all(2) && all(3):
		week := append(slices.DeleteFunc(slices.Clone(set[4]), func(d int) bool { return d == 0 }), set[4][:1]...)
		if set[4][0] != 0 {
			week = set[4] // from Monday on, so Sunday comes last
		}
		days = say.T("每周%s", list(week, dayOfWeek))
	case all(4) && all(3) && len(set[2]) <= 4:
		days = say.T("每月 %s 日", list(set[2], number))
	case all(4) && len(set[3]) == 1 && len(set[2]) == 1:
		days = say.T("每年 %d 月 %d 日", set[3][0], set[2][0])
	default:
		return ""
	}
	step := func(ns []int, of int) int { // 0, n, 2n … through the hour or the day
		n := of / len(ns)
		for i, at := range ns {
			if at != i*n || of%len(ns) != 0 {
				return 0
			}
		}
		return n
	}
	often := ""
	switch {
	case len(set[0])*len(set[1]) <= 4:
		var times []string
		for _, hour := range set[1] {
			for _, minute := range set[0] {
				times = append(times, fmt.Sprintf("%02d:%02d", hour, minute))
			}
		}
		return days + " " + strings.Join(times, say.T("、"))
	case all(1) && len(set[0]) == 1:
		often = say.T("每小时一次，第 %d 分钟", set[0][0])
	case all(1) && step(set[0], 60) > 0:
		often = say.T("每隔 %d 分钟", step(set[0], 60))
	case len(set[0]) == 1 && set[0][0] == 0 && step(set[1], 24) > 0:
		often = say.T("每隔 %d 小时", step(set[1], 24))
	default:
		return ""
	}
	if all(2) && all(3) && all(4) {
		return often
	}
	return days + " " + often
}

func dayOfWeek(day int) string {
	return say.T([]string{say.Later("日"), say.Later("一"), say.Later("二"), say.Later("三"), say.Later("四"), say.Later("五"), say.Later("六")}[day])
}

// sayMoment names a time in the Hub's own zone, by the day it is for the owner.
// dated adds which day "tomorrow" is, for words he may read later.
func sayMoment(at, now time.Time, dated bool) string {
	at, now = at.Local(), now.Local()
	noon := func(t time.Time) time.Time {
		return time.Date(t.Year(), t.Month(), t.Day(), 12, 0, 0, 0, time.UTC)
	}
	day := ""
	switch noon(at).Sub(noon(now)) / (24 * time.Hour) {
	case 0:
		day = say.T("今天")
	case 1:
		day = say.T("明天")
	}
	clock, date := at.Format("15:04"), at.Format("01-02")
	if at.Year() != now.Year() {
		date = at.Format(time.DateOnly)
	}
	date = say.T("%s 周%s", date, dayOfWeek(int(at.Weekday())))
	switch {
	case day == "":
		return date + " " + clock
	case dated:
		return say.T("%s（%s）%s", day, date, clock)
	}
	return day + " " + clock
}
