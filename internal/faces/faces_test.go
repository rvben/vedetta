package faces

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/detect"
	"github.com/rvben/vedetta/internal/snapshot"
	"github.com/rvben/vedetta/internal/storage"
)

// oldDim is the vector length of a face model Vedetta used before.
const oldDim = 512

func newDB(t *testing.T) *storage.DB {
	t.Helper()
	db, err := storage.New(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// axis is a unit vector along one dimension.
func axis(dim, i int) []float32 {
	v := make([]float32, dim)
	v[i] = 1
	return v
}

func addPerson(t *testing.T, db *storage.DB, name string, centroid []float32) int64 {
	t.Helper()
	var stored []byte
	if centroid != nil {
		stored = detect.Float32ToBytes(centroid)
	}
	id, err := db.SavePerson(name, false, stored)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func addFace(t *testing.T, db *storage.DB, person int64, vector []float32, crop string) int64 {
	t.Helper()
	face := storage.Face{Camera: "porch", Embedding: detect.Float32ToBytes(vector), CropPath: crop,
		Confidence: 0.9, Timestamp: time.Now()}
	if person != 0 {
		face.PersonID = &person
	}
	id, err := db.SaveFace(face)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func centroidOf(t *testing.T, db *storage.DB, id int64) []float32 {
	t.Helper()
	person, err := db.GetPerson(id)
	if err != nil || person == nil {
		t.Fatalf("person %d: %v, %v", id, person, err)
	}
	return detect.BytesToFloat32(person.Centroid)
}

func wantVector(t *testing.T, what string, got, want []float32) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s has %d values, want %d", what, len(got), len(want))
	}
	for i := range got {
		if math.Abs(float64(got[i]-want[i])) > 1e-5 {
			t.Fatalf("%s differs at %d: %v, want %v", what, i, got[i], want[i])
		}
	}
}

// saveCrop writes an evenly gray image of a face.
func saveCrop(t *testing.T, size int, gray uint8) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := range size {
		for x := range size {
			img.SetRGBA(x, y, color.RGBA{gray, gray, gray, 255})
		}
	}
	path := filepath.Join(t.TempDir(), "face.jpg")
	if err := snapshot.SaveSnapshot(img, path, 90); err != nil {
		t.Fatal(err)
	}
	return path
}

// embedGray maps a dark image to the first axis and a light one to the second.
func embedGray(t *testing.T, calls *int) Embedder {
	return func(aligned *image.RGBA) ([]float32, error) {
		*calls++
		if aligned.Rect != image.Rect(0, 0, detect.AlignedFaceSize, detect.AlignedFaceSize) {
			t.Errorf("embedding an image of %v", aligned.Rect)
		}
		if aligned.Pix[0] < 128 {
			return axis(detect.FaceEmbeddingDim, 0), nil
		}
		return axis(detect.FaceEmbeddingDim, 1), nil
	}
}

func storedVectors(t *testing.T, db *storage.DB, person int64) map[int64][]float32 {
	t.Helper()
	var list []storage.Face
	var err error
	if person == 0 {
		list, err = db.ListUnmatchedFaces(0)
	} else {
		list, err = db.ListFacesByPerson(person, 0)
	}
	if err != nil {
		t.Fatal(err)
	}
	vectors := make(map[int64][]float32)
	for _, face := range list {
		vectors[face.ID] = detect.BytesToFloat32(face.Embedding)
	}
	return vectors
}

func TestReembed(t *testing.T) {
	const dim = detect.FaceEmbeddingDim
	db := newDB(t)
	dark, light := saveCrop(t, detect.AlignedFaceSize, 20), saveCrop(t, detect.AlignedFaceSize, 230)

	both := addPerson(t, db, "both images", axis(oldDim, 5))
	darkFace := addFace(t, db, both, axis(oldDim, 5), dark)
	lightFace := addFace(t, db, both, axis(oldDim, 5), light)
	goneFace := addFace(t, db, both, axis(oldDim, 5), filepath.Join(t.TempDir(), "gone.jpg"))

	noImage := addPerson(t, db, "no image", axis(oldDim, 6))
	addFace(t, db, noImage, axis(oldDim, 6), "")
	addFace(t, db, noImage, axis(oldDim, 6), saveCrop(t, 64, 20))

	noFaces := addPerson(t, db, "no faces", axis(oldDim, 7))
	never := addPerson(t, db, "never seen by face", nil)
	noCentroid := addPerson(t, db, "assigned by hand", nil)
	addFace(t, db, noCentroid, axis(dim, 9), "")

	current := addPerson(t, db, "current", axis(dim, 3))
	currentFace := addFace(t, db, current, axis(dim, 4), dark)
	unmatched := addFace(t, db, 0, axis(oldDim, 8), light)

	var calls int
	open := func(path string) (*os.File, error) { return os.Open(path) }
	if err := Reembed(context.Background(), db, open, embedGray(t, &calls)); err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Errorf("embedded %d images, want 3", calls)
	}

	vectors := storedVectors(t, db, both)
	wantVector(t, "face with a dark image", vectors[darkFace], axis(dim, 0))
	wantVector(t, "face with a light image", vectors[lightFace], axis(dim, 1))
	wantVector(t, "face without its image", vectors[goneFace], axis(oldDim, 5))
	wantVector(t, "unmatched face", storedVectors(t, db, 0)[unmatched], axis(dim, 1))
	wantVector(t, "face of this model", storedVectors(t, db, current)[currentFace], axis(dim, 4))

	mean := make([]float32, dim)
	mean[0], mean[1] = float32(math.Sqrt2/2), float32(math.Sqrt2/2)
	wantVector(t, "person with images", centroidOf(t, db, both), mean)
	wantVector(t, "person without images", centroidOf(t, db, noImage), axis(oldDim, 6))
	wantVector(t, "person without faces", centroidOf(t, db, noFaces), axis(oldDim, 7))
	wantVector(t, "person never seen by face", centroidOf(t, db, never), nil)
	wantVector(t, "person without a centroid", centroidOf(t, db, noCentroid), axis(dim, 9))
	wantVector(t, "person of this model", centroidOf(t, db, current), axis(dim, 3))

	// The faces that are done are not embedded again.
	calls = 0
	if err := Reembed(context.Background(), db, open, embedGray(t, &calls)); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Errorf("the second run embedded %d images", calls)
	}
}

