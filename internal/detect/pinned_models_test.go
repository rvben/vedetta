package detect

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/rvben/vedetta/internal/artifact"
)

// The other tests run the models that are on disk, and Vedetta downloads the
// pinned ones. This ties the two together: a result with another file says
// nothing about the pinned model.
func TestLocalModelsAreThePinnedOnes(t *testing.T) {
	for name, spec := range pinnedModels {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join("models", name)
			if _, err := os.Stat(path); err != nil {
				t.Skipf("%s not found, skipping", path)
			}
			if err := artifact.VerifyFile(path, spec); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// pinTestModel pins a model that a local server offers, moves the test to an
// empty working directory and model cache, and returns the model's name,
// content and download count.
func pinTestModel(t *testing.T) (name string, content []byte, downloads *int) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	t.Chdir(t.TempDir())

	name, content, downloads = "test-model.onnx", []byte("the pinned model"), new(int)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		*downloads++
		_, _ = w.Write(content)
	}))
	t.Cleanup(server.Close)
	sum := sha256.Sum256(content)
	pinnedModels[name] = artifact.Spec{
		Name: name, URL: server.URL + "/" + name, SHA256: hex.EncodeToString(sum[:]), MaxBytes: maxModelBytes,
	}
	t.Cleanup(func() { delete(pinnedModels, name) })
	return name, content, downloads
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadPinnedModel_DownloadsOnce(t *testing.T) {
	name, content, downloads := pinTestModel(t)
	for range 2 {
		data, path, err := loadPinnedModel("", name)
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join(modelCacheDir(), name); string(data) != string(content) || path != want {
			t.Fatalf("loaded %q from %s, want %q from %s", data, path, content, want)
		}
	}
	if *downloads != 1 {
		t.Fatalf("downloaded %d times, want 1", *downloads)
	}
}

func TestLoadPinnedModel_ReplacesADamagedCachedCopy(t *testing.T) {
	name, content, downloads := pinTestModel(t)
	cached := filepath.Join(modelCacheDir(), name)
	writeTestFile(t, cached, "the pinned mod")

	data, _, err := loadPinnedModel("", name)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(content) || *downloads != 1 {
		t.Fatalf("loaded %q after %d downloads, want %q after 1", data, *downloads, content)
	}
	if onDisk, err := os.ReadFile(cached); err != nil || string(onDisk) != string(content) {
		t.Fatalf("cache holds %q (%v), want %q", onDisk, err, content)
	}
}

// A file someone puts in place is used as it is, whatever its checksum.
func TestLoadPinnedModel_PrefersFilesPutInPlace(t *testing.T) {
	name, _, downloads := pinTestModel(t)
	configured := filepath.Join(t.TempDir(), "mine.onnx")

	writeTestFile(t, name, "from the working directory")
	if data, path, err := loadPinnedModel("", name); err != nil || string(data) != "from the working directory" || path != name {
		t.Fatalf("loaded %q from %s (%v), want the file in the working directory", data, path, err)
	}
	writeTestFile(t, configured, "configured")
	if data, path, err := loadPinnedModel(configured, name); err != nil || string(data) != "configured" || path != configured {
		t.Fatalf("loaded %q from %s (%v), want the configured file", data, path, err)
	}
	if *downloads != 0 {
		t.Fatalf("downloaded %d times, want 0", *downloads)
	}
}

func TestLoadPinnedModel_FallsBackWhenTheConfiguredFileIsMissing(t *testing.T) {
	name, content, _ := pinTestModel(t)
	data, path, err := loadPinnedModel(filepath.Join(t.TempDir(), "absent.onnx"), name)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(modelCacheDir(), name); string(data) != string(content) || path != want {
		t.Fatalf("loaded %q from %s, want %q from %s", data, path, content, want)
	}
}

func TestLoadPinnedModel_RefusesAnUnknownName(t *testing.T) {
	// The file exists, so only the name can be what is refused.
	t.Chdir(t.TempDir())
	writeTestFile(t, "other.onnx", "another model")
	if data, _, err := loadPinnedModel("", "other.onnx"); err == nil {
		t.Fatalf("loaded %q for a model that is not pinned", data)
	}
}
