package storage

import "time"

// SpendPeriodBounds returns the half-open UTC [start, end) bounds of the
// calendar day and month containing now, as the canonical
// 'YYYY-MM-DD HH:MM:SS' strings stored in agent_runs.created_at. It is the one
// day/month boundary shared by the spend cap, the usage tables and the
// dashboard's "today" figures.
func SpendPeriodBounds(now time.Time) (dayStart, dayEnd, monthStart, monthEnd string) {
	const layout = "2006-01-02 15:04:05"
	now = now.UTC()
	d := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	m := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	return d.Format(layout), d.AddDate(0, 0, 1).Format(layout),
		m.Format(layout), m.AddDate(0, 1, 0).Format(layout)
}