// logTo collects what is logged during the test.
func logTo(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logged bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	return &logged
}

func TestReembedFinishesWhenADriveIsBack(t *testing.T) {
	const dim = detect.FaceEmbeddingDim
	const advice = "assign a new face"
	db := newDB(t)
	dark, light := saveCrop(t, detect.AlignedFaceSize, 20), saveCrop(t, detect.AlignedFaceSize, 230)

	partly := addPerson(t, db, "one image on the drive", axis(oldDim, 5))
	addFace(t, db, partly, axis(oldDim, 5), dark)
	addFace(t, db, partly, axis(oldDim, 5), light)
	wholly := addPerson(t, db, "all images on the drive", axis(oldDim, 6))
	addFace(t, db, wholly, axis(oldDim, 6), light)

	online := false
	open := func(path string) (*os.File, error) {
		if path == light && !online {
			return nil, errors.New("media volume unavailable")
		}
		return os.Open(path)
	}
	reembed := func() string {
		t.Helper()
		logged := logTo(t)
		if err := Reembed(context.Background(), db, open, embedGray(t, new(int))); err != nil {
			t.Fatal(err)
		}
		return logged.String()
	}

	logged := reembed()
	wantVector(t, "person with one image left", centroidOf(t, db, partly), axis(dim, 0))
	wantVector(t, "person without images", centroidOf(t, db, wholly), axis(oldDim, 6))
	if !strings.Contains(logged, "restart Vedetta") || !strings.Contains(logged, "faces=2") {
		t.Errorf("the log does not report the two images that cannot be read:\n%s", logged)
	}
	if strings.Contains(logged, advice) {
		t.Errorf("the log asks for new faces while the images may come back:\n%s", logged)
	}

	online = true
	logged = reembed()
	mean := make([]float32, dim)
	mean[0], mean[1] = float32(math.Sqrt2/2), float32(math.Sqrt2/2)
	wantVector(t, "person with both images", centroidOf(t, db, partly), mean)
	wantVector(t, "person with their image back", centroidOf(t, db, wholly), axis(dim, 1))
	if strings.Contains(logged, "level=WARN") {
		t.Errorf("a warning after every face was converted:\n%s", logged)
	}
}

