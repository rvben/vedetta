// Package faces keeps the stored faces and the people they belong to in line
// with the face model.
package faces

import (
	"errors"

	"github.com/rvben/vedetta/internal/detect"
	"github.com/rvben/vedetta/internal/reid"
	"github.com/rvben/vedetta/internal/storage"
)

// embeddingBytes is the stored size of a vector made by the face model.
const embeddingBytes = 4 * detect.FaceEmbeddingDim

// ErrNotFound means that the face or the person does not exist.
var ErrNotFound = errors.New("face or person not found")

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

// Merge gives the faces of one person to another, deletes the first person and
// computes the centroid of the other from all faces. Without a face that fits
// the model, the target keeps a centroid that does, or takes that of the source.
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
