// Package faces keeps the stored faces and the people they belong to in line
// with the face model.
package faces

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"log/slog"
	"os"

	"github.com/rvben/vedetta/internal/detect"
	"github.com/rvben/vedetta/internal/reid"
	"github.com/rvben/vedetta/internal/storage"
)

// embeddingBytes is the stored size of a vector made by the face model.
const embeddingBytes = 4 * detect.FaceEmbeddingDim

// errImageUnreachable means that the image of a face cannot be opened now, but
// may exist: its drive is not there, or refuses to be read.
var errImageUnreachable = errors.New("image unreachable")

// ErrNotFound means that the face or the person does not exist.
var ErrNotFound = errors.New("face or person not found")

// Embedder computes the vector of a face from its saved image.
type Embedder func(saved *image.RGBA) ([]float32, error)

// Reembed replaces the stored vectors of another face model, which cannot be
// compared with the vectors of this one. It computes each from the saved image
// of the face, and then the centroid of each person who got such a vector or
// has no centroid that fits.
//
// A face whose image is missing, unreachable or unusable keeps its vector and
// never matches; the next call tries it again. A person without a usable face
// keeps the old centroid. They are recognized again once their images can be
// read, or once someone assigns a new face to them. Only a failing database is
// an error.
func Reembed(ctx context.Context, db *storage.DB, open func(path string) (*os.File, error), embed Embedder) error {
	stale, err := db.ListFacesWithOtherEmbeddingSize(embeddingBytes)
	if err != nil {
		return fmt.Errorf("list faces of another model: %w", err)
	}
	if len(stale) > 0 {
		slog.Info("updating stored faces for the current face model", "faces", len(stale))
	}
	var updated, unreachable int
	changed, waiting := make(map[int64]bool), make(map[int64]bool)
	for _, face := range stale {
		if err := ctx.Err(); err != nil {
			return err
		}
		vector, err := embedCrop(face.CropPath, open, embed)
		if err != nil {
			slog.Debug("stored face not updated", "face", face.ID, "error", err)
			if errors.Is(err, errImageUnreachable) {
				unreachable++
				if face.PersonID != nil {
					waiting[*face.PersonID] = true
				}
			}
			continue
		}
		if err := db.UpdateFaceEmbedding(face.ID, detect.Float32ToBytes(vector)); err != nil {
			return fmt.Errorf("update face %d: %w", face.ID, err)
		}
		updated++
		if face.PersonID != nil {
			changed[*face.PersonID] = true
		}
	}

	people, err := db.ListPeople()
	if err != nil {
		return fmt.Errorf("list people: %w", err)
	}
	var unusable []int64
	for _, person := range people {
		if len(person.Centroid) == embeddingBytes && !changed[person.ID] {
			continue
		}
		found := false
		if err := db.FaceTransaction(ctx, func(store storage.FaceStore) error {
			var err error
			found, err = RecomputeCentroid(store, person.ID)
			return err
		}); err != nil {
			return fmt.Errorf("update person %d: %w", person.ID, err)
		}
		// Someone without any centroid was never recognized by face.
		if !found && len(person.Centroid) > 0 && !waiting[person.ID] {
			unusable = append(unusable, person.ID)
		}
	}

	if len(stale) > 0 {
		slog.Info("updated stored faces", "updated", updated, "without_image", len(stale)-updated-unreachable)
	}
	if unreachable > 0 {
		slog.Warn("images of stored faces cannot be read, so these faces are not recognized: restart Vedetta when the drive with the snapshots is back",
			"faces", unreachable)
	}
	if len(unusable) > 0 {
		slog.Warn("no stored face of these people fits the current face model: assign a new face to each to recognize them again",
			"person_ids", unusable)
	}
	return nil
}

