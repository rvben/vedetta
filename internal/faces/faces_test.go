package faces

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/rvben/vedetta/internal/detect"
	"github.com/rvben/vedetta/internal/storage"
)

// oldDim is the vector length of another face model.
const oldDim = 128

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
