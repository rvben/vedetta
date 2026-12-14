package camera

import (
	"encoding/json"
	"image"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/rvben/vedetta/internal/detect"
)

// Reference describes the appearance of a fixed region in one camera's
// detection stream. A label or a location alone cannot identify a repeat.
type Reference struct {
	EventID       string `json:"-"` // set by the feedback store for live corrections
	Label         string
	Box           [4]int
	Width, Height int
	Pixels        []byte
}

// SceneStore keeps recent parking observations and user corrections local.
type SceneStore interface {
	GetKV(string) (string, bool, error)
	SetKV(string, string) error
	FalsePositives(string) ([]Reference, error)
}

// SnapshotReference samples the clean detector snapshot in event coordinates.
func SnapshotReference(e Event, img *image.RGBA) Reference {
	ref := Reference{Label: e.Label, Box: e.Box, Width: img.Rect.Dx(), Height: img.Rect.Dy()}
	ref.Pixels = ref.sample(img.Pix, img.Stride, 4)
	return ref
}

// Average sixteen samples per cell to tolerate JPEG and sensor noise.
func (r Reference) sample(data []byte, stride, channels int) []byte {
	x, y, right, bottom := r.Box[0], r.Box[1], r.Box[2], r.Box[3]
	w, h := right-x, bottom-y
	if x < 0 || y < 0 || right > r.Width || bottom > r.Height || w < 8 || h < 8 || len(data) < stride*r.Height {
		return nil
	}
	grid := make([]byte, 8*8*3)
	for i := range 64 {
		var sum [3]int
		for j := range 16 {
			px := x + ((i%8*4+j%4)*2+1)*w/64
			py := y + ((i/8*4+j/4)*2+1)*h/64
			pos := py*stride + px*channels
			for k := range 3 {
				sum[k] += int(data[pos+k])
			}
		}
		for k := range 3 {
			grid[i*3+k] = byte(sum[k] / 16)
		}
	}
	return grid
}

func (r Reference) sameRegion(o detect.TrackedObject, f *detectFrame) bool {
	if o.Label != r.Label || f.w != r.Width || f.h != r.Height || len(r.Pixels) != 8*8*3 {
		return false
	}
	for i, v := range o.Box {
		tolerance := max(2, (r.Box[i%2+2]-r.Box[i%2])/10)
		if v < r.Box[i]-tolerance || v > r.Box[i]+tolerance {
			return false
		}
	}
	return true
}

func (r Reference) matches(o detect.TrackedObject, f *detectFrame) bool {
	return r.sameRegion(o, f) && similarPixels(r.Pixels, r.sample(f.RGB24(), 3*f.w, 3))
}

func similarPixels(reference, pixels []byte) bool {
	// Compare the same pixels even when the detector box jitters. A large
	// local change matters even if the rest of the patch is unchanged.
	if len(pixels) != 8*8*3 || len(pixels) != len(reference) {
		return false
	}
	total := 0
	for i, v := range pixels {
		delta := int(v) - int(reference[i])
		delta = max(delta, -delta)
		if delta > 28 {
			return false
		}
		total += delta
	}
	return total <= 8*len(pixels)
}

const parkedLifetime = 5 * time.Minute

type parkedSighting struct {
	Reference
	Seen time.Time
	// Only a live track can own a sighting. A restart resets these fields.
	track     int
	resumed   bool
	candidate []byte
}

type sceneMemory struct {
	parked   []parkedSighting
	feedback atomic.Pointer[[]Reference]
	updates  chan []parkedSighting
	done     chan struct{}
}

