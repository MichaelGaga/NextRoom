package main

import (
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"time"
)

const autoBring = 50 << 20 // files copied there come here by themselves up to this size

// add queues a job. One goes at a time per PC, so they don't slow each other down.
func (d *device) add(j *job) {
	d.mu.Lock()
	d.jobs = append(d.jobs, j)
	start := !d.working
	d.working = true
	d.mu.Unlock()
	if start {
		go d.work()
	}
	d.touch()
}

func (d *device) touch() { d.redraw(d, image.Rect(0, 0, 1, 1)) }

func (d *device) work() {
	for {
		d.mu.Lock()
		if len(d.jobs) == 0 {
			d.working = false
			d.mu.Unlock()
			return
		}
		j := d.jobs[0]
		d.jobs = d.jobs[1:]
		d.job = j
		addr, pw := d.Addr, d.Password
		d.mu.Unlock()
		if s, _ := j.now(); s == jobWaiting {
			j.set(jobGoing, nil)
			d.touch()
			got, err := j.run(addr, pw, os.TempDir(), diskSpace, d.touch)
			j.left = got.left
			if err != nil {
				j.set(jobFailed, err)
			} else {
				if j.after != nil {
					j.after(j, got)
				}
				j.set(jobDone, nil)
			}
		}
		d.touch()
		time.AfterFunc(showFor+50*time.Millisecond, d.touch)
		time.AfterFunc(2*showFor+50*time.Millisecond, d.touch)
	}
}

// pasteHere is how files that came here are pasted.
var pasteHere = "Ctrl+V anywhere on this PC"

var diskSpace func(string) uint64 // set where Windows can be asked

const showFor = 8 * time.Second

func sending(kind byte, paths []string) *job {
	return &job{kind: kind, paths: paths, name: things(len(paths), filepath.Base(paths[0]))}
}

func bringing(o offer) *job {
	return &job{kind: fromThere, offer: o, name: things(o.Count, o.Name)}
}

// news is what the strip under the picture says: about files on their way, just arrived,
// or waiting to be fetched. part is how far along, or below zero. The caller holds d.mu.
func (d *device) news(now time.Time) (text string, part float64, first, second string) {
	part = -1
	if j := d.job; j != nil {
		j.mu.Lock()
		state, err, ended, began := j.state, j.err, j.ended, j.began
		j.mu.Unlock()
		done, total := j.done.Load(), j.total.Load()
		verb := "Sending " + j.name + " to " + d.label()
		if j.kind == fromThere {
			verb = "Bringing " + j.name + " here"
		}
		more := ""
		if j.left > 0 {
			more = fmt.Sprintf(" %d couldn't be copied.", j.left)
		}
		is := "is"
		if j.kind == fromThere && j.offer.Count > 1 || len(j.paths) > 1 {
			is = "are"
		}
		switch {
		case state <= jobGoing:
			if total == 0 {
				return verb, 0, "Cancel", ""
			}
			part = float64(done) / float64(total)
			text = fmt.Sprintf("%s: %.0f%% of %s", verb, part*100, size(total))
			if s := now.Sub(began).Seconds(); s > 1 {
				text += fmt.Sprintf(", %s a second", size(int64(float64(done)/s)))
			}
			if n := len(d.jobs); n > 0 {
				text += fmt.Sprintf(". %d more waiting", n)
			}
			return text, part, "Cancel", ""
		case state == jobFailed && now.Sub(ended) < 2*showFor:
			if errors.Is(err, errCancelled) {
				if now.Sub(ended) < showFor/2 {
					return "Cancelled. Nothing was left behind.", -1, "", ""
				}
				break
			}
			why := err.Error()
			if errors.Is(err, errOld) {
				why = "open Next Room " + version + " there first"
			}
			return "Couldn't copy " + j.name + ": " + why, -1, "OK", ""
		case state == jobDone && (now.Sub(ended) < showFor || more != "" && now.Sub(ended) < 2*showFor):
			switch j.kind {
			case toDesktop:
				return j.name + " " + is + " on " + d.label() + "'s desktop." + more, -1, "OK", ""
			case toPaste:
				if !j.pasted || more != "" {
					return j.name + " " + is + " ready there. Press Ctrl+V on " + d.label() + "." + more, -1, "OK", ""
				}
			case fromThere:
				return j.name + " " + is + " ready. Press " + pasteHere + "." + more, -1, "Open folder", "OK"
			}
		}
	}
	if o := d.offer; o != nil {
		return things(o.Count, o.Name) + " copied on " + d.label() + ", " + size(o.Size), -1, "Bring here", "Not now"
	}
	return "", -1, "", ""
}