func TestReembedAsksForNewFacesWhenImagesAreGone(t *testing.T) {
	db := newDB(t)
	person := addPerson(t, db, "image deleted", axis(oldDim, 5))
	addFace(t, db, person, axis(oldDim, 5), filepath.Join(t.TempDir(), "gone.jpg"))
	logged := logTo(t)
	if err := Reembed(context.Background(), db, os.Open, embedGray(t, new(int))); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logged.String(), "assign a new face") || strings.Contains(logged.String(), "restart Vedetta") {
		t.Errorf("wrong advice for an image that is gone:\n%s", logged)
	}
}

func TestReembedSkipsAFaceThatCannotBeEmbedded(t *testing.T) {
	db := newDB(t)
	face := addFace(t, db, 0, axis(oldDim, 1), saveCrop(t, detect.AlignedFaceSize, 20))
	open := func(path string) (*os.File, error) { return os.Open(path) }
	err := Reembed(context.Background(), db, open, func(*image.RGBA) ([]float32, error) {
		return nil, errors.New("no direction")
	})
	if err != nil {
		t.Fatal(err)
	}
	wantVector(t, "face", storedVectors(t, db, 0)[face], axis(oldDim, 1))
}

func TestReembedStopsWithItsContext(t *testing.T) {
	db := newDB(t)
	crop := saveCrop(t, detect.AlignedFaceSize, 20)
	addFace(t, db, 0, axis(oldDim, 1), crop)
	addFace(t, db, 0, axis(oldDim, 1), crop)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls int
	embed := embedGray(t, &calls)
	open := func(path string) (*os.File, error) { return os.Open(path) }
	err := Reembed(ctx, db, open, func(aligned *image.RGBA) ([]float32, error) {
		cancel()
		return embed(aligned)
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("error %v after %d images, want canceled after 1", err, calls)
	}
}

func TestReembedReportsAFailingDatabase(t *testing.T) {
	db := newDB(t)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := Reembed(context.Background(), db, os.Open, nil); err == nil {
		t.Fatal("a closed database is not an error")
	}
}

func inTransaction(t *testing.T, db *storage.DB, apply func(storage.FaceStore) error) error {
	t.Helper()
	return db.FaceTransaction(context.Background(), apply)
}

func TestAssign(t *testing.T) {
	const dim = detect.FaceEmbeddingDim
	db := newDB(t)
	blended := reidBlend(axis(dim, 0), axis(dim, 1))
	for _, tc := range []struct {
		name           string
		centroid, face []float32
		again          bool
		want           []float32
	}{
		{"a new person learns the face", nil, axis(dim, 1), false, axis(dim, 1)},
		{"a known person learns from the face", axis(dim, 0), axis(dim, 1), false, blended},
		{"the same face teaches once", axis(dim, 0), axis(dim, 1), true, blended},
		{"a centroid of another model is replaced", axis(oldDim, 0), axis(dim, 1), false, axis(dim, 1)},
		{"a face of another model teaches nothing", axis(dim, 0), axis(oldDim, 1), false, axis(dim, 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			person := addPerson(t, db, "someone", tc.centroid)
			face := addFace(t, db, 0, tc.face, "")
			for range map[bool]int{false: 1, true: 2}[tc.again] {
				if err := inTransaction(t, db, func(s storage.FaceStore) error { return Assign(s, face, person) }); err != nil {
					t.Fatal(err)
				}
			}
			if _, ok := storedVectors(t, db, person)[face]; !ok {
				t.Error("the face is not assigned")
			}
			wantVector(t, "centroid", centroidOf(t, db, person), tc.want)
		})
	}

	person, face := addPerson(t, db, "someone", nil), addFace(t, db, 0, axis(dim, 0), "")
	for _, ids := range [][2]int64{{face, 9999}, {9999, person}} {
		err := inTransaction(t, db, func(s storage.FaceStore) error { return Assign(s, ids[0], ids[1]) })
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("assign face %d to person %d: %v, want not found", ids[0], ids[1], err)
		}
	}
}