func newScene(name string, store SceneStore, refresh <-chan struct{}) *sceneMemory {
	s := &sceneMemory{updates: make(chan []parkedSighting, 1), done: make(chan struct{})}
	key := "parked:" + name
	if raw, ok, err := store.GetKV(key); err != nil {
		slog.Warn("cannot read parked vehicles", "camera", name, "error", err)
	} else if ok {
		var saved []parkedSighting
		if err := json.Unmarshal([]byte(raw), &saved); err != nil {
			slog.Warn("invalid parked vehicles", "camera", name, "error", err)
		} else {
			for _, p := range saved {
				if age := time.Since(p.Seen); age >= 0 && age < parkedLifetime {
					s.parked = append(s.parked, p)
				}
			}
			if len(saved) != len(s.parked) {
				s.save()
			}
		}
	}
	reload := func() {
		refs, err := store.FalsePositives(name)
		if err != nil {
			slog.Warn("cannot read detection feedback", "camera", name, "error", err)
			return
		}
		s.feedback.Store(&refs)
	}
	reload()
	go func() {
		defer close(s.done)
		// Retention can also remove the event behind a correction.
		tick := time.NewTicker(time.Minute)
		defer tick.Stop()
		for {
			select {
			case <-refresh:
				reload()
			case <-tick.C:
				reload()
			case parked, ok := <-s.updates:
				if !ok {
					return
				}
				data, err := json.Marshal(parked)
				if err == nil {
					err = store.SetKV(key, string(data))
				}
				if err != nil {
					slog.Warn("cannot save parked vehicles", "camera", name, "error", err)
				}
			}
		}
	}()
	return s
}

func (s *sceneMemory) close() { close(s.updates); <-s.done }

// Only the detector sends updates. Replace a queued snapshot when SQLite is
// busy, so the latest complete state wins and frame processing never waits.
func (s *sceneMemory) save() {
	select {
	case <-s.updates:
	default:
	}
	s.updates <- append([]parkedSighting{}, s.parked...)
}

func (s *sceneMemory) forget(id int) {
	for i, p := range s.parked {
		if p.track == id {
			s.parked = append(s.parked[:i], s.parked[i+1:]...)
			s.save()
			return
		}
	}
}

func (s *sceneMemory) marked(eventID string) bool {
	if refs := s.feedback.Load(); refs != nil {
		for _, ref := range *refs {
			if ref.EventID == eventID {
				return true
			}
		}
	}
	return false
}

func (s *sceneMemory) repeat(o detect.TrackedObject, f *detectFrame) bool {
	refs := s.feedback.Load()
	if o.Moved || refs == nil {
		return false
	}
	for _, r := range *refs {
		if r.matches(o, f) {
			return true
		}
	}
	return false
}

// A resumed track has no event in this process. Its first movement goes
// through the ordinary alert path with a fresh snapshot and event ID.
func (s *sceneMemory) resume(o detect.TrackedObject, f *detectFrame, active bool) bool {
	if !detect.IsParkableVehicle(o.Label) {
		return false
	}
	now := time.Now()
	for i := range s.parked {
		p := &s.parked[i]
		if p.track != o.TrackID {
			continue
		}
		if !o.Parked && o.Moved {
			s.forget(o.TrackID)
			return false
		}
		if !o.Parked || !p.sameRegion(o, f) {
			p.candidate = nil
		} else if now.Sub(p.Seen) >= stationaryReconfirmInterval {
			// A light switch can change the whole patch. Require two
			// agreeing observations before adopting a new appearance.
			current := p.sample(f.RGB24(), 3*f.w, 3)
			if similarPixels(p.Pixels, current) || similarPixels(p.candidate, current) {
				p.Pixels, p.Seen, p.candidate = current, now, nil
				s.save()
			} else {
				p.candidate = current
			}
		}
		return p.resumed
	}
	if !o.Parked {
		return false
	}
	// A vehicle can settle long after its arrival event was sent.
	if active {
		s.remember(o, f)
		return false
	}
	for i := range s.parked {
		p := &s.parked[i]
		if !o.Moved && p.track == 0 && now.Sub(p.Seen) < parkedLifetime && p.matches(o, f) {
			p.track, p.resumed, p.Seen = o.TrackID, true, now
			p.Pixels = p.sample(f.RGB24(), 3*f.w, 3)
			s.save()
			return true
		}
	}
	return false
}

func (s *sceneMemory) remember(o detect.TrackedObject, f *detectFrame) {
	if !o.Parked {
		return
	}
	r := Reference{Label: o.Label, Box: o.Box, Width: f.w, Height: f.h}
	r.Pixels = r.sample(f.RGB24(), 3*f.w, 3)
	if len(r.Pixels) == 0 {
		return
	}
	s.parked = append(s.parked, parkedSighting{Reference: r, Seen: time.Now(), track: o.TrackID})
	s.save()
}
