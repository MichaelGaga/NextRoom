package main

import "time"

// Full screen, the part Windows and the Mac share.

const barSays = "Push the mouse up here to see this again"

// barStep says whether the bar should be out. at is since when the mouse has been at the top
// while it's away, and until when it stays while it's out.
func barStep(out, top, over, busy, live bool, at *time.Time, now time.Time) bool {
	if out {
		if top || over || !live {
			if t := now.Add(700 * time.Millisecond); t.After(*at) {
				*at = t
			}
		}
		if now.Before(*at) {
			return true
		}
		*at = time.Time{}
		return false
	}
	switch {
	case !live:
	case !top || busy:
		*at = time.Time{}
		return false
	case at.IsZero():
		*at = now
		return false
	case now.Sub(*at) < 300*time.Millisecond:
		return false
	}
	*at = now.Add(700 * time.Millisecond)
	return true
}
