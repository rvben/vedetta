package media

import "time"

const (
	// overrunRetryInterval is how long after a failed open the next one is
	// tried, once the failed one has returned.
	overrunRetryInterval = 5 * time.Second

	// overrunReportDelay is how long the next file has to be out of reach
	// before that is reported. A disk that spins up misses the first attempt
	// and succeeds at the second, which falls within this time.
	overrunReportDelay = 30 * time.Second
)

// segmentOverrun tracks a segment that runs on past its end because the next
// file cannot be opened. It is reported once it lasts, at intervals after that
// and when it ends.
type segmentOverrun struct {
	since      time.Time // first failed open; zero while there is none
	retryAt    time.Time // earliest next open
	err        error     // what the last open failed with
	lastReport time.Time
}

// ongoing reports whether an open has failed and none has succeeded since.
func (o *segmentOverrun) ongoing() bool { return !o.since.IsZero() }

// failed records an open that failed.
func (o *segmentOverrun) failed(now time.Time, err error) {
	if o.since.IsZero() {
		o.since = now
	}
	o.err = err
	o.retryAt = now.Add(overrunRetryInterval)
}

// report reports whether the overrun is worth a line in the log now.
func (o *segmentOverrun) report(now time.Time) bool {
	if now.Sub(o.since) < overrunReportDelay || now.Sub(o.lastReport) < writeOutageReportInterval {
		return false
	}
	o.lastReport = now
	return true
}

// end records that the segment is closed. It returns how long the overrun
// lasted and whether it was reported.
func (o *segmentOverrun) end(now time.Time) (lasted time.Duration, reported bool) {
	lasted, reported = now.Sub(o.since), !o.lastReport.IsZero()
	*o = segmentOverrun{}
	return lasted, reported
}