// reidBlend is a centroid of 0.7 and a new face of 0.3 along two axes.
func reidBlend(old, face []float32) []float32 {
	out := make([]float32, len(old))
	for i := range out {
		out[i] = float32((0.7*float64(old[i]) + 0.3*float64(face[i])) / math.Sqrt(0.7*0.7+0.3*0.3))
	}
	return out
}

func TestMerge(t *testing.T) {
	const dim = detect.FaceEmbeddingDim
	db := newDB(t)
	mean := make([]float32, dim)
	mean[1], mean[2] = float32(math.Sqrt2/2), float32(math.Sqrt2/2)
	for _, tc := range []struct {
		name                     string
		target, source           []float32
		targetFaces, sourceFaces [][]float32
		want                     []float32
	}{
		{"the mean of all faces", axis(dim, 1), axis(dim, 2), [][]float32{axis(dim, 1)}, [][]float32{axis(dim, 2)}, mean},
		{"faces of another model do not count, first or last", axis(dim, 1), axis(dim, 2),
			[][]float32{axis(oldDim, 7), axis(dim, 1), axis(oldDim, 7)}, [][]float32{axis(oldDim, 7), axis(dim, 2)}, mean},
		{"only faces of another model", axis(dim, 1), axis(oldDim, 7), nil, [][]float32{axis(oldDim, 7)}, axis(dim, 1)},
		{"the source is the only one who is known", axis(oldDim, 7), axis(dim, 2), nil, nil, axis(dim, 2)},
		{"nobody is known", axis(oldDim, 7), nil, nil, nil, axis(oldDim, 7)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target, source := addPerson(t, db, "target", tc.target), addPerson(t, db, "source", tc.source)
			for _, v := range tc.targetFaces {
				addFace(t, db, target, v, "")
			}
			for _, v := range tc.sourceFaces {
				addFace(t, db, source, v, "")
			}
			if err := inTransaction(t, db, func(s storage.FaceStore) error { return Merge(s, target, source) }); err != nil {
				t.Fatal(err)
			}
			if gone, err := db.GetPerson(source); gone != nil || err != nil {
				t.Errorf("source after the merge: %v, %v", gone, err)
			}
			if got, want := len(storedVectors(t, db, target)), len(tc.targetFaces)+len(tc.sourceFaces); got != want {
				t.Errorf("target has %d faces, want %d", got, want)
			}
			wantVector(t, "centroid", centroidOf(t, db, target), tc.want)
		})
	}

	person := addPerson(t, db, "someone", axis(dim, 0))
	for _, ids := range [][2]int64{{person, 9999}, {9999, person}} {
		err := inTransaction(t, db, func(s storage.FaceStore) error { return Merge(s, ids[0], ids[1]) })
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("merge %d into %d: %v, want not found", ids[1], ids[0], err)
		}
	}
	if kept, err := db.GetPerson(person); kept == nil || err != nil {
		t.Errorf("a merge with nobody removed the person: %v", err)
	}
}

