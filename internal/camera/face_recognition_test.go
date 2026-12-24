package camera

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/rvben/vedetta/internal/detect"
)

// unusableFaceRecognizer fails to load from local files, so a test that turns
// it on never reaches the network.
func unusableFaceRecognizer(t *testing.T) *detect.FaceRecognizer {
	t.Helper()
	path := filepath.Join(t.TempDir(), "not-a-model.onnx")
	if err := os.WriteFile(path, []byte("not a model"), 0o600); err != nil {
		t.Fatal(err)
	}
	fr := detect.NewFaceRecognizer(detect.FaceRecognizerConfig{DetectorModelPath: path, EmbedderModelPath: path})
	t.Cleanup(fr.Close)
	return fr
}

func TestFaceRecognitionFollowsTheZonesOfAllCameras(t *testing.T) {
	front, back := NewTestCamera("front"), NewTestCamera("back")
	m := &Manager{faceRecognizer: unusableFaceRecognizer(t)}
	m.RegisterForTest(front)
	m.RegisterForTest(back)

	check := func(step string, wantOn bool) {
		t.Helper()
		m.UpdateFaceRecognition()
		if on := !errors.Is(m.faceRecognizer.Availability(), detect.ErrFaceRecognitionOff); on != wantOn {
			t.Fatalf("%s: face recognition on = %v, want %v", step, on, wantOn)
		}
	}

	check("no zones", false)
	front.SetZones([]Zone{{Name: "drive", Enabled: true}})
	check("zone without face recognition", false)
	front.SetZones([]Zone{{Name: "drive", FaceRecognition: true}})
	check("disabled zone", false)
	back.SetZones([]Zone{{Name: "gate", Enabled: true, FaceRecognition: true}})
	check("one camera uses it", true)
	front.SetZones(nil)
	check("other camera still uses it", true)
	back.SetZones(nil)
	check("last zone removed", false)

	(&Manager{}).UpdateFaceRecognition() // a manager without a recognizer
}
