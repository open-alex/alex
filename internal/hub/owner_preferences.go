package hub

import (
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

const (
	noticeApproval     = "approval"
	noticeChoice       = "choice"
	noticeConfirmation = "confirmation"
	noticeFailure      = "failure"
	noticeSchedule     = "schedule"
	noticeWait         = "wait"
	noticeBatch        = "batch"
	noticeDone         = "done"
)

func checkNoticePreferences(p *domain.NoticePreferences) error {
	if p == nil {
		return nil
	}
	for _, key := range p.Muted {
		switch key {
		case noticeApproval, noticeChoice, noticeConfirmation, noticeFailure, noticeSchedule, noticeWait, noticeBatch, noticeDone, noticeMessage:
		default:
			return say.Errorf("请选择已有的提醒类型")
		}
	}
	q := p.Quiet
	if q == nil || !q.Enabled && q.Start == "" && q.End == "" && q.Weekend == nil && q.Zone == "" {
		return nil
	}
	if _, err := noticeLocation(q.Zone); err != nil {
		return say.Errorf("请选择有效的免打扰时区")
	}
	valid := func(clock string) bool {
		_, err := time.Parse("15:04", clock)
		return len(clock) == 5 && err == nil
	}
	for _, hours := range []*domain.NoticeHours{&q.NoticeHours, q.Weekend} {
		if hours != nil && (!valid(hours.Start) || !valid(hours.End) || hours.Start == hours.End) {
			return say.Errorf("请填写不同的免打扰开始和结束时间")
		}
	}
	return nil
}

func noticeLocation(zone string) (*time.Location, error) {
	if zone == "" {
		return time.Local, nil
	}
	return time.LoadLocation(zone)
}

// A night belongs to the day it started on. Compare wall clocks on the
// two calendar dates so a daylight-saving change does not move either end.
func noticeQuiet(p *domain.NoticePreferences, now time.Time) bool {
	if p == nil || p.Quiet == nil || !p.Quiet.Enabled {
		return false
	}
	q := p.Quiet
	loc, err := noticeLocation(q.Zone)
	if err != nil {
		return true // a missing time zone database should not wake the owner
	}
	local := now.In(loc)
	hours := func(day time.Weekday) domain.NoticeHours {
		if q.Weekend != nil && (day == time.Friday || day == time.Saturday) {
			return *q.Weekend
		}
		return q.NoticeHours
	}
	today, yesterday := hours(local.Weekday()), hours((local.Weekday()+6)%7)
	at := local.Format("15:04")
	return at >= today.Start && (today.End < today.Start || at < today.End) ||
		yesterday.End < yesterday.Start && at < yesterday.End
}

func noticeMuted(p *domain.NoticePreferences, kind string) bool {
	return p != nil && slices.Contains(p.Muted, kind)
}
