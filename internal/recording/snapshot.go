package recording

import (
	"crypto/rand"
	"fmt"
	"image"
	"log/slog"
	"path/filepath"

	"github.com/rvben/vedetta/internal/camera"
	"github.com/rvben/vedetta/internal/snapshot"
)

// SaveFaceCrop stores an aligned face. Recognition can still use the
// embedding when the optional image cannot be saved.
func (r *Recorder) SaveFaceCrop(img *image.RGBA) string {
	return r.saveCrop(img, "faces", "face")
}

// SaveObjectCrop saves the part of the detection box inside the frame.
func (r *Recorder) SaveObjectCrop(frame *image.RGBA, box [4]int, id int64) string {
	rect := image.Rectangle{Min: image.Pt(box[0], box[1]), Max: image.Pt(box[2], box[3])}
	crop := frame.SubImage(rect).(*image.RGBA)
	return r.saveCrop(crop, "objects", fmt.Sprintf("object_%d", id))
}

func (r *Recorder) saveCrop(img *image.RGBA, dir, prefix string) string {
	if r.snapshotPath == "" || img.Bounds().Empty() {
		return ""
	}
	path := filepath.Join(r.snapshotPath, dir, prefix+"_"+rand.Text()+".jpg")
	root, name, err := r.eventMediaPath(path)
	if err == nil {
		if root != nil {
			defer root.Close()
		}
		err = snapshot.SaveSnapshotAt(root, img, name, 90)
	}
	if err != nil {
		slog.Warn("save identification crop", "path", path, "error", err)
		return ""
	}
	return path
}

// SaveEventSnapshot writes img to primaryPath via the recorder's snapshot
// saver (using the local reserve on ENOSPC or drive loss), persists the resolved path
// on the event row, and sets snapshot_available to true.
//
// The caller MUST have already inserted the event row via db.SaveEvent before
// calling SaveEventSnapshot.
//
// If the file write fails the error is returned immediately and the DB row is
// not updated. If the write succeeds but a DB update fails, the resolved path
// is returned alongside the error so the caller can decide whether to clean up
// the on-disk file.
//
// SaveEventSnapshot acquires segmentOpMu so that a concurrent retention or
// emergency-delete pass cannot remove the snapshot directory between the write
// and the DB update.
func (r *Recorder) SaveEventSnapshot(event camera.Event, img *image.RGBA, primaryPath string) (string, error) {
	r.segmentOpMu.Lock()
	defer r.segmentOpMu.Unlock()

	if r.snapshotSaver == nil {
		return "", fmt.Errorf("recorder: snapshot saver not configured")
	}

	resolved, err := r.saveSnapshot(img, primaryPath)
	if err != nil {
		return "", fmt.Errorf("save snapshot: %w", err)
	}

	if err := r.db.UpdateEventSnapshotPath(event.ID, resolved); err != nil {
		return resolved, fmt.Errorf("persist snapshot path: %w", err)
	}
	if err := r.db.UpdateEventSnapshotAvailability(event.ID, true); err != nil {
		return resolved, fmt.Errorf("persist snapshot availability: %w", err)
	}
	return resolved, nil
}

func (r *Recorder) saveSnapshot(img *image.RGBA, path string) (string, error) {
	if r.segments == nil {
		return r.snapshotSaver.Save(img, path)
	}
	if _, local := recordingRelative(r.segments.baseDir, path); !local {
		return r.snapshotSaver.Save(img, path)
	}
	root, err := r.segments.openVolume()
	if err != nil {
		if _, local := recordingRelative(r.segments.baseDir, r.snapshotFallbackPath); local || r.snapshotFallbackPath == "" {
			return "", fmt.Errorf("%w: %w", errVolumeUnavailable, err)
		}
		return r.snapshotSaver.SaveFallback(img, path)
	}
	defer root.Close()
	return r.snapshotSaver.SaveAt(root, img, path)
}
