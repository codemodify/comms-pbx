package model

import (
	"slices"
	"strings"
	"time"

	"github.com/codemodify/comms-pbx/pbxapi"
	timex "goframework.io/xtend-time"
)

// ScheduleOf is s as goframework.io's xtend-time reads opening hours:
// hours ending at or before they start run past midnight (22:00 to 06:00),
// wall clocks across DST changes as RFC 5545 reads them.
func ScheduleOf(s pbxapi.Schedule) (timex.Schedule, error) {
	location, err := time.LoadLocation(s.TimeZone)
	if err != nil || s.TimeZone == "" {
		return timex.Schedule{}, invalid("time zone %q: Europe/Berlin, America/New_York", s.TimeZone)
	}
	out := timex.Schedule{Location: location}
	for _, hours := range s.Weekly {
		for _, day := range hours.Days {
			if !slices.Contains(weekdays, strings.ToLower(day)) {
				return timex.Schedule{}, invalid("day %q: mon, tue, wed, thu, fri, sat, sun", day)
			}
		}
		days, err := timex.ParseWeekdays(strings.Join(hours.Days, ","))
		if err != nil || len(hours.Days) == 0 {
			return timex.Schedule{}, invalid("opening hours are on some days: mon, tue, wed, thu, fri, sat, sun")
		}
		from, err1 := timex.ParseClock(hours.From)
		to, err2 := timex.ParseClock(hours.To)
		if err1 != nil || err2 != nil || !clock.MatchString(hours.From) || !clock.MatchString(hours.To) || hours.From == "24:00" {
			return timex.Schedule{}, invalid("hours %s-%s: 15:04 to 15:04 (an end before the start runs past midnight)", hours.From, hours.To)
		}
		out.Weekly = append(out.Weekly, timex.Hours{Days: days, From: from, To: to})
	}
	for _, closed := range s.Closed {
		from, err1 := timex.ParseDate(closed.From)
		to, err2 := timex.ParseDate(closed.To)
		if closed.To == "" {
			to, err2 = from, nil
		}
		if err1 != nil || err2 != nil || to.Before(from) {
			return timex.Schedule{}, invalid("closed %s to %s: dates as 2006-01-02, the end not before the start", closed.From, closed.To)
		}
		out.Closed = append(out.Closed, timex.DateRange{From: from, To: to, Name: closed.Name})
	}
	return out, nil
}

// Open says whether s is open at t, and a few words on why: the hours or
// the closed day, and when that changes.
func Open(s pbxapi.Schedule, t time.Time) (bool, string) {
	schedule, err := ScheduleOf(s)
	if err != nil {
		return false, err.Error()
	}
	local := t.In(schedule.Location)
	status := schedule.At(t)
	var why string
	switch {
	case status.Open:
		hours := s.Weekly[status.Hours]
		why = "open " + weekdays[local.Weekday()] + " " + hours.From + "-" + hours.To + " " + s.TimeZone
	case status.Closed >= 0:
		why = "closed on " + local.Format(time.DateOnly)
		if status.Name != "" {
			why += " (" + status.Name + ")"
		}
	default:
		why = "outside the hours, " + weekdays[local.Weekday()] + " " + local.Format("15:04") + " " + s.TimeZone
	}
	if !status.Until.IsZero() {
		next := "opens"
		if status.Open {
			next = "closes"
		}
		why += "; " + next + " " + strings.ToLower(status.Until.In(schedule.Location).Format("Mon 2006-01-02 15:04"))
	}
	return status.Open, why
}