// Events are listed by name. After a merge the events of both people carry the
// name that is left. Events can show more than one person, so those that are
// named after someone else keep that name.
func TestMergeMovesTheEvents(t *testing.T) {
	for _, tc := range []struct {
		name, target, source   string
		wantName               string
		targetEvent, wantEvent string
		sourceEvent, wantMoved string
	}{
		{"both have a name", "Anna", "Ana", "Anna", "Anna", "Anna", "Ana", "Anna"},
		{"the source has no name", "Anna", "", "Anna", "Anna", "Anna", "", "Anna"},
		{"the target has no name", "", "Ana", "Ana", "", "Ana", "Ana", "Ana"},
		{"nobody has a name", "", "", "", "", "", "", ""},
		{"named after someone else", "Anna", "Ana", "Anna", "Bob", "Bob", "Bob", "Bob"},
		{"no name, named after someone else", "Anna", "", "Anna", "Bob", "Bob", "Bob", "Bob"},
		{"ignored", "", "Ana", "Ana", "_ignored", "_ignored", "_ignored", "_ignored"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newDB(t)
			target, source := addPerson(t, db, tc.target, nil), addPerson(t, db, tc.source, nil)
			for id, label := range map[string]string{"target": tc.targetEvent, "source": tc.sourceEvent, "elsewhere": "Ana"} {
				if err := db.SaveEvent(camera.Event{ID: id, CameraName: "porch", Label: "person", SubLabel: label, Timestamp: time.Now()}); err != nil {
					t.Fatal(err)
				}
			}
			namesake := addPerson(t, db, "Ana", nil)
			for event, person := range map[string]*int64{"target": &target, "source": &source, "elsewhere": &namesake} {
				if _, err := db.SaveFace(storage.Face{EventID: event, Camera: "porch", PersonID: person, Embedding: detect.Float32ToBytes(axis(detect.FaceEmbeddingDim, 1)), Timestamp: time.Now()}); err != nil {
					t.Fatal(err)
				}
			}

			if err := inTransaction(t, db, func(s storage.FaceStore) error { return Merge(s, target, source) }); err != nil {
				t.Fatal(err)
			}

			if left, err := db.GetPerson(target); err != nil || left == nil {
				t.Errorf("person after the merge: %v, %v", left, err)
			} else if left.Name != tc.wantName {
				t.Errorf("the person is called %q after the merge, want %q", left.Name, tc.wantName)
			}
			for id, want := range map[string]string{"target": tc.wantEvent, "source": tc.wantMoved, "elsewhere": "Ana"} {
				if ev, err := db.GetEventByID(id); err != nil || ev == nil {
					t.Errorf("event %s after the merge: %v, %v", id, ev, err)
				} else if ev.SubLabel != want {
					t.Errorf("event %s is named %q after the merge, want %q", id, ev.SubLabel, want)
				}
			}
		})
	}
}

// A person can be added from an event without a face in it. That event is
// theirs too: it goes along when they get another name or are merged.
func TestTheEventAPersonWasAddedFromGoesAlong(t *testing.T) {
	for _, tc := range []struct {
		name, label, want string
		change            func(s storage.FaceStore, person, other int64) error
	}{
		{"renamed", "Ana", "Anna", func(s storage.FaceStore, person, _ int64) error { return Rename(s, person, "Anna") }},
		{"merged", "Ana", "Bob", func(s storage.FaceStore, person, other int64) error { return Merge(s, other, person) }},
		{"named after someone else since", "Carl", "Carl", func(s storage.FaceStore, person, _ int64) error { return Rename(s, person, "Anna") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newDB(t)
			for id, label := range map[string]string{"source": tc.label, "elsewhere": "Ana"} {
				if err := db.SaveEvent(camera.Event{ID: id, CameraName: "porch", Label: "person", SubLabel: label, Timestamp: time.Now()}); err != nil {
					t.Fatal(err)
				}
			}
			person, err := db.SavePersonWithEvent("Ana", false, nil, "source")
			if err != nil {
				t.Fatal(err)
			}
			other := addPerson(t, db, "Bob", nil)

			if err := inTransaction(t, db, func(s storage.FaceStore) error { return tc.change(s, person, other) }); err != nil {
				t.Fatal(err)
			}

			for id, want := range map[string]string{"source": tc.want, "elsewhere": "Ana"} {
				if ev, err := db.GetEventByID(id); err != nil || ev == nil {
					t.Errorf("event %s: %v, %v", id, ev, err)
				} else if ev.SubLabel != want {
					t.Errorf("event %s is named %q, want %q", id, ev.SubLabel, want)
				}
			}
		})
	}
}
