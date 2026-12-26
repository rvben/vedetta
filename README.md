# Vedetta

Vedetta is a local-first network video recorder for people who want a capable
Frigate-class system without operating a collection of services. It combines
camera ingest, recording, review, live video, object detection, and home
automation in one Go application.

Vedetta is under active development. Read [Compatibility](docs/COMPATIBILITY.md)
before choosing cameras or hardware for a production installation.

## Why Vedetta

- **Recording and review:** incident-sized Activity review with explicit
  collecting/finalized state, one notification per incident, inspectable raw
  evidence, explainable grouping, reversible operator evidence corrections,
  continuous fragmented-MP4 recording, event clips with pre/post capture,
  snapshots, calendar and timeline navigation, ranged export, retention
  policies, disk-pressure protection, and optional tiered recompression.
- **Live video:** WebRTC, Media Source Extensions (MSE), HLS, MJPEG, snapshots,
  and an optional RTSP republish server for downstream consumers.
- **Camera support:** separate low-resolution detection and high-resolution
  recording streams, ONVIF discovery and PTZ, immediate image-rich doorbell
  alerts, manual doorbell entry from the camera grid, a dedicated answer view,
  ONVIF Profile T talkback, and on-demand handling for sleeping battery cameras.
- **Notifications:** [web push and Pushover](docs/notifications.md), with event
  photos, immediate doorbell alerts, and finalized detection incidents.
- **Local intelligence:** motion-gated RTMDet, YOLOv8, D-FINE or RF-DETR detection,
  greedy IoU object tracking, zones and presence, face recognition, and object re-identification.
- **Operations:** guided setup, an installable web app, Prometheus metrics,
  optional OpenTelemetry traces and logs, health probes, and recording-gap and
  storage safeguards.
- **Security:** browser sessions with CSRF protection, scoped API tokens,
  trusted-proxy authentication, configurable CORS, and optional TLS.

## Current boundaries

Vedetta is deliberately honest about what it does not support yet:

- H.264 is the supported video codec; HEVC/H.265 ingest is not implemented.
- Object detection runs on CPU by default. On macOS, `detect.backend: coreml`
  moves it to the GPU through Core ML; there is no GPU detector on Linux yet.
  `codecs.hwaccel` accelerates H.264 **decoding**, not object detection.
- There is no birdseye compositor, PTZ autotracking, license-plate recognition,
  audio-event detection, semantic search, or camera-scoped role model yet.
- Camera behavior varies by firmware. ONVIF or RTSP support on a product page is
  not a substitute for a tested compatibility report.

The [roadmap](docs/ROADMAP.md) explains which gaps matter next and why.

## Quick start

### Docker

```sh
docker run -d \
  --name vedetta \
  --network host \
  -v vedetta-config:/config \
  -v vedetta-data:/data \
  ghcr.io/rvben/vedetta:latest
```

Host networking gives Vedetta direct access to RTSP cameras and ONVIF multicast
discovery. A `docker-compose.yml` is also included. On first run, open
`http://<host>:5050` and complete the setup wizard.

### Native build

```sh
make build
./build/vedetta -config config.yml
```

Tapo and other mono G.711 cameras record audio as 48 kHz AAC-LC. Native
installations need `libfdk-aac`: `brew install fdk-aac` on macOS, or
`sudo apt install libfdk-aac2` on Ubuntu. Debian requires the `non-free`
repository component. Cameras that send AAC are recorded without this library,
but hearing them in the WebRTC live view needs both it and `libopus`:
`brew install opus` on macOS, or `sudo apt install libopus0` on Debian and
Ubuntu. Both container variants include the two libraries. If audio encoding fails, video continues;
`/api/health` reports the camera under `checks.recording_audio_errors` and
`/metrics` exposes `vedetta_recording_audio_errors`. Existing recordings that
omitted audio cannot be repaired retroactively.