// RecomputeCentroid sets the centroid of a person to the mean of their faces.
// Without a face that fits the model it changes nothing and reports false.
func RecomputeCentroid(store storage.FaceStore, personID int64) (bool, error) {
	assigned, err := store.ListFacesByPerson(personID, 0)
	if err != nil {
		return false, err
	}
	vectors := make([][]float32, len(assigned))
	for i, face := range assigned {
		vectors[i] = detect.BytesToFloat32(face.Embedding)
	}
	centroid := reid.MeanNormalized(vectors, detect.FaceEmbeddingDim)
	if centroid == nil {
		return false, nil
	}
	return true, store.UpdatePersonCentroid(personID, detect.Float32ToBytes(centroid))
}

// Assign gives a face to a person and teaches them its vector, so that the
// person is recognized from then on.
func Assign(store storage.FaceStore, faceID, personID int64) error {
	face, err := store.GetFace(faceID)
	if err != nil {
		return err
	}
	person, err := store.GetPerson(personID)
	if err != nil {
		return err
	}
	if face == nil || person == nil {
		return ErrNotFound
	}
	known := face.PersonID != nil && *face.PersonID == personID
	if err := store.UpdateFacePerson(faceID, personID, 1.0); err != nil {
		return err
	}
	if len(face.Embedding) != embeddingBytes || known && len(person.Centroid) == embeddingBytes {
		return nil
	}
	centroid := reid.BlendCentroid(detect.BytesToFloat32(person.Centroid),
		detect.BytesToFloat32(face.Embedding), reid.PersonCentroidUpdateWeight)
	return store.UpdatePersonCentroid(personID, detect.Float32ToBytes(centroid))
}

// Rename gives a person another name, and takes the events that are named after
// them along.
func Rename(store storage.FaceStore, personID int64, name string) error {
	person, err := store.GetPerson(personID)
	if err != nil {
		return err
	}
	if person == nil {
		return ErrNotFound
	}
	if err := store.UpdatePersonName(personID, name); err != nil {
		return err
	}
	return store.RenamePersonEvents(personID, person.Name, name)
}

// Merge gives the faces of one person to another, deletes the first person and
// computes the centroid of the other from all faces. A target without a name
// takes that of the source. Without a face that fits the model, the target keeps
// a centroid that does, or takes that of the source.
func Merge(store storage.FaceStore, targetID, sourceID int64) error {
	target, err := store.GetPerson(targetID)
	if err != nil {
		return err
	}
	source, err := store.GetPerson(sourceID)
	if err != nil {
		return err
	}
	if target == nil || source == nil {
		return ErrNotFound
	}
	name := target.Name
	if name == "" && source.Name != "" {
		name = source.Name
		if err := Rename(store, targetID, name); err != nil {
			return err
		}
	}
	// Events are found by name. Those of the source must be found under the
	// target, and must not turn up for someone who gets the freed name later.
	if source.Name != name {
		if err := store.RenamePersonEvents(sourceID, source.Name, name); err != nil {
			return err
		}
	}
	if err := store.MergePeople(targetID, sourceID); err != nil {
		return err
	}
	found, err := RecomputeCentroid(store, targetID)
	if err != nil || found {
		return err
	}
	if len(target.Centroid) != embeddingBytes && len(source.Centroid) == embeddingBytes {
		return store.UpdatePersonCentroid(targetID, source.Centroid)
	}
	return nil
}

func embedCrop(path string, open func(string) (*os.File, error), embed Embedder) ([]float32, error) {
	if path == "" {
		return nil, fmt.Errorf("no image was saved")
	}
	f, err := open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errImageUnreachable, err)
	}
	defer func() { _ = f.Close() }()
	img, err := jpeg.Decode(f)
	if err != nil {
		return nil, err
	}
	if size := img.Bounds().Size(); size != image.Pt(detect.AlignedFaceSize, detect.AlignedFaceSize) {
		return nil, fmt.Errorf("the image is %dx%d, not an aligned face", size.X, size.Y)
	}
	saved := image.NewRGBA(image.Rect(0, 0, detect.AlignedFaceSize, detect.AlignedFaceSize))
	draw.Draw(saved, saved.Rect, img, img.Bounds().Min, draw.Src)
	return embed(saved)
}