Go 1.26 or newer is required to build the current tree. Release artifacts are
available on the [GitHub Releases page](https://github.com/rvben/vedetta/releases).

On first use, Vedetta downloads pinned models for object detection and
re-identification and, when enabled, the OpenH264 runtime. The face models are
downloaded only once an enabled zone uses `face_recognition`. Their licenses
differ from Vedetta's; see [License](#license). Downloaded artifacts are
size-limited and checksum verified. Offline installations can provide the model
and codec library ahead of time; see [Camera setup](docs/CAMERAS.md) and
[Hardware decoding](docs/HARDWARE_DECODE.md).

## Minimal configuration

Vedetta reads one YAML file. The example below uses the documentation-only
`192.0.2.0/24` address range:

```yaml
cameras:
  - name: front_door
    url: rtsp://viewer:change-me@192.0.2.10:554/stream2
    record_url: rtsp://viewer:change-me@192.0.2.10:554/stream1
    detect:
      enabled: true
      width: 640
      height: 360
      fps: 5
    record:
      width: 1920
      height: 1080
      fps: 15
    zones:
      - name: approach
        points:
          - [0.10, 0.50]
          - [0.90, 0.50]
          - [0.90, 1.00]
          - [0.10, 1.00]
        labels: [person]

recording:
  path: ./recordings
  continuous: true
  retain_days: 7
  event_retain_days: 30
  min_disk_free: 2GB

storage:
  db_path: ./vedetta.db

api:
  host: 0.0.0.0
  port: 5050
  exposure: lan
```

See [`config.example.yml`](config.example.yml) for every setting. Use
`vedetta discover -probe-rtsp` to discover ONVIF cameras and probe likely RTSP
streams, then `vedetta streams` to inspect configured stream roles.

### Recording drive recovery

Mount the intended drive before the first start. Vedetta pairs the recording
directory with its SQLite index using a hidden `.vedetta-volume-*` file.
Include that file when backing up or moving the directory. An upgrade from
an older index needs at least one matching recording to pair automatically.
A finalized recording must match its indexed size. An interrupted recording
with a zero-byte index entry must have a complete video fragment.
If there are no indexed recordings, Vedetta checks for a playable event clip
or an indexed snapshot with a readable JPEG header under `recording.path`.
If only recognition crops remain there, it checks the JPEG header of an
indexed face or object image.
If all indexed files have expired, verify the mount and follow the manual
pairing steps below.

If the marker is missing, segment recording waits and retries. The health
check reports a pause and segment cleanup preserves the index. Remount the
original drive or restore the complete directory, including its marker.

A drive that neither answers nor fails does not hold up Vedetta, not even
at startup. After five seconds it logs `media drive does not answer, going on
without it`. Live view, detection, notifications and the API keep working,
and media on that drive cannot be opened. Event pictures go to the local
reserve. Clips are saved, and cameras that were not recording begin, once the
drive answers.

If the first start cannot open the directory, for example because of its
permissions, Vedetta pairs with it as soon as it can. This holds only for
an index without media in that directory.

On startup with continuous recording enabled, Vedetta scans the marked
drive for interrupted recordings. If the recorder registered the file,
Vedetta keeps its original capture time and counts the entire file toward
the storage cap. Only complete video fragments add time to the timeline.

For files missing from the index, Vedetta estimates the end time from
the file's modification time. It measures duration from complete video
fragments or, for ordinary MP4 files, the movie header. An unindexed
recording with no complete fragment stays on disk outside the storage cap.

Clips and snapshots under `recording.path` appear unavailable until the drive
returns. Vedetta keeps their links, pauses media cleanup on that drive and
saves new snapshots to the local reserve when possible. Event metadata still
expires according to `events.retain_days`.

If `events.snapshot_path` is outside `recording.path`, Vedetta pairs that
directory separately with its own `.vedetta-volume-*` file. Mount the right
drive before first use and include this marker in backups too. On upgrade,
Vedetta checks for an indexed snapshot with a readable JPEG header in that
directory. If only recognition crops are indexed there, a readable indexed
crop can establish the match. A reserve image cannot establish the match.

While the snapshot drive is missing, clips on the recording drive still
play. The storage page reports an error, and a deletion that includes
offline snapshots stops before removing recordings. New event snapshots
can use the local reserve at `~/.vedetta/snapshots-fallback`. Keep that
directory separate from both media trees. Restoring the original drive
restores access without a restart. Changing the snapshot path directs new
images there. Older images still need their original directory and marker.

Face and object recognition can continue without saving new crops while
the recording drive is unavailable. Existing thumbnails on that drive
become available again when it returns. Snapshot cleanup keeps the selected
thumbnail and reference images for a tracked object while they are linked.
Face images and event snapshots still follow the media retention window.
Deleting a known object removes it from the index. If its crop is offline,
the file can remain on the original drive until snapshot retention removes it.

For a permanent disk replacement, stop Vedetta and back up the index and
any recoverable footage first. Verify the new mount and restore the footage
before pairing. If the original marker is lost, create an empty file in
the affected directory with the exact `.vedetta-volume-*` filename from
the error log for that directory, then restart Vedetta. This authorizes
cleanup of index entries for missing files. Never do this during a temporary
outage.

### Detection and decode

```yaml
detect:
  model: rtmdet-tiny    # rtmdet-tiny | yolov8n, downloaded when needed
  model_path: ""        # a model file of your own, instead of model
  score_threshold: 0.5
  motion:
    pixel_threshold: 25
    min_area: 200
    background_alpha: 0.05
    min_region_score: 0.02

codecs:
  hwaccel: auto          # auto | software | videotoolbox | vaapi | nvdec
  openh264:
    auto_install: true
```

The default build uses the pure-Go ONNX Runtime binding. `make build-capi`
builds the C API variant. Both currently run inference on CPU. VideoToolbox is
available on macOS; VA-API and NVDEC require the opt-in Linux hardware build.

#### Other detection models

`model: yolov8n` replaces RTMDet-tiny, the default, with YOLOv8n, which Vedetta
downloads as well. It takes about half the time per frame with the Go engine, so
it suits a computer that cannot keep up with RTMDet-tiny. YOLOv8n comes with the
terms of the AGPL, while RTMDet-tiny may be used for any purpose; see
[License](#license). On the pictures of the COCO benchmark RTMDet-tiny finds
slightly more people, vehicles and animals, with as few mistakes
([figures](docs/MODELS.md#accuracy-of-object-detection)). On test frames from two
cameras it found about as many people and vehicles, and mistook far fewer
objects for people. `score_threshold` means about the same for both models.

You can also prepare a model yourself and set `model_path` to it. On the same
frames, D-FINE nano found more vehicles than YOLOv8n and about as many people,
and RF-DETR nano mistook fewer objects for people. Their scores are not
comparable with those of the other two, so each needs its own `score_threshold`.

| Model | `score_threshold` to start at | Time per frame, compared with YOLOv8n |
|---|---|---|
| RTMDet-tiny | 0.5 | about 1.5 times through Core ML, twice with the Go engine |
| D-FINE nano | 0.65 | about 1.5 times through Core ML, 3 to 4 times with the Go engine on macOS, twice with the Go engine on Linux |
| RF-DETR nano | 0.7 | about 3 times through Core ML, 3 to 4 times with ONNX Runtime, 7 times with the Go engine on macOS, 4 to 5 times with the Go engine on Linux |

On four cores of a recent AMD laptop processor, the Go engine on Linux takes
about 0.09 seconds per frame with YOLOv8n, 0.18 with RTMDet-tiny or D-FINE nano
and 0.42 with RF-DETR nano. Older and smaller processors take longer, most of
all those without AVX2, so try YOLOv8n there first.

To prepare one, download `onnx/model.onnx` from the published export of
[D-FINE nano](https://huggingface.co/onnx-community/dfine-nano-coco-ONNX/tree/89df95b0e8575ff9879f13351bafe69bbe8e6823)
or
[RF-DETR nano](https://huggingface.co/onnx-community/rfdetr_nano-ONNX/tree/eae21cee0687a91bcf9fa071605c48d7705d2d91)
and prepare it:

```sh
make dfine-model DFINE_SOURCE=/path/to/model.onnx
# or: make rfdetr-model RFDETR_SOURCE=/path/to/model.onnx

# Only for backend: coreml, on macOS
make coreml-model COREML_ONNX_MODEL=internal/detect/models/dfine-nano.onnx
unzip internal/detect/models/dfine-nano-coreml.zip -d /path/to/models
```

Point `model_path` at `internal/detect/models/dfine-nano.onnx`, or at the
unpacked `dfine-nano.mlpackage` for Core ML. RF-DETR nano uses the same names
with `rfdetr-nano`.

### MQTT and Home Assistant

```yaml
mqtt:
  enabled: true
  host: 192.0.2.20
  port: 1883
  topic: vedetta
```

Vedetta publishes detections and Home Assistant MQTT discovery records. Keep
the broker on a trusted network and configure its authentication separately.

### Authentication

```yaml
auth:
  users:
    - username: admin
      password_hash: "<bcrypt hash>"
```

Generate a password hash with:

```sh
vedetta auth hash-password 'a-long-unique-password'
```

Automation clients should use scoped API tokens. A `metrics:read` token can
scrape `/metrics` without access to recordings, snapshots, or identities.

## Operations

- `/api/health` separates offline, stopped and sleeping cameras. For
  continuous cameras, `checks.recording_video` reports the last video time
  written to disk and flags 30 seconds without progress. A new session gets
  startup time. A stalled recording does not fail the readiness probe.
- A recording open timeout identifies whether Vedetta was opening the
  segment directory or creating the file. If the operation returns later,
  `timed-out recording open finished` logs the time spent opening the
  segment and the total time including cleanup. Check recording progress
  separately to confirm that video is reaching disk again.
- In `/api/health`, `checks.storage.used_bytes` counts indexed segments and
  `clip_bytes` counts event clips. Each is null when its measurement is
  unavailable. The dashboard and Settings show the combined total only
  when both readings are available. If Vedetta cannot verify the recording
  drive or measure its free space, `disk_available` is `n/a`, `disk_low` is
  null on both health and readiness, and the retention forecast is unavailable.
- Recordings marks gaps of at least three seconds between known intervals
  for continuous cameras. Expand the gap list to play from the next frame.
  A gap indicates missing coverage, including intentional stops. Its cause
  cannot be inferred from the index.
- Vedetta keeps up to 128 MiB of playback indexes in `vedetta/playback`
  under the service user's cache directory. These files contain fragment
  metadata and decoder parameters. Vedetta checks the open recording before
  reusing an index and rebuilds missing or damaged entries on demand.
- `/api/health/live` reports process liveness.
- `/api/health/ready` reports whether the service is ready for traffic.
- `vedetta healthcheck` probes liveness on the port the config declares and
  exits non-zero when the server does not answer. The container images use it
  as their `HEALTHCHECK`, so no HTTP client is needed in the runtime image.
- `vedetta --version` prints the build identity to quote in a bug report.
- `/metrics` exposes authenticated Prometheus metrics.
  `vedetta_recording_video_state` reports the current state of each active
  continuous camera. To detect stalled recording even when a camera is
  online, alert on
  `vedetta_recording_video_state{state=~"missing|stale|clock_error"} == 1`.
  `vedetta_recording_written_timestamp_seconds` reports the end of the last
  flushed video in Unix seconds and is absent until the first flush.
  `vedetta_doorbell_presses_total` counts presses since startup.
  `vedetta_doorbell_unanswered` counts saved rings that still await an
  answer, including rings from before a restart. Cameras with no unanswered
  rings have no sample. If `vedetta_database_metrics_available` is 0, the
  scrape could not read the counts and omits `vedetta_events`,
  `vedetta_segments` and `vedetta_doorbell_unanswered`.
  `vedetta_storage_metrics_available` indicates whether the recorder measured
  segment bytes. The scrape omits `vedetta_disk_available_bytes` and
  `vedetta_disk_low` when the recording drive could not be measured.
- `/api/debug/pprof/{heap,allocs,goroutine,threadcreate,profile,trace}` serves
  runtime profiles for `go tool pprof`, except `trace`, which is an execution
  trace for `go tool trace`. `profile` and `trace` record for `?seconds=`
  (1 to 120); the others given `?seconds=` report the change over that
  interval. A token needs the `admin` scope:
  `curl -H "Authorization: Bearer $TOKEN" -o cpu.pprof "http://HOST:5050/api/debug/pprof/profile?seconds=30"`.
- Optional OTLP export covers HTTP/event traces and structured logs.
- The OpenAPI contract lives at [`internal/api/openapi.yaml`](internal/api/openapi.yaml).

Treat camera URLs, snapshots, recordings, face data, and telemetry labels as
sensitive. The [security policy](SECURITY.md) describes private reporting and
deployment expectations.

## Development

```sh
make build          # build the default binary
make build-capi     # build with the C ONNX Runtime binding
make test           # JavaScript unit tests and Go tests
make test-browser   # Five browser/device projects and real Go API acceptance
make bench          # detector and RTSP republishing benchmarks
make lint           # golangci-lint
make vet            # go vet
make vulncheck      # govulncheck, reachable vulnerabilities only
make check          # lint, vet, and both test suites, offline
```

Browser setup, coverage, and physical-device acceptance are documented in
[Browser acceptance](docs/testing/browser-acceptance.md).

`make check` is the pre-push gate and runs offline. `make vulncheck` is
separate because it downloads the Go vulnerability database and its result
changes when an advisory is published rather than when the code changes. CI
runs it as its own job. Run it before proposing a dependency bump.

Weekly `upd` proposals run `make check-deps`. When the npm libraries
embedded in the Go binary change, `make sync-upd-web` verifies their pinned
archives and updates the bot branch. CI checks the bytes with
`make check-vendor` and runs the browser tests before merge. For a manual
update run `make vendor-web` locally.

For a private live check, set `VEDETTA_URL` to an HTTPS origin or loopback
tunnel and supply the username and password on separate lines on stdin to
`make check-live`. It requires two live cameras, checks that pictures advance
and enforces a one-second median for both opening and switching.
`make check-screens` takes absolute paths in `REVIEW_RENDERER` (a local
Node script) and `REVIEW_BASELINE` (approved PNGs). It flags a changed
image set or over 0.5% changed pixels per viewport. Keep captures private.

Start with [Contributing](CONTRIBUTING.md), then read the
[architecture](docs/ARCHITECTURE.md) and [architecture decisions](docs/adr/README.md).
Camera reports have their own structured issue template.

## Project documents

- [Compatibility](docs/COMPATIBILITY.md)
- [Camera setup](docs/CAMERAS.md)
- [Models and their licenses](docs/MODELS.md)
- [Architecture](docs/ARCHITECTURE.md)
- [Benchmarking](docs/BENCHMARKING.md)
- [Roadmap](docs/ROADMAP.md)
- [Support](SUPPORT.md)
- [Security](SECURITY.md)
- [Code of Conduct](CODE_OF_CONDUCT.md)

## License

Vedetta is licensed under the [Apache License 2.0](LICENSE). The binaries and
images also contain third-party code; `vedetta licenses` prints every license
text.

The models and the OpenH264 library are not part of Vedetta. It downloads them
to your machine, and each has its own license. The licenses of all models except
YOLOv8n let everyone use, change and redistribute them, also commercially, and
Vedetta downloads YOLOv8n only when `detect.model` asks for it.
[Models](docs/MODELS.md) records where each one comes from and what it was
trained on.

| Download | When | License |
|----------|------|---------|
| RTMDet-tiny | Object detection, unless `detect.model` or `detect.model_path` names another model | [Apache-2.0](https://github.com/open-mmlab/mmdetection/blob/v3.3.0/LICENSE), from OpenMMLab |
| YOLOv8n | Object detection with `detect.model: yolov8n` | [AGPL-3.0](https://github.com/ultralytics/ultralytics/blob/main/LICENSE), from Ultralytics |
| OSNet x0.25 | Object re-identification | [MIT](https://github.com/KaiyangZhou/deep-person-reid/blob/master/LICENSE), from Torchreid |
| YuNet | An enabled zone uses `face_recognition` (off by default) | [MIT](https://huggingface.co/opencv/face_detection_yunet/blob/main/LICENSE), from the OpenCV Zoo |
| face-reidentification-retail-0095 | An enabled zone uses `face_recognition` (off by default) | [Apache-2.0](https://github.com/openvinotoolkit/open_model_zoo/blob/master/LICENSE), from Intel |
| OpenH264 | Software decoding, with `codecs.openh264.auto_install` | [Cisco's binary license](https://www.openh264.org/BINARY_LICENSE.txt) |

The container images add Debian packages, whose licenses are in
`/usr/share/doc`. The `hwaccel` image also contains an LGPL-2.1 build of FFmpeg
with only the H.264 hardware decoders; its license and complete source are in
`/usr/share/doc/vedetta-ffmpeg`.

### Local crying recognition

Optional YAMNet recognition runs locally on the existing mono PCMA/PCMU camera
audio stream, independently of video motion. Enable it per camera in observation
mode first: candidate cry events are saved for review, with phone alerts off.
The camera page shows recognition availability, recent episodes, and a one-tap
live-audio control. Alerts can be explicitly enabled after nursery validation;
a 30-minute snooze applies to every delivery provider and survives restarts.

A camera that drops off the network looks exactly like a quiet room, so a
camera with alerts on reports its own silence. Once recognition has not worked
for five minutes, the destinations that receive its crying alerts get one
"Crying alerts are not working" notice with the reason, and one more when
recognition has worked again for a minute. A snooze postpones the notice, and a
camera stopped by its operator sends none. The same state is available to
monitoring for every camera that runs recognition:
`vedetta_cry_recognition_available{camera}` on `/metrics`, and over MQTT the raw
state on `<topic>/camera/<name>/cry_recognition`, announced to Home Assistant as
a "Crying recognition" problem sensor.

The runtime needs no Python, TensorFlow, or additional RTSP connection. Model
assets remain external, operator-pinned, and checksum-verified. Provisioning,
reference parity checks, calibration, and notification setup are documented in
[the audio benchmark guide](tools/audiobench/README.md). The shipped score
threshold is an experimental starting value; overnight reliability and real
iPhone/Android delivery must be validated in the installed nursery.
