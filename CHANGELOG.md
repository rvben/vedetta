# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/).

## [Unreleased]

## [0.10.3](https://github.com/rvben/vedetta/compare/v0.10.2...v0.10.3) - 2026-12-26

### Fixed

- **stream**: keep running when a viewer leaves while live view restarts ([14a22a2](https://github.com/rvben/vedetta/commit/14a22a2edb27d5e96fae5b26964d33b452a7b1be))
- **setup**: offer only camera streams with H.264 video ([647e9b5](https://github.com/rvben/vedetta/commit/647e9b539674dd50605d03960c6b834a3205de71))
- **stream**: start live view for a viewer who came before the camera ([83745fe](https://github.com/rvben/vedetta/commit/83745fe71848f4b5f611d96d1333aa80c3a84ebb))
- **config**: accept allowed origins the way people write them ([de84208](https://github.com/rvben/vedetta/commit/de84208d55cffaa34618bf0958509db294ebf5c0))
- **config**: give each omitted stream setting its own default ([204554c](https://github.com/rvben/vedetta/commit/204554cb79a5d5b13ad2f66b14d1d571301be1c0))
- **faces**: keep the names of other people on events ([a7a956f](https://github.com/rvben/vedetta/commit/a7a956f643aa114ca87e834f9b4bbd36464b9073))
- **events**: announce an event while its picture cannot be saved ([f36bf1d](https://github.com/rvben/vedetta/commit/f36bf1dfc0ef0a3c5f2cc0a8fe44e6734119f112))
- **recording**: keep working while a drive does not answer ([cf8b2e9](https://github.com/rvben/vedetta/commit/cf8b2e94fe00eed9e63436a618369c5a8898c0ba))
- **recording**: pair a new recording drive after a failed first start ([11958c7](https://github.com/rvben/vedetta/commit/11958c705d58bfa12490af8c8b12f0ebfc472cbd))
- **mqtt**: publish presence where Home Assistant listens ([6018f44](https://github.com/rvben/vedetta/commit/6018f4426d0e7dc9a1e916620f62c3cb2b3b6ac3))
- **zones**: seed a zone from the configuration once ([12fb0cf](https://github.com/rvben/vedetta/commit/12fb0cf465553df93cd1eb0f4c901ff9e150e3b0))
- **ui**: offer known people when identifying someone ([a8cfb71](https://github.com/rvben/vedetta/commit/a8cfb712311776295ca80a17ed0a81895f9775da))
- **faces**: move events along when people are merged ([65e64bb](https://github.com/rvben/vedetta/commit/65e64bb05bd902c27a50897e5e100aebd6202000))
- **api**: keep recordings and pictures out of shared caches ([5910ce2](https://github.com/rvben/vedetta/commit/5910ce22544cc8fce909340b85269da4d7f31e06))
- **onvif**: limit answers and pace polls ([dccfa0f](https://github.com/rvben/vedetta/commit/dccfa0f0247749628eb80ebb16a12e6685c79131))
- **storage**: keep other accounts out of the database ([cffbf13](https://github.com/rvben/vedetta/commit/cffbf13f6b5180267e75fd0511637d8446dddf70))
- **notify**: alert when any label of an incident is switched on ([6e42efe](https://github.com/rvben/vedetta/commit/6e42efe2754c5664db317dd439b0fdc0ce68533c))
- **rtsp**: deliver only the audio track as audio ([5d400f7](https://github.com/rvben/vedetta/commit/5d400f72eb8b7912fb53f1d777d5e89396b80243))
- keep secret addresses out of the log ([9b166d6](https://github.com/rvben/vedetta/commit/9b166d63bf26c4845c9e3ef13ccbd6201eb7e8db))
- **setup**: make live detections and MJPEG work before the first restart ([84450b1](https://github.com/rvben/vedetta/commit/84450b19df7b1e2e4976eb58508720dcc4c911e8))
- **config**: keep shared YAML settings when their camera changes ([71fa6f8](https://github.com/rvben/vedetta/commit/71fa6f876fe0f8e018c249e022a45b889f614402))
- **settings**: keep every setting of an added camera ([6936d23](https://github.com/rvben/vedetta/commit/6936d2306025ca6397e13e552e8e7c88e296a99b))
- **setup**: record the main stream and detect on the sub stream ([ea43995](https://github.com/rvben/vedetta/commit/ea43995d59eafabe33175691c1a937faef8c9494))
- **setup**: store data in the same folder before and after the first restart ([bc94677](https://github.com/rvben/vedetta/commit/bc9467777a103f216065b6663fa7c1d0279ed45d))
- **storage**: let cleanup pass entries from a former recording path ([3ef3f6e](https://github.com/rvben/vedetta/commit/3ef3f6e62dcb15c7c37e4c886812500dce771153))
- **storage**: refuse a deletion before removing anything ([3c990e9](https://github.com/rvben/vedetta/commit/3c990e9f4cb25a3816beb800b3c5f470321e33d9))
- **recording**: never overwrite an existing segment ([6f1a7ef](https://github.com/rvben/vedetta/commit/6f1a7ef795d913cc0ffb8a73abe28d480cce9b12))
- **ui**: show names of discovered MQTT brokers as text ([45a878a](https://github.com/rvben/vedetta/commit/45a878a691046beecb921e66bc46907de36bce9f))
- **mqtt**: close the scan results once ([d04611b](https://github.com/rvben/vedetta/commit/d04611b85f98368cd863667073cb40ddc9c29dfe))
- **auth**: check the origin of changes behind a sign-in proxy ([bb0a685](https://github.com/rvben/vedetta/commit/bb0a68560f4cb84bb0399d0c23915a6e72f127c4))
- **auth**: take the client address from the trusted end of X-Forwarded-For ([bf9a7fa](https://github.com/rvben/vedetta/commit/bf9a7fa89c4bac499fad998e0f7c8a765d585f3b))
- **camera**: keep a stopped camera disconnected ([ea7e1f8](https://github.com/rvben/vedetta/commit/ea7e1f8df756fa87bf5c8ba6fc8ecb12a678d0ef))
- **settings**: check which camera an edit is meant for ([dad5fb9](https://github.com/rvben/vedetta/commit/dad5fb97d6cb79f29ad749c2d61ee4a06b0ffeeb))

### Performance

- **detect**: label motion regions with one row of pixel storage ([77e3beb](https://github.com/rvben/vedetta/commit/77e3beb4c918e33b123933baa3bddceaaa01856e))

## [0.10.2](https://github.com/rvben/vedetta/compare/v0.10.1...v0.10.2) - 2026-12-25

### Fixed

- **recording**: keep a segment readable after a write that fails part of the way ([b85b9fe](https://github.com/rvben/vedetta/commit/b85b9fe71079b1e4c2e51d9985c8c6977f3f11b0))
- **recording**: keep the written part of a segment when a packet crashes the recorder ([f8b8ecb](https://github.com/rvben/vedetta/commit/f8b8ecb0805e13950f299f6652a7fb8a72f97db0))
- **recording**: keep recording while the disk opens no new files ([993c47a](https://github.com/rvben/vedetta/commit/993c47af290219d7c2ecabe01202cb1cf28cc4ea))

## [0.10.1](https://github.com/rvben/vedetta/compare/v0.10.0...v0.10.1) - 2026-12-25

### Fixed

- **cameras**: ask for the password again when a stream gets a new address ([9fd73c2](https://github.com/rvben/vedetta/commit/9fd73c25d8299644e01befd6a4b0f56e8a5ffe16))

## [0.10.0](https://github.com/rvben/vedetta/compare/v0.9.5...v0.10.0) - 2026-12-25

### Changed

- **detect**: RTMDet-tiny (Apache-2.0) is the default object detection model instead of YOLOv8n (AGPL-3.0). An installation whose configuration names no model downloads it at the first start. It takes about twice as long per frame with the Go engine and 1.5 times through Core ML. Set `detect.model: yolov8n` to keep YOLOv8n, for instance on a slow computer or without an internet connection ([2d2d057](https://github.com/rvben/vedetta/commit/2d2d057d2236e1dc12a8af4e991e858682049f65), [f78867a](https://github.com/rvben/vedetta/commit/f78867a11985d32bc1592cb5942f16555668c330))
- **faces**: face recognition uses YuNet (MIT) and Intel's face-reidentification-retail-0095 (Apache-2.0) instead of the InsightFace models, whose weights are for non-commercial research only. Stored faces are converted from their saved pictures when face recognition starts. The log names the people who need a new face because no picture is left. Copy the database before you upgrade if you may want to go back, because earlier versions do not recognize converted faces ([details](https://github.com/rvben/vedetta/blob/main/docs/MODELS.md#changing-over-from-the-insightface-models)) ([e04c0f5](https://github.com/rvben/vedetta/commit/e04c0f5725b14a7408c2d3cae4ba427980c16e11), [9bd95a0](https://github.com/rvben/vedetta/commit/9bd95a0b28de7585230af46ecb3daa5050f0e7ad))

### Added

- **detect**: support D-FINE nano as a detection model ([8533c1d](https://github.com/rvben/vedetta/commit/8533c1d56009d02b5f8c7d75877eeacce46d91ec))

### Fixed

- **ui**: keep the timeline playhead whole at both ends of the day ([8331550](https://github.com/rvben/vedetta/commit/83315502a30d934f435f9405f29ba91176617c6f))
- **stream**: stop a viewer's stats logger when the stream manager closes ([6b8a45b](https://github.com/rvben/vedetta/commit/6b8a45b9a909d767164b2e95073b4dd7f0cb1b17))
- **people**: recognize a person who was named from a face ([314ba8a](https://github.com/rvben/vedetta/commit/314ba8a869d8215910a53a8ceadce82b1d7f22d1))

### Performance

- **onnxruntime**: multiply matrices with vector instructions on Linux ([ee297b1](https://github.com/rvben/vedetta/commit/ee297b1c1a955429902da3c7d9a1d06e431018ae))
- **onnxruntime**: broadcast and reduce whole rows at a time ([99a3664](https://github.com/rvben/vedetta/commit/99a3664b978fe21e263adef4a6b88314994cd596))

## [0.9.5](https://github.com/rvben/vedetta/compare/v0.9.4...v0.9.5) - 2026-12-24

### Added

- **detect**: support RF-DETR nano as a detection model ([a523482](https://github.com/rvben/vedetta/commit/a523482ea371df1ff244c165d67e22833397bf53))
- **detect**: run transformer models on the Go ONNX engine ([0133ce4](https://github.com/rvben/vedetta/commit/0133ce45efadbd91f903208898c1cd936a755d86))

### Fixed

- **docker**: build the hwaccel image with an LGPL FFmpeg ([19a1f37](https://github.com/rvben/vedetta/commit/19a1f37532f380916726e2350f3e09b4256a804c))
- include third-party license notices with the binaries and images ([4f0be83](https://github.com/rvben/vedetta/commit/4f0be834473091fa1a5f3a7761ac03ac89ea13ab))
- **detect**: download the face models only when a zone uses face recognition ([e824156](https://github.com/rvben/vedetta/commit/e82415672cf7f7389b030ecafa975025b03b5e0b))

## [0.9.4](https://github.com/rvben/vedetta/compare/v0.9.3...v0.9.4) - 2026-12-24

### Fixed

- **recording**: report paused recording while the disk does not answer ([cde3c90](https://github.com/rvben/vedetta/commit/cde3c9011a2bd7bfcda2c7277746a34448df7bb9))
- **media**: preserve thumbnail chroma averaging ([110e9b3](https://github.com/rvben/vedetta/commit/110e9b366e3beaf3f9b2d32652e146d03df17d85))

### Performance

- **onnxruntime**: vectorize strided softmax and add parity tests ([3f8d7d9](https://github.com/rvben/vedetta/commit/3f8d7d9ac0b0d41e9f6a2ec8c33900fac0e2f2e9))
- **onnxruntime**: vectorize large sigmoid tensors ([9754bf8](https://github.com/rvben/vedetta/commit/9754bf81f3c37274c7dbf9e238e84047a649f415))
- **detect**: index component boxes by label ([4783377](https://github.com/rvben/vedetta/commit/478337768b7fccdb0f29268129db48bf9a7a314c))
- **detect**: skip no-op background blend for static scenes ([0ea68fb](https://github.com/rvben/vedetta/commit/0ea68fb08937f8d6df7ca20190c6e8bb51437842))
- **detect**: speed up face alignment warp ([74f6cac](https://github.com/rvben/vedetta/commit/74f6cac4e02ad0cdc46a994c1d9d85732597fa23))
- speed up RGB24 to RGBA word packing ([ec634af](https://github.com/rvben/vedetta/commit/ec634af85a144188d096abf30adcc2e4651a73d8))
- **detect**: unroll motion background update ([8ee5003](https://github.com/rvben/vedetta/commit/8ee5003388917926ffae9f97c13ed89755a1fa25))
- **detect**: unroll YOLO class score scan ([b5b5332](https://github.com/rvben/vedetta/commit/b5b5332c34a7d5a30193b22c284e5cb71d9e5403))
- **onnxruntime**: use branchless max in pooling and softmax ([35159fd](https://github.com/rvben/vedetta/commit/35159fdb19cb261f6c94a4af4876a1b605ae65c8))
- **onnxruntime**: specialize 5x5 padded max pooling ([3904216](https://github.com/rvben/vedetta/commit/39042168976a4e0d5434d1ea14d076b71e32ec76))
- **onnxruntime**: specialize transpose indexing and nearest resize rows ([cf821de](https://github.com/rvben/vedetta/commit/cf821de2f61ca6512f3692bfc7ef930435473b83))
- **onnxruntime**: speed up strided im2col copies ([5d6a412](https://github.com/rvben/vedetta/commit/5d6a412d835843717d20b328a5eb549876d0b552))
- **onnxruntime**: separable max pooling for padded stride-1 windows ([680c184](https://github.com/rvben/vedetta/commit/680c184742f02f85f39759c5445b6b3103c3c638))
- **onnxruntime**: tile strided softmax and precompute reciprocals ([66eda01](https://github.com/rvben/vedetta/commit/66eda01fc8920d36fba7940c2aaeb5402579f3fc))
- **onnxruntime**: speed up softmax exp and avoid input copy ([90b7737](https://github.com/rvben/vedetta/commit/90b773771c64e875db55cb8478b073b46fbf3627))
- **cry**: pool feature scratch and simplify magnitude ([cc04fc5](https://github.com/rvben/vedetta/commit/cc04fc5477f455cf3c879f21d62fb1a9dfcf4a4b))
- **stream**: interleave Opus resampler phases ([972b93a](https://github.com/rvben/vedetta/commit/972b93a1afe3eb50f083c95ef111c06e2fc5f587))
- **audio**: interleave upsampler phase accumulators ([f0bd013](https://github.com/rvben/vedetta/commit/f0bd013c9c6110e689de28e42aabbbe4a9fee60a))
- **cry**: precompute FFT plan and feature weights ([deac4f7](https://github.com/rvben/vedetta/commit/deac4f7786a012c10e6da834ab042c8dfd07571e))
- **detect**: scan YOLO class scores row-major ([96ce84b](https://github.com/rvben/vedetta/commit/96ce84b13a5ea929f943f12981b87545f311e8b6))
- **detect**: speed up model input preprocessing ([51f07cb](https://github.com/rvben/vedetta/commit/51f07cbb22fccb608541e7ac6d9a3c7d14a8fa01))
- speed up RGBA conversion and motion blur ([be9a14d](https://github.com/rvben/vedetta/commit/be9a14d321b746b880e29b822d4cf8af9ddf573d))
- **media**: speed up RGB24 conversion and snapshot frames ([d41e4e7](https://github.com/rvben/vedetta/commit/d41e4e745b537dcff53d12c5ee6e67e579f95dcd))
- **media**: speed up frame scaling and thumbnail encoding ([4110a03](https://github.com/rvben/vedetta/commit/4110a03644c2a3c00b9a681d7eabaf5dfd552ee9))

## [0.9.3](https://github.com/rvben/vedetta/compare/v0.9.2...v0.9.3) - 2026-12-18

### Added

- **webrtc**: play AAC camera audio in the WebRTC live view ([6e64366](https://github.com/rvben/vedetta/commit/6e64366b8bab574b82241ddd13e4d721ed5b6512))
- **zones**: set each zone's presence enter delay ([f7af1c1](https://github.com/rvben/vedetta/commit/f7af1c19419b33ec8a81f63f2439c3062ff6531c))
- **rtsp**: log handshake and first video packet timings ([00c8070](https://github.com/rvben/vedetta/commit/00c807055a2bdcb3ff787f11c22be7b401502b39))
- **recording**: resume promptly after stalls and report per-camera video progress ([9b07b0b](https://github.com/rvben/vedetta/commit/9b07b0b4a07697f4615aa21b233812c8f4ed7633))

### Fixed

- **api**: answer a zone without labels with an empty list ([47f5f92](https://github.com/rvben/vedetta/commit/47f5f922047f1b64e8c3c1db17197749110c7df6))
- **api**: answer a created zone with its stored ID ([fae4474](https://github.com/rvben/vedetta/commit/fae4474cb488195234674454b44296bf953cdd0a))
- **detect**: return inference buffers after their last reader ([bd5805e](https://github.com/rvben/vedetta/commit/bd5805eec8ae69ef9c397c1f29020b2d1ce0ab3f))
- **web**: keep WebRTC live when the first frame callback is delayed ([56ad466](https://github.com/rvben/vedetta/commit/56ad46618a8a12c1a28b89b66aac34ded8c3ab6f))
- **web**: keep tile sizing disabled until Firefox finishes loading the dashboard ([6f37dfe](https://github.com/rvben/vedetta/commit/6f37dfef2b15355534e7cdd702e22b4210ef3857))
- **rtsp**: retry promptly after losing an established video stream ([195f51a](https://github.com/rvben/vedetta/commit/195f51ae26d16368b69dad58946f0b825a878008))
- **stream**: start recording and live video sooner and reuse audio buffers ([7cfcba2](https://github.com/rvben/vedetta/commit/7cfcba2f15e6c0119bf83d21b2bfee30e08d325f))
- **api**: keep expected startup probes out of the error log ([76e04ba](https://github.com/rvben/vedetta/commit/76e04ba2581cfa0360364e504ae046d6abb5aaba))
- **deploy**: shorten recording interruptions during macOS upgrades ([e92b362](https://github.com/rvben/vedetta/commit/e92b362551417e4dcd4e5cf49f29beac6a99323f))
- **stream**: show motion during HLS startup and recover cleanly on reconnect ([23be375](https://github.com/rvben/vedetta/commit/23be375ea7196d363eecdcc817900379ef5c658e))
- **rtsp**: buffer a full high-resolution keyframe during republishing ([0852d3a](https://github.com/rvben/vedetta/commit/0852d3ab41a6dbd9f9065d496390caf61d2e5eac))
- **stream**: keep moving WebRTC video live and reuse cached HLS keyframes ([40c2c71](https://github.com/rvben/vedetta/commit/40c2c71749528782238ab3e132032475a545d906))

### Performance

- **camera**: decode a doorbell main-stream frame only for a person in view ([6dba90d](https://github.com/rvben/vedetta/commit/6dba90d7b482cd1626145abc307c9fc4d5e813d9))
- **recording**: write each fragment in one call ([ebb4862](https://github.com/rvben/vedetta/commit/ebb4862f50a104a51447fe438c208abe3bcf28fe))
- **detect**: release model files once they are loaded ([0e6180b](https://github.com/rvben/vedetta/commit/0e6180b8f7d685bfde7ed21d0909004d684b4434))
- **rtsp**: start queued streams as soon as video arrives ([31e5919](https://github.com/rvben/vedetta/commit/31e5919771b614553eeee8f0c8bafe2966e18a87))
- **media**: index recordings as they are written and scan older files in pairs ([0989bc9](https://github.com/rvben/vedetta/commit/0989bc92c5358f5b5e128a64de9ddf1ff47d4b9d))
- **media**: batch recording index reads and skip throttled picture copies ([229e47c](https://github.com/rvben/vedetta/commit/229e47c1c14739bcefbc30c7d92a27c0e6dbacd3))

## [0.9.2](https://github.com/rvben/vedetta/compare/v0.9.1...v0.9.2) - 2026-12-14

### Added

- **activity**: show alerts first and remember parked vehicles and false positives ([2c33713](https://github.com/rvben/vedetta/commit/2c33713b14fd80fcc9f6ab982db28d2302302487))

### Fixed

- **retention**: preserve offline snapshots and batch media checks ([e2e0a5b](https://github.com/rvben/vedetta/commit/e2e0a5b6c3d72a8687635ff2e9f59a182cdb2763))
- **faces**: make history scans retryable and report interruptions ([072fb49](https://github.com/rvben/vedetta/commit/072fb4901bcf02341ac5b6c79ca78ce29bb86881))
- **storage**: refresh snapshot totals when drives change and count each path once ([525d4f1](https://github.com/rvben/vedetta/commit/525d4f1b058daf2f0f6b0034f09aa44b827701f5))
- **snapshots**: avoid repeated offline scans and match face history to indexed events ([124aa6d](https://github.com/rvben/vedetta/commit/124aa6dc860102613f9b4e4bce193bb6840d8424))
- **storage**: reduce memory use on large libraries and reject invalid totals ([be7c34a](https://github.com/rvben/vedetta/commit/be7c34a429b9167884017df35440af0b7fbadb77))
- **storage**: protect snapshots when a separate drive disconnects ([1e81f65](https://github.com/rvben/vedetta/commit/1e81f65593f2e36e0e7dedef54fa297e0e196bf6))
- **storage**: count calendar days in weekly totals and daily charts ([3344de1](https://github.com/rvben/vedetta/commit/3344de1230c5667d652736069ee06fc6a0ae1f4a))
- **web**: serve clean page URLs and preserve deep links through sign-in ([9cee551](https://github.com/rvben/vedetta/commit/9cee55144f9477911a6ddf2dc19dc2da43973c2e))
- **storage**: distinguish unreadable media and disconnected drives from empty storage ([338c3cd](https://github.com/rvben/vedetta/commit/338c3cd60fffa11e2bc9b815787b69bf5f9eb7a5))
- **media**: keep audio with stalled keyframes at the part byte limit ([49c0a04](https://github.com/rvben/vedetta/commit/49c0a04511aa7f4d7539ea98faa73d18934d7396))
- **storage**: distinguish failed usage reads from empty recordings ([34b5b13](https://github.com/rvben/vedetta/commit/34b5b136f058294515252a45c8e979977ee1da40))
- **camera**: keep parked bicycles quiet and alert on movement ([d14725b](https://github.com/rvben/vedetta/commit/d14725bea706d9df4a13fd1d9946abbeea030a5d))
- **metrics**: count retained unanswered doorbell rings across restarts ([936f171](https://github.com/rvben/vedetta/commit/936f171f681214780a52dfee0d160d226020f7ba))
- **media**: preserve audio and B-picture timing across stalled video headers ([b1a22a9](https://github.com/rvben/vedetta/commit/b1a22a992d93b466c37a5868265a1d8303460a3a))
- **camera**: let viewers start live video when autoplay is blocked ([77a79d6](https://github.com/rvben/vedetta/commit/77a79d6fab4dcb34cecaa5e330a41f700f03a767))
- **media**: keep audio with stalled keyframes during recording ([22aeca1](https://github.com/rvben/vedetta/commit/22aeca17b2f2d3b36a7f9cf3ce3c1931c4106ee7))
- **camera**: save object snapshots from the frame that confirmed the detection ([6d19e66](https://github.com/rvben/vedetta/commit/6d19e66d3bc11b114eece9bf0683ab3ac5a1ae9a))
- **camera**: keep live frames flowing when snapshot storage stalls ([56593a7](https://github.com/rvben/vedetta/commit/56593a7b3165554577b9cce571407943b6195073))
- **doorbell**: confirm the first saved answer even after the call ends ([5377028](https://github.com/rvben/vedetta/commit/5377028f5c166cece5dd71339e8457f591664d3c))
- **recording**: report flushed video and show gaps in continuous coverage ([ae15796](https://github.com/rvben/vedetta/commit/ae157969cd3378897d8b1cd1565eab1fbfcc27dc))
- **clips**: keep AAC runs and their timing when seeking to a keyframe ([784d960](https://github.com/rvben/vedetta/commit/784d9607d58ebfa2c69c3beaa7d793aff5ebd2b4))
- **recording**: keep audio with its picture when packet arrival times tie ([58cdfcd](https://github.com/rvben/vedetta/commit/58cdfcde41b36394371d5e44fbd7cf7c9270dcc3))

## [0.9.1](https://github.com/rvben/vedetta/compare/v0.9.0...v0.9.1) - 2026-12-14

### Added

- **ui**: add quick camera navigation, touch previews and faster recording startup ([48b9676](https://github.com/rvben/vedetta/commit/48b9676e178dd7e418a779b45fcb7d8b449404bb))
- **ui**: redesign camera monitoring, event review and recorder settings ([8cdf070](https://github.com/rvben/vedetta/commit/8cdf070c3865396d00ed981476626f54049a9ffc))

### Fixed

- **doorbell**: require a picture before going live and bound recovery ([ada5e4e](https://github.com/rvben/vedetta/commit/ada5e4e9b2eb963ad25334ae99f9ddf22d359b37))
- **recording**: preserve AAC timing through packet loss and reordering ([2ca7bfa](https://github.com/rvben/vedetta/commit/2ca7bfad7250c29750cbab363eccbf6d8805d00f))
- **live**: measure HLS clock progress from the moment playback resumes ([bb92396](https://github.com/rvben/vedetta/commit/bb923966a50e2e20a0828db31f6a8df22ac2bf12))
- **live**: leave room for decoding when seeking into a cached video burst ([d2a1ae0](https://github.com/rvben/vedetta/commit/d2a1ae0e12a04d14d1745f694271798d417d2b98))
- **recording**: keep audio with its picture across startup and rotation ([9088174](https://github.com/rvben/vedetta/commit/90881743869853b1ca8adbf8f02b93aa65c0c3a5))
- **live**: start video from the latest keyframe once the viewer is ready ([459d590](https://github.com/rvben/vedetta/commit/459d590dd46a5bb104e6113eda6ac4bb83a4a636))
- **recognition**: preserve linked object images and skip expired thumbnails ([ec41b2a](https://github.com/rvben/vedetta/commit/ec41b2a1b9fa5825835702ab7f8119413b9ac477))
- **live**: recover frozen HLS video while audio keeps playing ([cea7e6d](https://github.com/rvben/vedetta/commit/cea7e6da93a2b4ae3796d708755734fc3f2bdcf5))
- **ui**: fit camera states and activity dates on narrow screens ([bf21b4d](https://github.com/rvben/vedetta/commit/bf21b4d413b11ae63c8a1fa9ee1b7f0bba2e23f5))
- **video**: retain complete codec parameters preceding a broken keyframe ([2077331](https://github.com/rvben/vedetta/commit/2077331c869dcc66e09d36192e06159767c14217))
- **video**: stop propagating H.264 damage after reference loss ([5154ed5](https://github.com/rvben/vedetta/commit/5154ed581b37556d5b4914c75dc39f448d7392e2))
- **rtsp**: preserve picture timestamps when repacketizing H.264 ([7cd9d87](https://github.com/rvben/vedetta/commit/7cd9d870211ebde2a108b7675d024e5b13e8d66f))
- **ui**: release search focus before handling the next shortcut ([86039da](https://github.com/rvben/vedetta/commit/86039daf54d0268fbdf78aa3078f20b9f9a45c73))
- **live**: recover when WebRTC video freezes while audio continues ([2504967](https://github.com/rvben/vedetta/commit/2504967f809dd810b8137a3bee129ef37414393d))
- **rtsp**: discard incomplete multi-slice H.264 pictures ([dab4ac4](https://github.com/rvben/vedetta/commit/dab4ac43d76b3ab189fc39619b62374ea56f0d2c))
- **live**: cancel WebRTC startup when switching to recordings ([56f1d4e](https://github.com/rvben/vedetta/commit/56f1d4e1f5a4fdcdc890e1d768cc592e4b2a782e))
- **live**: append MSE fragments in arrival order ([c0f2bd2](https://github.com/rvben/vedetta/commit/c0f2bd23a97ede7da6acc010a85197c6e76f04aa))
- **live**: reconnect frozen MSE video when pictures stop arriving ([60bd67a](https://github.com/rvben/vedetta/commit/60bd67a4dae1aff1b01a187a2500d0dda76d39db))
- **playback**: preserve recording time across gaps and paused seeks ([942a0c4](https://github.com/rvben/vedetta/commit/942a0c4d58b741fabc91f4f929b789ffead85367))
- **rtsp**: preserve recording timestamps across incomplete H.264 frames ([2cbadfd](https://github.com/rvben/vedetta/commit/2cbadfd62767ac6bcfd1153aad1936b2a9aa6979))
- **events**: alert when a parked vehicle starts moving ([bd23a27](https://github.com/rvben/vedetta/commit/bd23a273678afbe1700bf32672305e4646d70294))
- **api**: keep event clips readable during replacement ([4648a49](https://github.com/rvben/vedetta/commit/4648a49cf9ab7f18fef06d74f45fcbaab05b047a))
- **recording**: preserve H.264 B-frames and their presentation times ([0b54ab9](https://github.com/rvben/vedetta/commit/0b54ab9137bdc9ece397d6a1b4d809b593440a86))
- **recording**: align imported footage with complete video fragments ([2c71bff](https://github.com/rvben/vedetta/commit/2c71bfffbdcfa4d12c5bc2af794c0b3597883e98))
- **media**: keep timeline previews and seeks aligned with the recording ([9e5c7c1](https://github.com/rvben/vedetta/commit/9e5c7c160b2e76151f2c2b26dc35ea9ccda154c5))
- **recording**: protect recognition crops when the recording drive changes ([ee51d5a](https://github.com/rvben/vedetta/commit/ee51d5a6980b148b90234375e9e2f814e92cd1a1))
- **recording**: keep playback and exports on the paired drive ([4dbdaac](https://github.com/rvben/vedetta/commit/4dbdaac1950f3492ef129ca15d2952ac2958747c))
- **recording**: recover interrupted segments after restarts and drive moves ([f165eb8](https://github.com/rvben/vedetta/commit/f165eb8ca394876ed258c45b209bb51adfdd3748))
- **recording**: preserve event media when the recording drive is offline ([dd45f28](https://github.com/rvben/vedetta/commit/dd45f289af040a7d6e7c8d7796066983ea4e302c))
- **playback**: keep HLS seeks stable across viewers and recording growth ([6a590df](https://github.com/rvben/vedetta/commit/6a590dfd14a17c0705eb11c1da362864c3475cd6))
- **recording**: preserve event clips when extraction fails ([a77f47f](https://github.com/rvben/vedetta/commit/a77f47ffcb846850a9f4d6cb3ad86135ee9454c2))
- **recording**: preserve the segment index when storage is offline ([06ddce0](https://github.com/rvben/vedetta/commit/06ddce08fe008d831d589c369030494a5a219fd4))
- **ui**: keep simultaneous doorbell rings individually accessible ([8993c7f](https://github.com/rvben/vedetta/commit/8993c7f169c59605c72bb5e56dfb7de6180a1c1e))
- **event**: preserve face matches that overtake their queued event ([620be77](https://github.com/rvben/vedetta/commit/620be77bdda3f4053940b3f132e81e971f4d4615))
- **rtsp**: wait for fresh video parameters after camera reconnects ([b7ee524](https://github.com/rvben/vedetta/commit/b7ee5244e8c5a1fc9dce568224d999e3fc60d2c2))
- **recording**: stop emergency deletion as soon as disk space recovers ([18d7316](https://github.com/rvben/vedetta/commit/18d7316d53736b43fddb9c63c76567d12edbb07c))
- **api**: regenerate OpenAPI server for runtime v1.9 ([9805044](https://github.com/rvben/vedetta/commit/9805044d4a55712fffc42464e9f29ca72a312c46))

### Performance

- **event**: release camera images when their consumers finish ([707fc08](https://github.com/rvben/vedetta/commit/707fc080113fa40977b8d89128cd22de5e822b24))

## [0.9.0](https://github.com/rvben/vedetta/compare/v0.8.5...v0.9.0) - 2026-11-28

### Added

- **cry**: report when a camera's crying alerts stop working ([e94ed62](https://github.com/rvben/vedetta/commit/e94ed62f1ec1c9590cb81f65c3a0dc642ba39206))

### Fixed

- **mqtt**: publish camera status when MQTT is switched on while the server runs ([490e266](https://github.com/rvben/vedetta/commit/490e266456b9af413c0b7c5837c05f2884402d21))
- **recording**: warn about a partial GOP only when a keyframe was late ([7232284](https://github.com/rvben/vedetta/commit/7232284434b55c325a69d2157e31fae3fef5d3a2))
- **recording**: keep the last frame a camera sent before a stream stall ([b5434de](https://github.com/rvben/vedetta/commit/b5434de0600e2078e8c7eab824b1bd949ef3a43d))
- **camera**: refuse to start a camera whose previous run is still stopping ([e70522a](https://github.com/rvben/vedetta/commit/e70522a3b46f5b74a1c861e4af2f72dc4ed801b0))
- **recording**: report a write outage when it starts and ends, not at every retry ([9e1bbbb](https://github.com/rvben/vedetta/commit/9e1bbbbc41e9f054b3b2ebf6c2690ef9ef7a2a79))
- **notify**: warn once, not on every event, when no device is subscribed to push ([826b8d2](https://github.com/rvben/vedetta/commit/826b8d227879495dcaf2072f9fcb4f8096a36186))
- **events**: stop warning about ends of events that already ended ([e4b2afd](https://github.com/rvben/vedetta/commit/e4b2afd0e4c6a31213d3a9a65719672c8a71b759))
- **tracing**: send traces to /v1/traces when the endpoint URL has no path ([c6196b1](https://github.com/rvben/vedetta/commit/c6196b16d689ecac5935e9af84149ddb5ffba20e))

## [0.8.5](https://github.com/rvben/vedetta/compare/v0.8.4...v0.8.5) - 2026-11-27

### Fixed

- **recording**: keep a fragmented keyframe that follows a stream stall ([513a4e4](https://github.com/rvben/vedetta/commit/513a4e4437eff880c89aef18eb46b29f357b8b05))
- **recording**: rotate a segment at a keyframe so no video is lost ([682bac4](https://github.com/rvben/vedetta/commit/682bac43a9a4728b554924b14028338ff881bb55))

## [0.8.4](https://github.com/rvben/vedetta/compare/v0.8.3...v0.8.4) - 2026-11-27

### Performance

- **recording**: wake the recording loop once per frame, not once per packet ([c070dad](https://github.com/rvben/vedetta/commit/c070dada3cf0927cbd1bb4f47176608ae70984c9))

## [0.8.3](https://github.com/rvben/vedetta/compare/v0.8.2...v0.8.3) - 2026-11-27

### Performance

- **cry**: answer a silent window without running the model ([a273628](https://github.com/rvben/vedetta/commit/a2736287ebff7cf67ff8689d97f0149631868332))

## [0.8.2](https://github.com/rvben/vedetta/compare/v0.8.1...v0.8.2) - 2026-11-27

### Performance

- **detect**: convert a detection frame to RGB only when something reads it ([7ceaa54](https://github.com/rvben/vedetta/commit/7ceaa547599b4bf4afbe027ece7bb5116b11b28a))
- **detect**: mark motion pixels and blend the background in one branch-free pass ([9d50fb4](https://github.com/rvben/vedetta/commit/9d50fb4a6138d504c79bb654aebe0fdf476431c6))

## [0.8.1](https://github.com/rvben/vedetta/compare/v0.8.0...v0.8.1) - 2026-11-26

### Fixed

- **media**: show every open-GOP keyframe in main-stream snapshots ([ec018ce](https://github.com/rvben/vedetta/commit/ec018ceef6902707956c87375526f8460c081789))
- **media**: decode main-stream snapshots on demand, from the keyframe that arrived ([4b400dd](https://github.com/rvben/vedetta/commit/4b400dd28d2a67c6233018f40f93dc5a2f7e63e1))

## [0.8.0](https://github.com/rvben/vedetta/compare/v0.7.21...v0.8.0) - 2026-11-26

### Added

- **notify**: support a configurable Pushover API endpoint ([567018c](https://github.com/rvben/vedetta/commit/567018c97518aac81e5a13999eca5118f120baa2))
- **detect**: add an opt-in Core ML detection backend for macOS ([c80f7ab](https://github.com/rvben/vedetta/commit/c80f7abc54109a6aa622bc0ec092500eb205756a))

### Fixed

- **recording**: keep in-order G.711 audio in one encoder run ([6b09aed](https://github.com/rvben/vedetta/commit/6b09aed6211fe0f18e3cbf8635604adaf79426fc))
- **build**: build with Go 1.27.4 ([a1d4884](https://github.com/rvben/vedetta/commit/a1d4884207b1c3bb3abc7a0f38931f75aca805a5))
- **deps**: update gorilla/websocket and the OpenTelemetry log SDK past two advisories ([7a557df](https://github.com/rvben/vedetta/commit/7a557df74aee8e55793075348d35e797ec7cb38c))
- **detect**: wait for a running inference before closing the backend ([2413c56](https://github.com/rvben/vedetta/commit/2413c56ef94b73b495b6a7065aac7ac650cb3629))

### Performance

- **camera**: analyse doorbell frames only while the scene is active ([f3130c0](https://github.com/rvben/vedetta/commit/f3130c0079c37388fff6622acdbc4f8d9b1ba070))
- **detect**: blur interior pixels without per-neighbour bounds tests ([ecb87bc](https://github.com/rvben/vedetta/commit/ecb87bcb4538d4dd871118fa4100f9572db0c3d4))
- **cry**: skip the zero terms of the audio frontend ([ef53bc6](https://github.com/rvben/vedetta/commit/ef53bc6d3520adbf64ced2fdcbb978a0979851c7))
- **detect**: convolve depthwise layers directly and make ReLU branchless ([d514da9](https://github.com/rvben/vedetta/commit/d514da9c3936dac58250afb4bf60a92f6bf30b6f))

## [0.7.21](https://github.com/rvben/vedetta/compare/v0.7.20...v0.7.21) - 2026-11-25

### Added

- **api**: serve runtime profiles at /api/debug/pprof for admin callers ([cc8067c](https://github.com/rvben/vedetta/commit/cc8067c071d4dde20269fc8361cc1136b07d939d))
- **ui**: put today's events beside the camera picture ([584ec16](https://github.com/rvben/vedetta/commit/584ec165daf3fb12ea08d3842c5390790e1543a1))
- **ui**: show cameras as a wall of captioned pictures ([43d4619](https://github.com/rvben/vedetta/commit/43d4619c57c9a25fc18e739bddd057840497a9a0))
- **cry**: add local crying recognition with a camera-page monitor ([1bcf503](https://github.com/rvben/vedetta/commit/1bcf5033dd1dccd1294af383bb96d9674232de27))
- **live**: keep an audio-capable live transport and play HLS on any browser ([cef3f87](https://github.com/rvben/vedetta/commit/cef3f8769f1c87347eb35d7112d032f1cec44202))
- **ui**: show clock times and jump-to-time on the activity page ([cc977ec](https://github.com/rvben/vedetta/commit/cc977ecff1e4dd253b87a60d6179c73ba0861abd))
- **notify**: add fast Pushover doorbell photo notifications ([f831cce](https://github.com/rvben/vedetta/commit/f831cce6c1c618b1fb9d628527315234c73291d5))

### Fixed

- **ui**: make Try again reload a section that failed to load ([03429d9](https://github.com/rvben/vedetta/commit/03429d991af8fabba23b96f5c7ef7ab96d834daf))
- **ui**: keep the cry monitor on one line on phones ([13fa112](https://github.com/rvben/vedetta/commit/13fa112e4b7abd9a69c375207008133b9faa6c48))
- **ui**: keep keyboard focus on a tile when the dashboard re-renders ([d6bb007](https://github.com/rvben/vedetta/commit/d6bb007bd49d592182afb0da4db9db49c3684810))
- **auth**: keep a valid session signed in when its last-seen time cannot be saved ([c64c8ee](https://github.com/rvben/vedetta/commit/c64c8eef292fcbcfd01fa4129350c499b7fab860))
- **ui**: keep the player controls off the picture on touch screens ([c7c5abf](https://github.com/rvben/vedetta/commit/c7c5abf9f1011fdbff41c2ca60a030e669d3ff86))
- **ui**: keep dashboard tiles true to the camera's state ([1ff6d52](https://github.com/rvben/vedetta/commit/1ff6d52370df970cf4d51f82b1b31a50ff29f53d))
- **ui**: make amber text readable in the light theme ([7e2dd70](https://github.com/rvben/vedetta/commit/7e2dd70ae93bf4617612f7b3d2ec2a220ed5656c))
- **ui**: show the whole camera frame on the dashboard ([0daa580](https://github.com/rvben/vedetta/commit/0daa58070416358a9c256ca98f83b830fd02bb2b))
- **ui**: mark a rail event only while its playback is on screen ([54e825e](https://github.com/rvben/vedetta/commit/54e825e4c050fe5cb79e9782fdd5e5c9abb44fd7))
- **ui**: keep keyboard focus when the rail and the dashboard refresh ([1fa0ea1](https://github.com/rvben/vedetta/commit/1fa0ea1e5d3d4668acf766058130c2e8abf2c2da))
- **events**: count today's events from local midnight ([0891134](https://github.com/rvben/vedetta/commit/0891134a5fd0d99130daa211fdb018a2ce03dae1))
- **ui**: keep live overlays off recorded footage ([1a5e3c4](https://github.com/rvben/vedetta/commit/1a5e3c4e6f2c061d8c51f2e2a19817079e92a8ed))
- **ui**: use display names on the event and activity detail pages ([c95111e](https://github.com/rvben/vedetta/commit/c95111efb96fa5b398650be2ce64a7486dbc3a63))
- **ui**: show every time in one format ([080ad22](https://github.com/rvben/vedetta/commit/080ad2246883469c397b2dea054733ab82a6d6d4))
- **ui**: replace dead recognition placeholders with honest fallbacks ([845574a](https://github.com/rvben/vedetta/commit/845574aa29fbd30410a3ac20f8d13366166905b1))
- **ui**: date the oldest recording on the viewer's calendar ([cec3b49](https://github.com/rvben/vedetta/commit/cec3b4978d136d7849c2f0e88cf98ce02b619e48))
- **ui**: name cameras by their display name on the Storage page ([c2c89a5](https://github.com/rvben/vedetta/commit/c2c89a5c31243002c21437417c0a4b586eec10ff))
- **ui**: show camera status in Settings as labelled state badges ([d4d4adc](https://github.com/rvben/vedetta/commit/d4d4adc8bcb9b54977dc5164f6f906988a82f67e))
- **ui**: stop announcing the live transport in toasts ([fd806b6](https://github.com/rvben/vedetta/commit/fd806b66b7dfd5abe794af3087fc8165c8d627f1))
- **api**: serve the stylesheet to the signed-out login page ([ccec087](https://github.com/rvben/vedetta/commit/ccec087d4aa8b66c337f861460b201501bce39e5))
- **ui**: draw detection boxes only once the live video has a frame ([f0f24b8](https://github.com/rvben/vedetta/commit/f0f24b8ad1f31856516a9cad9398253cb3d62df3))
- **ui**: report one storage figure on the dashboard, Settings and Storage ([c839bcc](https://github.com/rvben/vedetta/commit/c839bcc9abc313c24078abbae5c52903046088f3))
- **ui**: keep the health pill degraded while page requests succeed ([96bc30a](https://github.com/rvben/vedetta/commit/96bc30a2357b34247b72bdbe40e1d5394965a582))
- **ui**: serve tile-sized event snapshots to galleries ([51cc537](https://github.com/rvben/vedetta/commit/51cc53742fae8159b2fc7a1946b7f509550e2378))
- **ui**: place recordings coverage relative to the selected day ([b0d9c6b](https://github.com/rvben/vedetta/commit/b0d9c6b10c633aab24cf11e8334cd9655d17797d))
- **ui**: stop pulsing status dots on snapshot cards and drop decorative glows ([015a488](https://github.com/rvben/vedetta/commit/015a48836fb04e86e133caad4cbdad834b7267cf))
- **detect**: compute exact sigmoid outside the lookup table range ([d6c45e3](https://github.com/rvben/vedetta/commit/d6c45e3f33dcc814b0fe14745b5a50a128a216de))
- **audio**: tolerate G.711 timestamp jitter without splicing windows ([589d1ad](https://github.com/rvben/vedetta/commit/589d1ad0b93f5014242081e16c0862000e88e148))
- **ui**: keep the range icon clear of the select label in WebKit ([a4db97d](https://github.com/rvben/vedetta/commit/a4db97d1b5c1c439e5ead3e9a56a1e5a61f72f7f))
- **deps**: resolve security advisories and refresh dependencies ([788384a](https://github.com/rvben/vedetta/commit/788384ac308a5de0c70be476a22d2ed7c72d9e2a))
- **deps**: require Go 1.27.3 in native and container builds ([8c8953a](https://github.com/rvben/vedetta/commit/8c8953aca7065eb3f687812fe43b2485dd0cf147))
- **deps**: require patched Go and HTTP/2 versions ([e5fba5d](https://github.com/rvben/vedetta/commit/e5fba5d41622cb83249193ec224fa5df638ccaab))
- **audio**: preserve G.711 recordings through playback and exports ([48f3eae](https://github.com/rvben/vedetta/commit/48f3eae43ec3e73f6b5c8ce56e583c5a1d96a312))
- **ui**: polish evidence review and close audit defects ([dd330ee](https://github.com/rvben/vedetta/commit/dd330eebe53693a39e0a4ba14d8fbae70419e089))

### Performance

- **media**: reuse decoded frame buffers instead of allocating one per frame ([702ff46](https://github.com/rvben/vedetta/commit/702ff46a15450b7543991ba1eeb05a1bb11b7d13))
- **detect**: vectorize the SiLU activation with Accelerate on macOS ([698c4a2](https://github.com/rvben/vedetta/commit/698c4a21fb9121fcfa44c250a5415733523fc15e))
- **detect**: bound convolution buffer retention by concurrency ([526b464](https://github.com/rvben/vedetta/commit/526b464b76e375659e118a63033b1e4ae3dafc57))

## [0.7.20](https://github.com/rvben/vedetta/compare/v0.7.19...v0.7.20) - 2026-09-28

### Fixed

- **ci**: pin lint-install toolchain to go.mod's go version ([08307aa](https://github.com/rvben/vedetta/commit/08307aafafdd6a7eb1dda258d86ea8ea115fdb7c))

## [0.7.19](https://github.com/rvben/vedetta/compare/v0.7.18...v0.7.19) - 2026-09-28

### Fixed

- **stream**: migrate off deprecated gortsplib and mediacommon APIs ([b600519](https://github.com/rvben/vedetta/commit/b6005199fac304e42b4220f4b3619a205ce81875))
- **deps**: bump google.golang.org/grpc to v1.84.0 ([2e80294](https://github.com/rvben/vedetta/commit/2e80294a85f4757bed7043a59c6caecdcd925ad1))
- **build**: move to Go 1.26.6 for 19 reachable stdlib advisories ([3ffdea9](https://github.com/rvben/vedetta/commit/3ffdea912a8de99a901b599d910cdf835ed07509))
- **recording**: log an unrecompressable source below WARN ([69798db](https://github.com/rvben/vedetta/commit/69798db261fdd2a76d77a79cbe7354ab35e92d29))
- **recording**: stop retrying recordings that can never be recompressed ([249c9b1](https://github.com/rvben/vedetta/commit/249c9b16ce02b07c43633c0c402be44767f68a34))
- **recording**: read the transcode failure cause from the worker ([0f99790](https://github.com/rvben/vedetta/commit/0f997902cb34747a96e5a0badfe8922df82d8f06))
- **media**: match the OpenH264 encoder ABI at the purego boundary ([47f37fc](https://github.com/rvben/vedetta/commit/47f37fc64e96aee1f96c757a37ed5dc4f855e1e4))
- **media**: name why a recompression produced no frames ([bd5ec97](https://github.com/rvben/vedetta/commit/bd5ec97d25411dce02008a9fff70ce70b5940a10))
- **media**: derive recompression output geometry once ([634d7c1](https://github.com/rvben/vedetta/commit/634d7c13e40d47390bd50eb79ba2e582f0ed0ba9))
- **stream**: disconnect MSE viewers stranded on a replaced consumer ([093995d](https://github.com/rvben/vedetta/commit/093995d8e2d51b4a7c05042d91cf395c12a8155d))
- **stream**: restore RTSP republisher consumers the source detached ([f7ea494](https://github.com/rvben/vedetta/commit/f7ea494b2c72359a670755f5ee7a300fe9d36e3a))
- **rtsp**: restore consumers the source detached after a panic ([61f6287](https://github.com/rvben/vedetta/commit/61f62876bc6910378db107af5fdf414bbd3ea52e))
- **api**: redact setup codes the parsed query cannot see ([3eaefa1](https://github.com/rvben/vedetta/commit/3eaefa13bf960719f9ce304b1d6bef8d3a69adfa))
- **api**: redact an encoded setup code and stop truncating the setup body ([ba01112](https://github.com/rvben/vedetta/commit/ba01112c972bd42f17988e1d5f15fdb287970977))
- **setup**: refuse a discovery target outside the local network ([308e682](https://github.com/rvben/vedetta/commit/308e682add9ce90710db7d69dd853586ff7a026b))
- **events**: make the since filter exclusive and normalize timestamp bounds ([77e0db2](https://github.com/rvben/vedetta/commit/77e0db24f067e298a719331250d6c7696b1b469c))
- **recording**: bound segment rotation at a packet-drop gap ([1717001](https://github.com/rvben/vedetta/commit/1717001c366f6bf47212b3226bd761701fc323b5))
- **recording**: start a trimmed clip on a keyframe ([d76a9c6](https://github.com/rvben/vedetta/commit/d76a9c6fd73bbddda766f5ae863f91a6ad3b4384))
- **stream**: keep live transports alive after a consumer panic or SSRC rewrite ([f145d42](https://github.com/rvben/vedetta/commit/f145d42fb19d92ebd46acf7b730bddf38849cfa7))
- **build**: stamp the version on every build path and scan dependencies ([3d913f1](https://github.com/rvben/vedetta/commit/3d913f15abf6861ab3381551266ac3f1ebb09025))
- **startup**: one startup path, one MQTT client, and a shutdown that waits ([3b3b948](https://github.com/rvben/vedetta/commit/3b3b9480160cfb619f3b058d75801de48fbaf278))
- **api**: gate every mutating route on admin scope and guard first-run setup ([81ec4b6](https://github.com/rvben/vedetta/commit/81ec4b619c91e7227082e4e7bb1b6fdfd1a1f2ba))
- **ui**: apply the theme before the stylesheet and handle an expired session ([d10a419](https://github.com/rvben/vedetta/commit/d10a419f4a2a46a6c54cc30f8e6bc177a7812f0c))
- **events**: keep event ends, and give MQTT a single owner ([1280a69](https://github.com/rvben/vedetta/commit/1280a698a6807186eeb2ed68ad538781a560c435))
- **detect**: fail loudly on a model the runtime cannot use ([c9bf78b](https://github.com/rvben/vedetta/commit/c9bf78bdf08fe55587ec01f7da012ce0e0b26de4))
- **config**: write config.yml atomically and refuse one the next start cannot read ([e9e0f3f](https://github.com/rvben/vedetta/commit/e9e0f3f032b1ad2a49288756b6744ae1f10877d2))
- **recording**: one recorder per camera, and stop losing segment data silently ([e28a3eb](https://github.com/rvben/vedetta/commit/e28a3eb69c6e812796faa670535a27b4d4510754))
- **stream**: contain consumer panics and share H.264 access-unit rewriting ([af5ad51](https://github.com/rvben/vedetta/commit/af5ad510a66e90d5dc9d37411c0746b7a2af5df0))

## [0.7.18](https://github.com/rvben/vedetta/compare/v0.7.17...v0.7.18) - 2026-09-03

### Fixed

- **notify**: log push dispatch outcome instead of intent ([eae7fb9](https://github.com/rvben/vedetta/commit/eae7fb9b683d70e2725f9a2d967eb6144bb5090f))

## [0.7.17](https://github.com/rvben/vedetta/compare/v0.7.16...v0.7.17) - 2026-08-26

### Fixed

- **stream**: normalize WebRTC frame boundaries ([db90f5b](https://github.com/rvben/vedetta/commit/db90f5ba9c6b3d2abc00045ecaeba4a2e5071bfa))

## [0.7.16](https://github.com/rvben/vedetta/compare/v0.7.15...v0.7.16) - 2026-08-26

### Added

- **logging**: add configurable logging.level ([50014f5](https://github.com/rvben/vedetta/commit/50014f591dcc75c75b9c12105dc521b2d21bf7d7))
- **doorbell**: answer a ring with live view and talkback ([3725624](https://github.com/rvben/vedetta/commit/37256244b2d08444853a118e5e13b9e60883e517))
- **notify**: add images to test notifications ([4e11670](https://github.com/rvben/vedetta/commit/4e11670185dafac165e69a55e39492887ef6bd3a))
- **activity**: add reversible evidence corrections ([499dad4](https://github.com/rvben/vedetta/commit/499dad42a5cf84e7738d0fb28943bfaef7ebf2ce))
- **activity**: add explicit incident lifecycle ([735af63](https://github.com/rvben/vedetta/commit/735af6373e1ca3b227329ca5e4dd5ce5be339c7b))
- **activity**: add incident-first review foundation ([8ff58c2](https://github.com/rvben/vedetta/commit/8ff58c22179761027bfe2412ae849450185d6eb9))
- **ui**: polish navigation and accessibility ([0c20f49](https://github.com/rvben/vedetta/commit/0c20f49898b359ff3d1130c5a068768ea720fb37))
- **events**: improve activity review workflow ([cabd836](https://github.com/rvben/vedetta/commit/cabd836ffaad3a1eab7b515536dd9295a81f2834))
- **api**: report a sleeping on-demand camera as sleeping, not offline ([4e91e1d](https://github.com/rvben/vedetta/commit/4e91e1d765af2de45fddca67a695f970c33d5ce5))
- **camera**: add on_demand mode for battery cameras ([de5159c](https://github.com/rvben/vedetta/commit/de5159ce3e1b82d7fdbbf9cb36e65701e2a10eaf))

### Fixed

- **detect**: decide C ONNX Runtime availability at build time ([e917fe5](https://github.com/rvben/vedetta/commit/e917fe5db01fa589ab2488112d1c110639740bcc))
- **stream**: clear stale iPhone autoplay prompt ([d6dc9e4](https://github.com/rvben/vedetta/commit/d6dc9e45889863a1f6fb0e132cfe2d9ecf2a67ae))
- **api**: stop reporting the startup readiness gate as a server fault ([017db29](https://github.com/rvben/vedetta/commit/017db294fc4cec48b49419f76ee274bd84b7eb76))
- **api**: classify each request once for tracing, metrics, and access logs ([5b464cf](https://github.com/rvben/vedetta/commit/5b464cf24b0e90deddedd1df52baa810e6bc0d8f))
- **config**: reject an unrecognized logging.level at startup ([9f5f271](https://github.com/rvben/vedetta/commit/9f5f2717b3dfcc4fac4b46eb819b14c6e5fee4a3))
- **logging**: keep the log rotating after a failed close ([3683852](https://github.com/rvben/vedetta/commit/368385295b57926b22426b0efdb97f1704b036d2))
- **stream**: preserve iPhone muted autoplay ([ee001f2](https://github.com/rvben/vedetta/commit/ee001f236377c07a448b76f3b1b4cfe62fc37cbc))
- **stream**: autoplay muted live video on iPhone ([1513f15](https://github.com/rvben/vedetta/commit/1513f15eeca6514c409b3aa57d6970e5df25e10a))
- **stream**: restore genuine iPhone live video ([72d514c](https://github.com/rvben/vedetta/commit/72d514cf8d78508bfa0f61068d4e9ef4b80f1f38))
- **stream**: start reliable iPhone feed immediately ([bafb4ec](https://github.com/rvben/vedetta/commit/bafb4eca6a113388e40781ca69ce1100cfcfd222))
- **stream**: bound iPhone live video recovery ([56350e9](https://github.com/rvben/vedetta/commit/56350e9ec027101b8ba969b2d1f6894999893d06))
- **rtsp**: rate-limit repeated connection error logs ([bec146f](https://github.com/rvben/vedetta/commit/bec146f52f4b2a34ad3138f76761379a8d3f3b11))
- **api**: grade HTTP access logs by outcome instead of logging every request at info ([339e008](https://github.com/rvben/vedetta/commit/339e0088b74bee8c5bf2fb17752847546f7b9185))
- **stream**: decode live HLS video on iPhone ([341c2e4](https://github.com/rvben/vedetta/commit/341c2e455bd88ab66da9fedd2eee1390fd33cbe2))
- **stream**: stabilize iPhone live playback ([cfd9d71](https://github.com/rvben/vedetta/commit/cfd9d711a2c21a6d907fc83fe26f09aeaff02621))
- **recording**: schedule historical clip repair ([c322d05](https://github.com/rvben/vedetta/commit/c322d05ab602cc5a7eeaf34f339813aadc5fa05a))
- **media**: assemble H264 frames by timestamp ([9360825](https://github.com/rvben/vedetta/commit/93608250c9f2a38a86dd80e5b078e5f6c81b9ca1))
- **events**: restore event video playback ([b30af56](https://github.com/rvben/vedetta/commit/b30af56a176cf829401f04a2a7b70804c302fc9f))
- **events**: prevent delayed and corrupted doorbell events ([d0aed1f](https://github.com/rvben/vedetta/commit/d0aed1f0ea89bdd4e9b001d576ff4b601279b8ee))
- **tests**: replace real network addresses with documentation ranges ([ab5d371](https://github.com/rvben/vedetta/commit/ab5d3719dc79cadf4c1218950b9e759710b85de9))
- **mqtt**: bound broker socket writes ([3a2e678](https://github.com/rvben/vedetta/commit/3a2e67855e0af7b739590331674b50c276e5a94c))
- **mqtt**: bound published snapshot resolution ([56d8db5](https://github.com/rvben/vedetta/commit/56d8db5fcd1f3229af0a1a6188cd7a353c5a908b))
- **mqtt**: treat sleeping cameras as connected ([9d6a06c](https://github.com/rvben/vedetta/commit/9d6a06cb4052e592f132ceaa68891fc745888ce6))
- **recording**: harden isolated recompression commits ([71f9fa1](https://github.com/rvben/vedetta/commit/71f9fa175d7c88c65ce65f8abfedbc8c9d173d12))
- **objects**: preserve sightings after event retention ([b3adbbb](https://github.com/rvben/vedetta/commit/b3adbbbbe3374f35ba5f51b847d58b8b1e7cb843))
- **media**: isolate native decoder pointers from GC ([cd65766](https://github.com/rvben/vedetta/commit/cd65766aa81715a90b726430bd8897672364eab0))
- **ui**: harden recovery and first-run flows ([7cbbe5e](https://github.com/rvben/vedetta/commit/7cbbe5ea2e8bce06bd8796d6a93ed3bae8629d8f))
- **ui**: harden recovery and polling ([62c4c48](https://github.com/rvben/vedetta/commit/62c4c48d44eb44d3093531c79b29c7e5bda6d169))
- **camera**: show unavailable states immediately ([012667e](https://github.com/rvben/vedetta/commit/012667e0d50c97bd56ec7ee66a8591ab3310e816))
- **camera**: make recording scrubbing smooth ([8474d9f](https://github.com/rvben/vedetta/commit/8474d9f36241479fd0d58c538e1438e9e78fc567))
- **lifecycle**: unify graceful shutdown ([c009fe6](https://github.com/rvben/vedetta/commit/c009fe6a55fc290af2977840d4d99cd54f9d4e0e))
- **camera**: distinguish an unreachable on-demand camera from a sleeping one ([9266347](https://github.com/rvben/vedetta/commit/92663474e11dfe3b4bc639d00f128dd49412914f))
- **stream**: reattach consumers after source replacement ([f70dd7d](https://github.com/rvben/vedetta/commit/f70dd7d762c932d139ecc4aafe80cb4840390026))
- **config**: preserve advanced recording settings ([470bc95](https://github.com/rvben/vedetta/commit/470bc9575f9ae2fa9bf3117354d6de1efb54edf0))
- **api**: keep camera fields the edit form does not expose ([e21e363](https://github.com/rvben/vedetta/commit/e21e36324a0408b1e8402a41772b0fccffcc0777))

### Performance

- **stream**: prime WebRTC viewers from warm feed ([a4785a7](https://github.com/rvben/vedetta/commit/a4785a76d03df91a66de8fec0e3a094f51cc5a56))

## [0.7.15](https://github.com/rvben/vedetta/compare/v0.7.14...v0.7.15) - 2026-07-10

### Added

- **camera**: distinguish a zone departure from a lost object ([1e415c1](https://github.com/rvben/vedetta/commit/1e415c10c0e940a1591dcabb53637bdc115f9ab5))

## [0.7.14](https://github.com/rvben/vedetta/compare/v0.7.13...v0.7.14) - 2026-07-09

### Fixed

- **camera**: base zone presence on detections, not on coasting tracks ([d70a09b](https://github.com/rvben/vedetta/commit/d70a09b08dcca25cbd45fb3318a55d0cda0a6633))

## [0.7.13](https://github.com/rvben/vedetta/compare/v0.7.12...v0.7.13) - 2026-06-27

### Added

- **media**: default decode to software; hardware decode is opt-in ([da10bf3](https://github.com/rvben/vedetta/commit/da10bf3573a108fbb91a188f530ee9e073f10fc8))
- **media**: build NVDEC without CUDA toolkit and verify it in CI ([896901e](https://github.com/rvben/vedetta/commit/896901ec77d6a1d7692df45ba0d66ca3271e70da))
- **media**: add opt-in Linux VA-API/NVDEC hardware decode ([cf088a0](https://github.com/rvben/vedetta/commit/cf088a080cf35c6bcfb21537abd745c90d2d927c))
- **media**: add VideoToolbox hardware H.264 decode with software fallback ([254624c](https://github.com/rvben/vedetta/commit/254624c80fe3a7279c13616a94b371395610c4e2))

### Fixed

- **media**: build NVDEC without the CUDA toolkit headers ([c5824d2](https://github.com/rvben/vedetta/commit/c5824d28e0fc8b83beed88db65eed30a55a7840d))

## [0.7.12](https://github.com/rvben/vedetta/compare/v0.7.11...v0.7.12) - 2026-06-15

### Added

- **onvif**: renew PullPoint subscription before expiry to avoid event gaps ([80967a2](https://github.com/rvben/vedetta/commit/80967a28c993c39027ce21721db0168fb3baf2de))
- **metrics**: export doorbell press and unanswered metrics ([9f8cebe](https://github.com/rvben/vedetta/commit/9f8cebe8855071d3e930bc4e7cad358e0e0af14c))
- **mqtt**: publish Home Assistant doorbell discovery with lifecycle cleanup ([c7ae275](https://github.com/rvben/vedetta/commit/c7ae275ef0e179e9cb7dcc24c208c16cf317c5f6))
- **camera**: fire the configured doorbell webhook on each press ([9d3af02](https://github.com/rvben/vedetta/commit/9d3af028c2ee83d2ea57b346280774699c52e3d4))
- **notify**: distinct push copy for doorbell rings ([3c4fde0](https://github.com/rvben/vedetta/commit/3c4fde0c62e33fa963354756d134ca4a8fe0448e))
- **ui**: add doorbell ring history page ([9be7051](https://github.com/rvben/vedetta/commit/9be70516e5d0f9ecdf56563793727d5e8ed6d1c0))
- **ui**: persistent doorbell banner with acknowledge/view actions and chime ([29a9cff](https://github.com/rvben/vedetta/commit/29a9cff23104742cde6d5bf621ca71a8cfdaf233))
- **ui**: show answered/missed badge for doorbell rings in the gallery ([ce70ad5](https://github.com/rvben/vedetta/commit/ce70ad5c3546c8bc5b42d0a8a1bbfbf36952bd21))
- **api**: add kind filter to events list and gallery partial ([393522d](https://github.com/rvben/vedetta/commit/393522d95cbe16b7934c02a75db3ef755d5610d4))
- **api**: add idempotent doorbell answer endpoint with SSE broadcast ([bc8d74e](https://github.com/rvben/vedetta/commit/bc8d74ed172761f176d806fd2fcd927dda5156cc))
- **onvif**: debounce doorbell presses and inject them into the event loop ([a6e593a](https://github.com/rvben/vedetta/commit/a6e593a2136ca914f40ba4d9064fec0f2c2a7da9))
- **events**: route doorbell rings through the loop with synthetic-end clips ([0e5da5a](https://github.com/rvben/vedetta/commit/0e5da5afbf2575684e0618b53f7535c0c25476d5))
- **camera**: add SubmitDoorbellPress event injection primitive ([00b258f](https://github.com/rvben/vedetta/commit/00b258fa687ce1cdcfc8c5481c7cacc1d396d7e6))
- **config**: add global doorbell defaults with per-camera overrides ([fad4136](https://github.com/rvben/vedetta/commit/fad41368d059b11d17c64ec5b0f71d5947c66dd2))
- **storage**: add doorbell kind + answer columns and queries ([07f7a2a](https://github.com/rvben/vedetta/commit/07f7a2a021cd4d92f214c22fee49da4bd487c131))
- **camera**: add Kind and answer fields to Event ([4eebbac](https://github.com/rvben/vedetta/commit/4eebbac164153b5d9b127044af3158ee85dc6e40))

### Fixed

- **onvif**: parse PullMessages NotificationMessage at the correct nesting ([cc051b1](https://github.com/rvben/vedetta/commit/cc051b1afd9e77c3def337ee7d012a30dfcf2898))
- **onvif**: discover event service port, use WS-Security and WS-Addressing for subscriptions ([0cc675f](https://github.com/rvben/vedetta/commit/0cc675f9ce01af0d14aadaa1059f064e36ba8b9d))
- **ui**: stop doorbell answered/missed badge overlapping the score badge ([6a23054](https://github.com/rvben/vedetta/commit/6a23054e2220a474b9938850608ec8bed5609658))
- **doorbell**: kind-filter event counts and guard answer to doorbell rings ([76cbaec](https://github.com/rvben/vedetta/commit/76cbaeca5331f5d0e38c6a85f22f298ca6e954a2))
- **doorbell**: publish trigger from emit path, skip object-count, enrich banner with recognized person ([2eec91f](https://github.com/rvben/vedetta/commit/2eec91fe5007465006f465075945b4e6fafc9463))

## [0.7.11](https://github.com/rvben/vedetta/compare/v0.7.10...v0.7.11) - 2026-06-14

### Added

- **api**: warm running cameras' live-HLS consumers on a reconcile loop ([6c25596](https://github.com/rvben/vedetta/commit/6c25596d5a2d5e068454300e6718296acb3a986b))
- **camera**: add RunningCameraDetectURLs for HLS warming ([5d8a03f](https://github.com/rvben/vedetta/commit/5d8a03f2eeadaa99e87d11a2a7b7dea0c3fedbde))
- **stream**: add SetWarmURLs to keep live-HLS consumers warm ([38a4234](https://github.com/rvben/vedetta/commit/38a4234c868ed26261a1293c56c42ef6e24eca20))
- **stream**: add warm-consumer set and manager lifetime to HLSManager ([c21f7a3](https://github.com/rvben/vedetta/commit/c21f7a3e7b5f3cc0da31ee06f8e5bb16aa48b929))
- **stream**: make HLS consumer creation rebuild on source recreation ([49a07c4](https://github.com/rvben/vedetta/commit/49a07c43e30cb2675417643324f4843e3496b9f4))
- **watchdog**: graceful self-restart on sustained memory pressure ([069e9ae](https://github.com/rvben/vedetta/commit/069e9aef6a09cdaf65121b5a2e1867a63c6e0051))

### Fixed

- **detect**: stop concurrent inference latching GC off ([4fc9866](https://github.com/rvben/vedetta/commit/4fc9866db823f8633b9200eb74b6dccef5a1152e))
- **stream**: anchor playback HLS to wall-clock time across file boundaries ([6f0c5c3](https://github.com/rvben/vedetta/commit/6f0c5c38b58778e5bb82f92b33e6c52d59508f8c))
- **api**: resolve recording day boundaries in the viewer's timezone ([5e139f8](https://github.com/rvben/vedetta/commit/5e139f82f8cd21ff2dfeba3e53ff8db576776780))
- **recording**: rotate segment on video RTP timestamp gap ([056d156](https://github.com/rvben/vedetta/commit/056d156e941a0fcde85366a71d4d42c703f52307))
- **ui**: cap timeline seek snap tolerance at 15 seconds ([934ae9b](https://github.com/rvben/vedetta/commit/934ae9b0bde5475ab1d7b4d585853705b49aad38))
- **camera**: defer event-snapshot copy until a track emits an event ([4ab4a94](https://github.com/rvben/vedetta/commit/4ab4a94ac5ba35129467695dd2e3663257a69e4a))
- **stream**: clamp over-declared H.264 level so iOS HLS starts fast ([0761d7b](https://github.com/rvben/vedetta/commit/0761d7b577deadb7c7b403c46883420f3bd179c0))
- **stream**: strip SEI NALs from live HLS so iOS decodes proprietary-SEI cameras ([e0b7ad2](https://github.com/rvben/vedetta/commit/e0b7ad2c32e81461660188b4aa70a7e13fd6391c))
- **api**: guard nil context in warm HLS reconcile loop ([1597aa9](https://github.com/rvben/vedetta/commit/1597aa9dce2a73224d880f8b284d05ec98ddd01f))
- **stream**: rebuild warm HLS consumer poisoned before video params ([72f042d](https://github.com/rvben/vedetta/commit/72f042d3fc9f828f87ba89e4a388ad2a666385e5))
- **recording**: delete orphaned segment rows when the file is missing ([9f5fb68](https://github.com/rvben/vedetta/commit/9f5fb68bf2df42c40fd49bdec12bfc60fef40be0))
- **recording**: run clip recompression in an isolated subprocess ([526290a](https://github.com/rvben/vedetta/commit/526290ab671818a77185971e2af30a2b10b20ec7))

## [0.7.10](https://github.com/rvben/vedetta/compare/v0.7.9...v0.7.10) - 2026-06-02

### Added

- tier events as alert or detection so parked vehicles are low priority ([19a9d64](https://github.com/rvben/vedetta/commit/19a9d64be081a581a8efbcf29894d0bd7b94c728))

### Fixed

- address review findings on event tiering and re-ID ([0cccb68](https://github.com/rvben/vedetta/commit/0cccb68a55e36317b9953d2d0b8e7489fa2f98a8))
- **detect**: assign only the best-matching known object and raise re-ID threshold ([a43df09](https://github.com/rvben/vedetta/commit/a43df09127ab1f67b0266a669d2af772976216a8))

## [0.7.9](https://github.com/rvben/vedetta/compare/v0.7.8...v0.7.9) - 2026-06-02

### Added

- **rtsp**: log the negotiated transport on connect ([94ee3ea](https://github.com/rvben/vedetta/commit/94ee3eaf4a08f6925f77e4c55d30a1b88d4f04ce))
- **camera**: re-confirm stationary objects to keep parked cars as one event ([e09f1d1](https://github.com/rvben/vedetta/commit/e09f1d1b72c8c7e8e79c2416381d029011f778aa))
- **rtsp**: add per-camera RTSP transport (tcp/udp/auto) ([ebfba56](https://github.com/rvben/vedetta/commit/ebfba56e4d6099f510baba3ba8cd77d1fed2c069))

### Fixed

- **rtsp**: apply per-camera transport regardless of which consumer connects first ([e683b5a](https://github.com/rvben/vedetta/commit/e683b5a467be9db358f6b6edd9102deef7dc5b0f))
- **detect**: keep parked vehicles as one track to stop duplicate events ([ef335d8](https://github.com/rvben/vedetta/commit/ef335d87c8fdf16d80e12db778d202d55b6ee3cf))

## [0.7.8](https://github.com/rvben/vedetta/compare/v0.7.7...v0.7.8) - 2026-06-02

### Fixed

- **web**: use the raw camera name for dashboard snapshot refresh ([4c5c1d0](https://github.com/rvben/vedetta/commit/4c5c1d049f8d370d94c53a0a36a3f2d484a57f6f))

## [0.7.7](https://github.com/rvben/vedetta/compare/v0.7.6...v0.7.7) - 2026-06-02

### Fixed

- **rtsp**: resolve data race between probe timeout Close and client Start ([be58400](https://github.com/rvben/vedetta/commit/be58400d901f2b91bc2fb9476b8e7b7ff393620f))

## [0.7.6](https://github.com/rvben/vedetta/compare/v0.7.5...v0.7.6) - 2026-06-02

### Added

- **api**: expose camera last-seen and serve stale snapshots when offline ([9a82689](https://github.com/rvben/vedetta/commit/9a82689369d457ccc99e47d5a5dbecfaa569c94e))
- harden against runtime wedges with a supervisor and log rotation ([4b4662b](https://github.com/rvben/vedetta/commit/4b4662ba45cb922230df96f5e4de285d8877f9e2))

### Fixed

- **stream**: stop webrtc from mutating the shared fan-out packet ([83d5ea5](https://github.com/rvben/vedetta/commit/83d5ea5537822f72eeed1e7958deb3e6b1ab7d46))
- **media**: prevent use-after-free of the OpenH264 decoder on teardown ([3dd8972](https://github.com/rvben/vedetta/commit/3dd897201dad2aeacd2948bee4f14153c8441799))

## [0.7.5](https://github.com/rvben/vedetta/compare/v0.7.4...v0.7.5) - 2026-05-30

### Added

- **ui**: play recording segments inline on the recordings page ([b764246](https://github.com/rvben/vedetta/commit/b76424654243302b0cf52fe8840f24dfa90af1b0))
- **ui**: add keyboard hint title to timeline track ([efab281](https://github.com/rvben/vedetta/commit/efab28184f7c0fd289c1fef18cd2db336a0a157b))
- **ui**: humanize camera name in breadcrumb and title ([16fcbf6](https://github.com/rvben/vedetta/commit/16fcbf6a3deba6eb476403d2911b778d15553ab9))
- **ui**: set initial timeline slider aria value on load ([aa1714f](https://github.com/rvben/vedetta/commit/aa1714f832b9866a48a245e49fe4e27eb71db2ba))
- **ui**: add zoom in/out buttons to the timeline ([7edc8c0](https://github.com/rvben/vedetta/commit/7edc8c0d6525fc967ddae0da766071645671ed50))
- **ui**: add discoverability hint for timeline zoom/pan ([8be6b73](https://github.com/rvben/vedetta/commit/8be6b737d64bbbc18da7bb078ff7190e54a90d9a))
- **ui**: improve setup wizard accessibility and add back navigation ([fb528c0](https://github.com/rvben/vedetta/commit/fb528c0ff5b7fa7138920c560c51a85031400193))
- **ui**: improve login accessibility (live errors, password toggle, focus, copy) ([d979792](https://github.com/rvben/vedetta/commit/d9797925a93bc1cd3c1280df1aed4ea443550328))
- **ui**: event detail UX improvements - label, a11y, layout, styles ([5ec8fa6](https://github.com/rvben/vedetta/commit/5ec8fa637f3d960aab7ea802e605464411fc2b0e))
- **ui**: title-case detection label in document title ([c299f65](https://github.com/rvben/vedetta/commit/c299f6543efea1cf4bdf2e843e515616a7309cf8))
- **ui**: show snapshot poster while event clip buffers ([59da90c](https://github.com/rvben/vedetta/commit/59da90cea717c726abdf0aafdafbce12b2f11dfb))
- **ui**: expose dashboard view-toggle state via aria-pressed ([31e4981](https://github.com/rvben/vedetta/commit/31e4981617c4fd9a32c5e79421635c86d7754319))
- **ui**: humanize camera names and labels on dashboard cards ([3bda680](https://github.com/rvben/vedetta/commit/3bda680025f959dc5e48b87bfc6b3476d12aa015))
- **ui**: add page title and skip-to-content link to dashboard ([e4539e6](https://github.com/rvben/vedetta/commit/e4539e635d775d4e68134f6ff2c311c37f3023d6))
- **ui**: add empty and loading states to recordings ([3157418](https://github.com/rvben/vedetta/commit/3157418bdbae004850d6d9ccb6eaa26c0b7faca1))
- **ui**: show total coverage duration on recordings segment toggle ([915acf9](https://github.com/rvben/vedetta/commit/915acf96207b84cb59405f03e6b04545f8d919bc))
- **ui**: explain recording gaps on the coverage timeline ([6bb1db4](https://github.com/rvben/vedetta/commit/6bb1db46f8bcd4836f4a25c9470da5942967207d))
- **ui**: add accessible names and roles to recordings controls ([b2a3bea](https://github.com/rvben/vedetta/commit/b2a3beafcd5d69585f9ea9338e755a9774a1a7ca))
- **ui**: flag duplicate people, show last-seen, handle empty thumbnails ([c89d842](https://github.com/rvben/vedetta/commit/c89d8428b2f423b3471ba3f5fa0e4b59ddf57b03))
- **ui**: disambiguate duplicate objects and label confirm modal ([7862209](https://github.com/rvben/vedetta/commit/7862209263dd6f4c5031fce9ac7e0fa44cbca81d))
- **ui**: make object/person thumbnails keyboard-accessible ([e84398d](https://github.com/rvben/vedetta/commit/e84398d77980a3efe4eed0cd5939b2bb9d9b0cbd))
- **ui**: add accessible names to editable name fields ([bc83b23](https://github.com/rvben/vedetta/commit/bc83b2317bbaf109ab6559c7e6c970b33976e799))
- **ui**: make editable name fields visibly editable ([a886b82](https://github.com/rvben/vedetta/commit/a886b82c8bc59b437d2fcbed586f5eb60da88767))
- **ui**: add unit hints and busy state to settings controls ([99cdeb4](https://github.com/rvben/vedetta/commit/99cdeb4403aeeece4396d0cf3e68553e9c30669a))
- **ui**: announce settings save status via aria-live ([626b0ef](https://github.com/rvben/vedetta/commit/626b0efad1260e1d03c718f39c02be9bb83662d0))
- **ui**: associate labels with settings form controls ([5bf170c](https://github.com/rvben/vedetta/commit/5bf170c6499bfc1ade150f2ea0141684f9f10d44))
- **ui**: add relative oldest-time and loading state to storage ([cc1a42b](https://github.com/rvben/vedetta/commit/cc1a42b87a9dd00951145a508630cbf83bba7fd4))
- **ui**: show visible tooltips on storage usage spark bars ([eef4c51](https://github.com/rvben/vedetta/commit/eef4c51e38ee6eb587c5e825ca4765001f7403ef))
- **ui**: label storage action buttons with camera context ([27f0e0d](https://github.com/rvben/vedetta/commit/27f0e0d1c2eb479af369f0bdcc64142c93804a8e))
- **ui**: add disk capacity gauge and total to storage page ([7dacfc2](https://github.com/rvben/vedetta/commit/7dacfc2c7bbfd4e9a4d8685921ad22d09ec0a58e))
- **ui**: add loading skeletons and end-of-list signal to events ([2285748](https://github.com/rvben/vedetta/commit/228574825fa7691f8666689fb529b28368a46509))
- **ui**: color event confidence badge by score ([2d0f2ec](https://github.com/rvben/vedetta/commit/2d0f2ecec0d8b82d5325fb460423bb2a10a1445f))
- **ui**: expose filter chip selected state via aria-pressed ([1b22b48](https://github.com/rvben/vedetta/commit/1b22b48fbf19502d9e677c6f7a013717f816836c))
- **ui**: humanize camera names and event thumbnail alt text ([94fae87](https://github.com/rvben/vedetta/commit/94fae87b2b13e6c80dccade3a0f27c506c8c5555))
- **api**: add displayName template helper for humanizing slugs ([d3b0b7f](https://github.com/rvben/vedetta/commit/d3b0b7f447a71e1ed8d33b07488318640d511e1e))
- **ui**: ensure visible focus ring on all focusable controls ([c514f70](https://github.com/rvben/vedetta/commit/c514f701ac1b02e70bbeb3a623cd56646f88b329))
- **ui**: reveal hover-only controls on touch devices ([1419d21](https://github.com/rvben/vedetta/commit/1419d21e77705d82c175fb58e65a27c6c37303a2))
- **ui**: enlarge small controls to 44px on touch devices ([3c687a7](https://github.com/rvben/vedetta/commit/3c687a746c5044413271de7a85e73895cf752f00))
- **ui**: minimap tap-to-recenter and drag-to-pan ([eae94cd](https://github.com/rvben/vedetta/commit/eae94cd76108cff5718ab04b6a3dd14a7d472881))
- **ui**: keyboard control and aria values for timeline slider ([1b83db2](https://github.com/rvben/vedetta/commit/1b83db2dedf9096444fb4e2bc3b00a3850e0a8ca))
- **ui**: viewport-aware timeline defaults + live-follow + LIVE wiring ([9e89184](https://github.com/rvben/vedetta/commit/9e89184faecc4693e92c56520eaf575f4641a524))
- **ui**: pointer-event zoom/pan/tap gestures on timeline track ([2d98d5a](https://github.com/rvben/vedetta/commit/2d98d5a8712a6ea0440c6a07f8e48dc9a15d36b4))
- **ui**: add timeline minimap and dynamic axis labels ([f2e30dd](https://github.com/rvben/vedetta/commit/f2e30dd29fdc3c3e9541c5cc627772cff33c8297))
- **ui**: add timeline-window event, coverage, and seek helpers ([979b40c](https://github.com/rvben/vedetta/commit/979b40c0663dc7001b52b413003caf4ddf88c941))
- **ui**: add timeline-window tick + snap-tolerance helpers ([68cab72](https://github.com/rvben/vedetta/commit/68cab722dfc97c196dbc6c9f836c5fd730c346bc))
- **ui**: add timeline-window default/viewport/reset helpers ([ad0917a](https://github.com/rvben/vedetta/commit/ad0917a9381f7e781376f6f6d1829fdb1438d500))
- **ui**: add timeline-window zoom/pan/follow helpers ([a351b2a](https://github.com/rvben/vedetta/commit/a351b2a06b00ce9cd6880012565deb3209bac3ca))
- **ui**: add timeline-window math module (core mapping) ([54a148d](https://github.com/rvben/vedetta/commit/54a148d180ca65d80a3972a0c2b5e9eb1d0e5ef7))

### Fixed

- **ui**: use hyphens instead of en/em dashes in recordings and people labels ([d9ce148](https://github.com/rvben/vedetta/commit/d9ce148c5e20b6ef62f31e7098a3184b80493f82))
- **ui**: suppress detection overlay and keep snapshot until live video has a frame ([d05cd3e](https://github.com/rvben/vedetta/commit/d05cd3ed664a755cdefdeab17f82e9158322c9f6))
- **ui**: stack storage per-camera actions on mobile to stop overflow ([67ed307](https://github.com/rvben/vedetta/commit/67ed307170295470b8b55fdacde273bd40ad54ae))
- **ui**: let vertical page scroll pass through the timeline minimap ([8406116](https://github.com/rvben/vedetta/commit/84061164a962bb5513e59594bddbcc408d2613f8))
- **ui**: stop lone camera tile from stretching full width ([a621e5d](https://github.com/rvben/vedetta/commit/a621e5d112ce90613ee55969465a9d4e73a2c1bb))
- **ui**: make recordings segment rows usable on narrow viewports ([abcfc58](https://github.com/rvben/vedetta/commit/abcfc586be12262930e8ccb8fe5603ff49452201))
- **ui**: wrap page header on mobile and label page sections ([d6f231d](https://github.com/rvben/vedetta/commit/d6f231dac6ded078ad99ab4e131de29eb27dcbea))
- **ui**: align settings mobile breakpoint and prevent horizontal overflow ([fa340ae](https://github.com/rvben/vedetta/commit/fa340aed2548c16ea2d3a34f32584f13d853c0c4))
- **ui**: make storage per-camera table usable on narrow viewports ([3bf147e](https://github.com/rvben/vedetta/commit/3bf147e15e6919683631e104cf4174ab9d3f6cda))
- **ui**: wrap events legend on narrow viewports ([1f4e7ab](https://github.com/rvben/vedetta/commit/1f4e7ab0c74e2d5e4cd1d7865184f879f325c15c))
- **ui**: show human-readable durations in settings ([68b4494](https://github.com/rvben/vedetta/commit/68b449463b1918e4517921e8622eabce88bf86fa))
- **ui**: make event-detail breadcrumb time match the metadata card ([6f1c8e5](https://github.com/rvben/vedetta/commit/6f1c8e5fdafff04aa9c0fe852740390f0ba30646))
- **ui**: use defined tokens for setup config-readonly error styling ([eb26417](https://github.com/rvben/vedetta/commit/eb26417cef41cb211f8dca39b20ecdc7787a6a1c))
- **ui**: keep object filter active during events infinite scroll ([cc03758](https://github.com/rvben/vedetta/commit/cc03758732dd4c765df991e83dc1c21fd604bf48))
- **ui**: move event duration badge to top-left to stop overlap with label ([db0c611](https://github.com/rvben/vedetta/commit/db0c611bb04ae07eb628c96fc177aec2ea328be6))
- **ui**: raise tertiary-text contrast to meet WCAG AA ([d9db85e](https://github.com/rvben/vedetta/commit/d9db85e71bcdb6f50692a376e380b6573ae9e37e))
- **ui**: correct pan-start jump, playback-during-pan, and multi-pointer edge cases ([5b0925a](https://github.com/rvben/vedetta/commit/5b0925a776ca8aa2626f85ead45a678aa9fa4a44))
- **ui**: hide timeline playhead on past dates each frame; simplify live-follow gate ([ab4a63b](https://github.com/rvben/vedetta/commit/ab4a63b025b37fc6dd9687eca96deb40f47e9e80))
- **ui**: align live snapshot backdrop sizing with foreground transports ([f881b7c](https://github.com/rvben/vedetta/commit/f881b7c27a9121a2aa7e41fc5042557f416e78ee))

### Performance

- **ui**: lazy-load object/person thumbnails ([f6c115d](https://github.com/rvben/vedetta/commit/f6c115d355cf29bcf9c05687586d40e8c16d0f47))
- **ui**: load settings sections concurrently ([09f68ad](https://github.com/rvben/vedetta/commit/09f68ad079a661929ce11e1f87261271038e999c))

## [0.7.4](https://github.com/rvben/vedetta/compare/v0.7.3...v0.7.4) - 2026-05-28

### Added

- **api**: track active HLS viewers per camera ([99560a0](https://github.com/rvben/vedetta/commit/99560a0e9b0dfffc2409941bdd7ff190210744ed))
- **api**: annotate /metrics with HELP/TYPE, rename event/segment gauges, expose stream client counts ([f738cdd](https://github.com/rvben/vedetta/commit/f738cdd6c4a53a8fe7fe7247fe1c223a24e253e9))
- **api**: track active MJPEG viewers per camera ([dcb0ef2](https://github.com/rvben/vedetta/commit/dcb0ef22f45882d12bd9102af19d8fd75a2618dd))
- **stream**: expose per-camera WebRTC peer counts ([26bd5b4](https://github.com/rvben/vedetta/commit/26bd5b46456761ee42699c3a154505f6ff83a3b1))
- **stream**: expose per-camera MSE client counts ([576619c](https://github.com/rvben/vedetta/commit/576619cdce797c9d5c7ee1bd149f008992bf6b8e))
- **cli**: add 'auth create-token' to mint scoped API tokens offline ([080c17c](https://github.com/rvben/vedetta/commit/080c17cf25908cb3527bc66204852a1d934cfa8f))
- **metrics**: expose Go runtime, GC, and process-RSS metrics ([ee0587d](https://github.com/rvben/vedetta/commit/ee0587dda4f11a339ab25ab8c96811de35fc2660))
- **metrics**: add platform process-RSS reader ([96fcbd6](https://github.com/rvben/vedetta/commit/96fcbd6b8cd11fb6fea85024dcc730a64b06720d))
- **storage**: surface recompression controls on the storage page ([d7a7180](https://github.com/rvben/vedetta/commit/d7a7180fcc99bb4d11ec98eb025c531147c1adbc))

### Fixed

- **storage**: keep recompression state out of the 30s breakdown cache ([bbcbc3a](https://github.com/rvben/vedetta/commit/bbcbc3ad9d81d3e89e3d572d40ac979bae90a144))

## [0.7.3](https://github.com/rvben/vedetta/compare/v0.7.2...v0.7.3) - 2026-05-27

### Added

- **api**: surface clips_recompressed in health and system partial ([80c3a2c](https://github.com/rvben/vedetta/commit/80c3a2c9da954b144e6c012de3df6e5d0df612d0))
- **recording**: expose clips_recompressed in recompression stats ([931d9e0](https://github.com/rvben/vedetta/commit/931d9e09223830c929444f821ad29d407a4dae94))
- **recording**: label recompression kind in logs ([c108133](https://github.com/rvben/vedetta/commit/c10813387cf4402105cc5c7b13437080cdb85364))
- **recording**: recompress event clips alongside segments ([6f4f1e5](https://github.com/rvben/vedetta/commit/6f4f1e58c91e64be70efb0de144119c8822bf8e7))
- **storage**: backfill legacy clip sizes and reconcile missing files ([04e4bd5](https://github.com/rvben/vedetta/commit/04e4bd5d20e3d3fca28ff95249a442b821b10672))
- **storage**: add GetClipRecompressState revalidation read ([2c4d04e](https://github.com/rvben/vedetta/commit/2c4d04ed71cf629fcf1a31e59bac8619bea49f6d))
- **storage**: add clip recompress mark/increment/reset-stuck methods ([c6be6ab](https://github.com/rvben/vedetta/commit/c6be6ab32a05c3e72da13e10d7eeb48589b9a6f2))
- **storage**: add clip recompression candidate queries ([7590757](https://github.com/rvben/vedetta/commit/7590757e59a87d322d184464207879bef373724a))
- **storage**: add SetEventClip/ClearEventClip resetting clip recompression state ([bd47611](https://github.com/rvben/vedetta/commit/bd47611e63307bcac83cfc3a93136f1c2389530c))
- **storage**: add events clip-recompression columns and v3 migration ([44370a1](https://github.com/rvben/vedetta/commit/44370a1fb94b8cc618fb778792ab1d6ff6456029))

### Fixed

- **recording**: preserve event clip mtime across recompression so retention is unaffected ([d1c2872](https://github.com/rvben/vedetta/commit/d1c287264f48e53080b405eb23a15f444e0e7abd))
- **recording**: skip to next-largest segment when largest is HLS-served ([96b0cab](https://github.com/rvben/vedetta/commit/96b0cab8a2f55e2ebac00f1d1736144aa719c9e0))

## [0.7.2](https://github.com/rvben/vedetta/compare/v0.7.1...v0.7.2) - 2026-05-27

### Added

- **config**: reject unknown keys with strict YAML decoding ([80e995c](https://github.com/rvben/vedetta/commit/80e995c64a961824a2b476d60ac66ab66f270b31))
- **tracing**: support OTLP export headers in config ([c11aa33](https://github.com/rvben/vedetta/commit/c11aa33a675b72b97d34e4ae75e6d0dccede40ba))

## [0.7.1](https://github.com/rvben/vedetta/compare/v0.7.0...v0.7.1) - 2026-05-27

### Added

- **logging**: support custom OTLP headers for log export ([9a8a478](https://github.com/rvben/vedetta/commit/9a8a4789dba06df7b5a3088179ff586bef7628a3))

## [0.7.0](https://github.com/rvben/vedetta/compare/v0.6.2...v0.7.0) - 2026-05-27

### Added

- **logging**: wire OTLP log export into startup ([7015822](https://github.com/rvben/vedetta/commit/70158222a5202f667dc0078ab5e37e6b8b39fe93))
- **config**: add logging OTLP export config block ([9f38842](https://github.com/rvben/vedetta/commit/9f38842ce6f6915f66fc7a81d444b2f3a8ece097))
- **logging**: add OTLP log exporter Init and Provider ([625c3d2](https://github.com/rvben/vedetta/commit/625c3d290f126b560ccd358b479983f1c8ae1ba5))
- **logging**: add logs OTLP endpoint/protocol resolution ([efe1f3a](https://github.com/rvben/vedetta/commit/efe1f3a43a8732c09b4ef215e466b4fcaed27884))
- **logging**: add fan-out slog handler ([af6e42b](https://github.com/rvben/vedetta/commit/af6e42bcd644aeec9b62914743df5967d28cfe8e))
- **logging**: add level-gate slog handler ([6f13d4e](https://github.com/rvben/vedetta/commit/6f13d4e8e5542e803f9ba2fa1816fda79454885f))
- **otelexport**: add shared OTLP endpoint classification ([411c1f4](https://github.com/rvben/vedetta/commit/411c1f4487510b63d11e811140c6e736675c1d68))
- **auth**: add least-privilege metrics:read scope for /metrics scraping ([243e4c5](https://github.com/rvben/vedetta/commit/243e4c5dea9f07dfa753788a0eee8ab0a512bb4c))

### Fixed

- **config**: keep logging.protocol unset so transport fallback works ([74fdef1](https://github.com/rvben/vedetta/commit/74fdef1b6b9ade56aa2e3b6517eee2711032b333))
- **config**: normalize tracing and logging protocol before validation ([da1ae0c](https://github.com/rvben/vedetta/commit/da1ae0c5c548890489762fec416ee30c13090cb2))
- **config**: validate logging.protocol like tracing ([09b2c2e](https://github.com/rvben/vedetta/commit/09b2c2e45cb91e51343e5b6acc93733b1479c7ff))
- **logging,tracing**: share rate-limited OTLP error handler across signals ([124fe71](https://github.com/rvben/vedetta/commit/124fe71450e35c04631e58634bc88b9ed4112c05))
- **logging**: tracing fallback protocol beats generic env for atomicity ([2937850](https://github.com/rvben/vedetta/commit/293785054090a112a47642ff65335fa9e14a836c))
- **logging**: reuse tracing transport atomically on endpoint fallback ([34c5945](https://github.com/rvben/vedetta/commit/34c5945576e433bba20102744011b5e7e89d37e0))
- **logging**: deep-clone grouped attrs per arm in fanout WithAttrs ([ca0c0be](https://github.com/rvben/vedetta/commit/ca0c0be8a22a640b8a5a6d55f9ee6d2975e5b1b7))
- **logging**: clone attrs per arm in fanout WithAttrs ([48cdc31](https://github.com/rvben/vedetta/commit/48cdc3105fd89a750ab4a566a73fb15e886a430c))
- **logging**: enforce level floor in levelGate.Handle for fan-out use ([01eae28](https://github.com/rvben/vedetta/commit/01eae28c31f1d75429454dc8fe3914b9f658224b))

## [0.6.2](https://github.com/rvben/vedetta/compare/v0.6.1...v0.6.2) - 2026-05-26

### Added

- **metrics**: add HTTP RED metrics (request count + latency by status class) ([e63deb5](https://github.com/rvben/vedetta/commit/e63deb5d666ac41afe3cf66110952120ad3caf6f))

### Fixed

- **mqtt**: propagate object-count and presence publish errors ([588927b](https://github.com/rvben/vedetta/commit/588927bc7ef9d6d48bc50b9e592b9b1f1693a5a7))
- **mqtt**: bound publish waits and span event-loop publishes ([46ed0cf](https://github.com/rvben/vedetta/commit/46ed0cf112820ab0436a34826296c2c9c1e35895))

## [0.6.1](https://github.com/rvben/vedetta/compare/v0.6.0...v0.6.1) - 2026-05-25

## [0.6.0](https://github.com/rvben/vedetta/compare/v0.5.4...v0.6.0) - 2026-05-25

### Added

- **metrics**: add detection-pipeline latency histograms and frame counters ([3cf3000](https://github.com/rvben/vedetta/commit/3cf30005808e0cfc08598710ed94e8f6b6657020))
- **metrics**: add per-camera RTSP reconnect counter ([45b79de](https://github.com/rvben/vedetta/commit/45b79deab32a71b91f8787b3f182c16009ed2dbd))
- **metrics**: count frames dropped to slow detection-SSE and MSE clients ([24c7d18](https://github.com/rvben/vedetta/commit/24c7d1858adb4aa9449a836260ac8fe780cf9961))
- **recording**: instrument clip.extract with attempt and stats ([41affd4](https://github.com/rvben/vedetta/commit/41affd41c485d14701220454fa8419c5bcc61622))

### Fixed

- **api**: guard server lifecycle against Start/Shutdown race ([e229305](https://github.com/rvben/vedetta/commit/e229305dd84673e3940549042928159db9888872))
- **metrics**: snapshot histogram series under a lock for scrape consistency ([f0c826a](https://github.com/rvben/vedetta/commit/f0c826ac7c2251b6399f3260faf2629b27955c02))

## [0.5.4](https://github.com/rvben/vedetta/compare/v0.5.3...v0.5.4) - 2026-05-25

### Added

- **events**: break down mqtt.publish span into encode and broker sub-spans ([17fa8fd](https://github.com/rvben/vedetta/commit/17fa8fd61defda69c3e9d5aa4f1c23ea00048e34))

## [0.5.3](https://github.com/rvben/vedetta/compare/v0.5.2...v0.5.3) - 2026-05-25

### Added

- **events**: add waitForEmit to order event-end after create publish ([efa68ac](https://github.com/rvben/vedetta/commit/efa68ac4e74d731bd1afd62ca35b2e41652b90a1))
- **events**: add emitEventArtifacts for off-loop snapshot/MQTT/push ([002370e](https://github.com/rvben/vedetta/commit/002370e8c539f6e97e0d1edbae04fc3ed4de55c1))

### Performance

- **events**: offload snapshot/MQTT/push from the event loop ([8e55664](https://github.com/rvben/vedetta/commit/8e5566488fd21ce19216a517dafddfdac27f7234))

## [0.5.2](https://github.com/rvben/vedetta/compare/v0.5.1...v0.5.2) - 2026-05-24

### Added

- **tracing**: clip.extract span via testable extractClipSpan helper ([b2575aa](https://github.com/rvben/vedetta/commit/b2575aa110c29538cb2f05d98da0d386d14b7885))
- **tracing**: event.end span parented to the stored event root ([316c94c](https://github.com/rvben/vedetta/commit/316c94ceb0e1d164cd88d5a5cebd2803880bb940))
- **tracing**: object.reid child span on the detached re-ID goroutine ([a3d962b](https://github.com/rvben/vedetta/commit/a3d962b2af5d7d3b4d0cbb35a93d72d31f29aee9))
- **tracing**: event root span with db/snapshot/mqtt children ([c2c9439](https://github.com/rvben/vedetta/commit/c2c94396e2b1678e1b7dfeefb7bd7ba79f7e3ff9))

## [0.5.1](https://github.com/rvben/vedetta/compare/v0.5.0...v0.5.1) - 2026-05-23

### Added

- wire opt-in OpenTelemetry tracing into the server lifecycle ([a4a5b5f](https://github.com/rvben/vedetta/commit/a4a5b5f32b5697ddf935ad740ecb93d10c000f01))
- **api**: otelhttp request spans gated behind tracing config ([c6cacf6](https://github.com/rvben/vedetta/commit/c6cacf65a679f62f5d010734ac6865090323f1eb))
- **tracing**: provider init, no-op fallback, bounded shutdown ([8dea325](https://github.com/rvben/vedetta/commit/8dea325eec16c3c262d698d16bfa14665e84fdd3))
- **tracing**: prefix-keyed ParentBased sampler ([72a0221](https://github.com/rvben/vedetta/commit/72a022195f99f673a3fdb6f3ab30e308ab3838f3))
- **tracing**: OTLP endpoint/env resolution and transport selection ([9c2dbd7](https://github.com/rvben/vedetta/commit/9c2dbd7b3fbfb02d102b2916cab73c2133fe021d))
- **config**: add tracing config block with defaults and validation ([24b5589](https://github.com/rvben/vedetta/commit/24b5589ec0892dc952d03ebccd1b2a67fedce888))

## [0.5.0](https://github.com/rvben/vedetta/compare/v0.4.4...v0.5.0) - 2026-05-23

### Added

- **api**: tighten CSP connect-src and add gated HSTS header ([71b8968](https://github.com/rvben/vedetta/commit/71b896812acec1e935e86f20320bfaead8cde37e))
- **auth**: require admin scope for config-mutation endpoints ([bba544a](https://github.com/rvben/vedetta/commit/bba544a2f76f103197ccf80a0f8910e1d8f46047))
- **webrtc**: make ICE servers configurable, default to none ([f47e8cf](https://github.com/rvben/vedetta/commit/f47e8cf22cccf6a767dce8f08a211f63ea91c97f))

### Fixed

- **api**: gate HSTS on actual transport, not exposure policy ([4c7bfd3](https://github.com/rvben/vedetta/commit/4c7bfd3de569a8095aaa2fde84e8bb3a79e17335))
- **stream**: cancel WebRTC stats logger on HandleOffer error paths ([6260306](https://github.com/rvben/vedetta/commit/62603066b6499d9e38a43c9da5b8d39921b97d17))
- **recording**: honor shutdown context during clip extraction ([3849695](https://github.com/rvben/vedetta/commit/3849695d30798830db19a534d9d78ba359b5d601))
- **recording**: surface DB errors when clearing deleted clip references ([bc5c453](https://github.com/rvben/vedetta/commit/bc5c453bc23e61f2f430dd5e64a8e572577b1ba0))
- **rtsp,camera**: jitter reconnect backoff to avoid thundering herd ([d231d60](https://github.com/rvben/vedetta/commit/d231d60641d7dce36893276431b2a5f404853a0e))
- **storage**: make SavePushSubscription an atomic upsert ([ba3aa34](https://github.com/rvben/vedetta/commit/ba3aa342d4e32ac0b62a12829535855aa197f1f8))
- **media**: make SnapshotConsumer.Close idempotent ([1c59a4f](https://github.com/rvben/vedetta/commit/1c59a4fc31bf7e8963c88dc27600d716783bfc00))
- **storage**: surface swallowed errors in zone lookup and token listing ([029152b](https://github.com/rvben/vedetta/commit/029152b22a7eab8a6099cfcbbea2a4a268e8e0da))
- **storage**: canonicalize object_references.created_at and storage_audit.ts ([ab2300d](https://github.com/rvben/vedetta/commit/ab2300d882279c736829e18a1adecc88348e4bf0))
- **storage**: canonicalize ordered/compared timestamp columns missed by v2 ([af9d8ff](https://github.com/rvben/vedetta/commit/af9d8ff12639050a4787c9d868c554a5db99b751))
- **storage**: tolerate concurrent legacy column backfill races ([425fa8f](https://github.com/rvben/vedetta/commit/425fa8fa3bf3abaf8fcf6011b0c065ef98af85fa))
- **recording**: treat retain_days <= 0 as unlimited instead of deleting everything ([6387b62](https://github.com/rvben/vedetta/commit/6387b620003cccce7d0a04f1b5a23ec46e86bf73))
- **mqtt**: guard broker dial via custom opener to bypass proxy SSRF gap ([78cb3e1](https://github.com/rvben/vedetta/commit/78cb3e1714d1b214400ba40df2dff60fec8bd7cf))
- **netguard**: enforce SSRF policy at dial time to close DNS-rebinding gap ([e90bbed](https://github.com/rvben/vedetta/commit/e90bbed574d5c2a12a58a139d2851dda1f00a09d))
- **api**: block link-local/metadata targets on RTSP and MQTT test endpoints ([6a67390](https://github.com/rvben/vedetta/commit/6a673903370fcf97f165dd5e21da64257acf33b5))
- **api**: scope MQTT write-only password reuse to stored broker identity ([44f76d8](https://github.com/rvben/vedetta/commit/44f76d810d9f098e371a4e15124dc693e5f8a73b))
- **api**: use stored MQTT password when testing without retyping ([fe3f0b1](https://github.com/rvben/vedetta/commit/fe3f0b1b515394ad917bdea247bab7ab995f548e))
- **api**: make camera and MQTT secrets write-only ([013f949](https://github.com/rvben/vedetta/commit/013f94955ba4dcdae5eba11a5004ac31b3049762))
- **webrtc**: drive browser ICE servers from config, not hardcoded STUN ([4a605c1](https://github.com/rvben/vedetta/commit/4a605c13b9d4069b9b454ae3489a9a21d890e1eb))
- **auth**: release per-IP slot only within its reserved window ([6dfe569](https://github.com/rvben/vedetta/commit/6dfe5699801c10209155c25c65237791cca48adf))
- **auth**: release the per-IP slot on successful auth ([e19d338](https://github.com/rvben/vedetta/commit/e19d3389397217ea6470b65d29f549caded38e79))
- **auth**: reserve aggregate per-IP slot before bcrypt verify ([4a37391](https://github.com/rvben/vedetta/commit/4a37391596a0ab01d7203028a002c9c9eba29f1b))
- **auth**: keep aggregate per-IP login throttle alongside per-account buckets ([833c36f](https://github.com/rvben/vedetta/commit/833c36fd09a9f401d0666216f6612cc21c753775))
- **auth**: scope login rate-limit per (IP, username) ([e0b7d24](https://github.com/rvben/vedetta/commit/e0b7d241bdf6494722fd95a0b914245cb5577d65))
- **api**: reject normalized // paths in login redirect sanitizer ([60491cc](https://github.com/rvben/vedetta/commit/60491cc971d1291609c9896702910a65c56d00b1))
- **api**: prevent open redirect via login next param ([28c6107](https://github.com/rvben/vedetta/commit/28c6107ef0b47ed9b573529370032ed3c24b9e45))
- **api**: add HTTP ReadTimeout to bound slow-body slowloris ([842be0c](https://github.com/rvben/vedetta/commit/842be0ce820c67e4f5b5fa1639dc5cca6ce7048d))
- **api**: sanitize remaining 500 leak paths (embedding + HTML partials) ([863dfc8](https://github.com/rvben/vedetta/commit/863dfc818bb390654cccc4a2faffdf0199d27c43))
- **api**: stop leaking internal error details in HTTP 500 responses ([5963ba3](https://github.com/rvben/vedetta/commit/5963ba3dda0608c69cf1688c28fbb84a5f690423))
- **api**: sanitize event download filename to prevent header injection ([4b78f9d](https://github.com/rvben/vedetta/commit/4b78f9d3cae470bbb0be3cb4ecb07e2f87bd2d36))
- **auth**: scan candidate hashes for a readable bcrypt cost ([edeb574](https://github.com/rvben/vedetta/commit/edeb574cbae23361f2ffff80d47317c792f369f6))
- **auth**: derive dummy hash cost from a hash value, not the live map ([75d04ab](https://github.com/rvben/vedetta/commit/75d04abdfa56d722b016afb1353356a1a4a7cb9f))
- **auth**: publish credential changes before dummy hashing ([d80b7c3](https://github.com/rvben/vedetta/commit/d80b7c34d7b1ff006f4651f773061455bf9a0eb3))
- **auth**: refresh dummy hash on user reload and lock verify reads ([3ca712c](https://github.com/rvben/vedetta/commit/3ca712cf01fd886037148b123064c3113cf42f53))
- **auth**: match dummy bcrypt hash cost to user hashes ([7b7164c](https://github.com/rvben/vedetta/commit/7b7164c2229290d99da4b04a98bb033d3bc0c026))
- **camera**: only confirm a track when its start event is enqueued ([198f472](https://github.com/rvben/vedetta/commit/198f472524fe92b5c8af1526dc8c9678b1037910))
- **auth**: rate-limit change-password by client IP, not empty bucket ([aa664c3](https://github.com/rvben/vedetta/commit/aa664c3dffbf2b4b66000d761073f12abd8c0ee8))
- **camera**: never block the detector on event/event-end sends ([236268e](https://github.com/rvben/vedetta/commit/236268e2bd14b1fcd2f97e73d62bf6a727a8d42b))
- **mqtt**: synchronize subsystems.mqttClient access to fix data race ([1f9c82b](https://github.com/rvben/vedetta/commit/1f9c82b6b57f130393e471f4888f92557c288fea))

### Performance

- **rtsp,stream**: dispatch to consumers without holding locks ([8f3805b](https://github.com/rvben/vedetta/commit/8f3805b57f5ea9861b57721eba7a81e9366d5b25))
- **rtsp**: replace WaitForVideoParams busy-poll with a notification ([87fe934](https://github.com/rvben/vedetta/commit/87fe934b7e39950fd1efed05db592ef8a50246e7))
- **storage**: drop index-defeating replace() from timestamp queries ([574112a](https://github.com/rvben/vedetta/commit/574112ad12516a3c5a0c7364f5d05cc895e62d00))
- **recording**: skip no-op writes in event media reconciliation ([6829495](https://github.com/rvben/vedetta/commit/68294957ef0be7fd0f4764e4acd506cff7bfa177))
- **auth**: compute dummy hash outside the auth mutex ([bda1330](https://github.com/rvben/vedetta/commit/bda1330ee81ab9403be7800192e1118766a9cee6))

## [0.4.4](https://github.com/rvben/vedetta/compare/v0.4.3...v0.4.4) - 2026-05-22

### Fixed

- **media**: hold OpenH264-owned buffer addresses as uintptr to avoid GC heap corruption ([f6e269e](https://github.com/rvben/vedetta/commit/f6e269e2cacaed12f598085c5713be467f80b51a))

## [0.4.3](https://github.com/rvben/vedetta/compare/v0.4.2...v0.4.3) - 2026-05-19

### Added

- **api**: redesign empty state and expose camera names on grid cards ([7e4f715](https://github.com/rvben/vedetta/commit/7e4f7152309c2fd423dc508688362c69a73b56ad))
- **api**: discovery-first Add Camera module ([79f6067](https://github.com/rvben/vedetta/commit/79f606775d29f66b97a7a8ee523e9aed8ab92a25))
- **api**: replace Add Camera modal markup with step container ([7635a1d](https://github.com/rvben/vedetta/commit/7635a1df6ffda17d238ba95109330c390d0e33a0))
- **api**: add styles for discovery-first Add Camera flow ([9d4596d](https://github.com/rvben/vedetta/commit/9d4596debb52c747a2d439ae07b5d69c2c946af8))
- **api**: expose camera discovery handlers at runtime ([8580bda](https://github.com/rvben/vedetta/commit/8580bdafa013457b9eae1d8fc94d36ef91c09043))

### Fixed

- **api**: use hyphen in stream-verified message to match design spec ([8b6d116](https://github.com/rvben/vedetta/commit/8b6d116368cc45e6e288a2e59e166083531ef896))

## [0.4.2](https://github.com/rvben/vedetta/compare/v0.4.1...v0.4.2) - 2026-05-18

### Added

- **api**: redesign storage page with per-camera daily volume ([24a1b48](https://github.com/rvben/vedetta/commit/24a1b48575d1c9b7f7f7118296a1e1a4441fce12))

### Fixed

- **storage**: parse modernc sqlite timestamps in PerDayCameraSegmentBytes ([e09ff55](https://github.com/rvben/vedetta/commit/e09ff5547f6127d9d9d8f5a6cdedf94b37a77a42))
- **api**: allow setDashboardDensity in data-action dispatcher ([7fc89ca](https://github.com/rvben/vedetta/commit/7fc89cae21fb75b7a6cde75d9fd1e3ffa2a133d6))
- **api**: make mobile dashboard stats and tile density usable ([ba92f57](https://github.com/rvben/vedetta/commit/ba92f578564125b00341da46bdda081930e29332))

## [0.4.1](https://github.com/rvben/vedetta/compare/v0.4.0...v0.4.1) - 2026-05-18

### Added

- **ui**: add pure live-cascade decision module ([4c238db](https://github.com/rvben/vedetta/commit/4c238db179738ac7bb08fd22348e5340ebe37a23))
- **stream**: carry H.264 B-frame composition offsets in fMP4 samples ([64f4779](https://github.com/rvben/vedetta/commit/64f4779e6fcd3cc2c4e8ff740f35710fe74e1cf8))
- **stream**: add stream discovery surfaces for camera consumers ([0888847](https://github.com/rvben/vedetta/commit/088884792ea5847c4bb0b90a9ae811feaf5cdefc))
- **stream**: transcode G.711 cameras to AAC for iOS HLS ([f73df66](https://github.com/rvben/vedetta/commit/f73df66fb4871c14f88af3495e7327a911463f4f))
- **web**: play native HLS on iOS, harden snapshot fallback ([464003a](https://github.com/rvben/vedetta/commit/464003aefdd67bd3128100ae8b86735e9fe99f9d))
- **api**: wire live HLS playlist, init, and segment endpoints ([68bdbde](https://github.com/rvben/vedetta/commit/68bdbdeff9b9db57e0cce89a6c01e2555fe336ce))
- **stream**: add live HLS muxer and manager ([90e2529](https://github.com/rvben/vedetta/commit/90e2529a5663c35ad2e64a9e7d0490ee99c6c30f))

### Fixed

- **media**: validate plane geometry at the cgo encoder boundary ([986d2e8](https://github.com/rvben/vedetta/commit/986d2e87a3d1d66de68a5754477c6e271ed024de))
- **detect**: correct SubImage pixel indexing in SCRFD preprocessing ([107ff60](https://github.com/rvben/vedetta/commit/107ff60d01f5fdf17cece8bfb24491b5219dbd4b))
- **media**: bound-check OpenH264 decoded planes against cgo buffer length ([23c59b9](https://github.com/rvben/vedetta/commit/23c59b9f0e342a71236991db5c4e624910d40014))
- **stream**: stabilize MSE frame pacing across fragments ([4b9b77b](https://github.com/rvben/vedetta/commit/4b9b77b4f0a981eb160955137b93e230e8a3348a))
- **ui**: grow self-heal backoff to the cap instead of resetting each cycle ([da784f5](https://github.com/rvben/vedetta/commit/da784f5bbc3d17d1296322e4edd6e7dfdc5779ea))
- **ui**: allow the live-offline Retry button to actually retry ([8faff96](https://github.com/rvben/vedetta/commit/8faff96f83d92f92b68c9798808ff9544226fe58))
- **ui**: show reconnecting state for online cameras and self-heal the cascade ([1b7c2e7](https://github.com/rvben/vedetta/commit/1b7c2e7a5f8d6bc99962e585775c1798be001ba2))
- **ui**: bound WebRTC reconnect so STUN-only cameras fall through to MJPEG ([795bebc](https://github.com/rvben/vedetta/commit/795bebc87e3729d652f8da7711175f0e49d21e18))
- **api**: forward http.Hijacker in request log middleware so WebSocket (MSE) upgrades work ([286f1e0](https://github.com/rvben/vedetta/commit/286f1e0975c42d6316e18178ef4b840df4e4644e))
- **ui**: read paginated envelope in loadZones ([cf64ac9](https://github.com/rvben/vedetta/commit/cf64ac9f5b0bcef0f447afa9a285b06fa46ba05f))
- **stream**: cascade to WebRTC when MSE WebSocket never opens ([bc8624c](https://github.com/rvben/vedetta/commit/bc8624cb704af434215670787f0695c9be5e24c9))
- **hls**: pre-warm live HLS on camera page load to beat iOS cold-start cutoff ([dbe121a](https://github.com/rvben/vedetta/commit/dbe121a9951dd3540aac8e4a3f3988754746e368))
- **recording**: self-heal transient segment-dir failure instead of bricking camera ([921e182](https://github.com/rvben/vedetta/commit/921e182a20641f25685b2fa0d4df7873f70bcd92))
- **hls**: stop iPhone snapshot cascade on suspend/resume and idle reap ([50e4ae9](https://github.com/rvben/vedetta/commit/50e4ae99016d635b6d3514f61f18041d5fb98cde))
- **recording**: bound segment-writer creation so a stalled volume doesn't wedge recording ([e07409e](https://github.com/rvben/vedetta/commit/e07409e93432f4f21a7889e4002522436f164398))
- **camera**: don't gate NVR readiness on cached-snapshot disk I/O ([fc00bae](https://github.com/rvben/vedetta/commit/fc00bae820003b275bf529b7033581cd976f6521))
- **hls**: hold cold playlist request instead of fatal 503 ([34fac3d](https://github.com/rvben/vedetta/commit/34fac3d9e83dfe7349ff12d6f2a9a83fa821d46f))
- **web**: show tapped camera snapshot as backdrop while live stream warms up ([2f4ca93](https://github.com/rvben/vedetta/commit/2f4ca934f77d34ffa287c5478aae7b656d4f78d0))
- **hls**: default iOS native HLS to the sub-stream ([8e4fe83](https://github.com/rvben/vedetta/commit/8e4fe834c2fb2ff63f0e90eef3ebdc24e74e2307))
- **web**: refresh dashboard snapshots after initial grid load ([6fdf0c9](https://github.com/rvben/vedetta/commit/6fdf0c9c7f4c05a54798166394c9db09fa487a95))
- **web**: cascade HLS quality and fall back to snapshots on iOS ([ca44d9f](https://github.com/rvben/vedetta/commit/ca44d9f40d24269649b2c032e155640ae66c053b))
- **api**: emit ETag/Cache-Control so static asset updates reach iOS ([289f261](https://github.com/rvben/vedetta/commit/289f2615859b0887515fc1336e0202a81707f556))
- **stream**: use snapshot-refresh loop for live video on iPhone Safari ([bd973a3](https://github.com/rvben/vedetta/commit/bd973a35fbf03bb847e5eb800c09f53ee274abcc))
- **stream**: drive MJPEG cutover by decoded pixels, not the load event ([9f9382c](https://github.com/rvben/vedetta/commit/9f9382c12d9808312321f77afa11a96f05a4344b))
- **stream**: eliminate iPhone black screen with platform-aware transport ([ce51231](https://github.com/rvben/vedetta/commit/ce51231583f48416f7b61d1bd860e089465022dd))
- **ui**: make event play control an accessible button ([6d45442](https://github.com/rvben/vedetta/commit/6d45442b863c9d0600d738cdd0da90e73c7a3d43))
- **api**: exempt health probes from the readiness gate ([3b448f9](https://github.com/rvben/vedetta/commit/3b448f95f27fa4dd3178351c1babdfc655497432))

### Performance

- **web**: make dashboard snapshot refresh motion-adaptive ([034b7c0](https://github.com/rvben/vedetta/commit/034b7c00c01d867866f4af180a47b231cd2055fd))
- **stream**: paint cached snapshot under a second while MJPEG warms up ([a59c020](https://github.com/rvben/vedetta/commit/a59c0200e2459604a575605cbabb15ac064e4aaa))

## [0.4.0](https://github.com/rvben/vedetta/compare/v0.3.0...v0.4.0) - 2026-05-16

### Added

- **watchdog**: add liveness watchdog and bound crash traceback ([17ec340](https://github.com/rvben/vedetta/commit/17ec340a0194cd7fb811d1e38d5af9fae7fcb615))
- **media**: recover per-packet panics in recording consumer ([48ffb31](https://github.com/rvben/vedetta/commit/48ffb318756b25f0cc16693a9ed22ab3420566ae))

### Fixed

- **rtsp**: clone gortsplib packets before async fan-out ([09355b2](https://github.com/rvben/vedetta/commit/09355b2c2c7357d45546c955e604b45247557a31))

## [0.3.0](https://github.com/rvben/vedetta/compare/v0.2.14...v0.3.0) - 2026-05-13

### Added

- **storage**: add storage-management API, UI, and serialized file-op lock ([c918733](https://github.com/rvben/vedetta/commit/c91873375bc58e51cdf0886b38ef3f8896a75773))
- **api**: link /storage.html from top + bottom navs ([9d4002a](https://github.com/rvben/vedetta/commit/9d4002a62108ae972c91b32b42695c77ec129add))
- **api**: add storage page logic ([5cdbcf1](https://github.com/rvben/vedetta/commit/5cdbcf13b7866508aae580ca750aca94caa2bf0c))
- **api**: add /storage.html scaffold ([db8ec61](https://github.com/rvben/vedetta/commit/db8ec613ae006941db741a0bedad44703a0f2a3e))
- **api**: implement POST /api/storage/cleanup and GET /api/storage/audit ([508bd94](https://github.com/rvben/vedetta/commit/508bd946e90e2644ec17839c636ea80ca64a6df4))
- **api**: implement POST /api/storage/delete with audit + lock contention handling ([8165a8d](https://github.com/rvben/vedetta/commit/8165a8d1d55ca31b9b9f4d66e346611b00eff2e7))
- **api**: implement GET /api/storage ([c68c04b](https://github.com/rvben/vedetta/commit/c68c04be61256115c555956a38da37307ec9dbe7))
- **api**: add /api/storage routes to OpenAPI schema ([2460661](https://github.com/rvben/vedetta/commit/24606616e326a706b40ebffd5cd2093711162b1a))
- **recording**: add TryRunCleanupAsync and audit helpers ([b018ac5](https://github.com/rvben/vedetta/commit/b018ac595ea2d260a100256678c1293963ca77ac))
- **recording**: implement clips, all, and free_bytes delete targets ([1a62bc7](https://github.com/rvben/vedetta/commit/1a62bc7dd6dd64cc22c374778b8dd11b766d4273))
- **recording**: implement DeleteStorage for segments target ([1828c41](https://github.com/rvben/vedetta/commit/1828c41308a3046515f535d16fc29dd0ae681544))
- **recording**: add StorageBreakdown with per-FS accounting ([812fe39](https://github.com/rvben/vedetta/commit/812fe396701303d1b27d3609d4491af99f52873b))
- **recording**: declare storage management types ([d17465b](https://github.com/rvben/vedetta/commit/d17465b9d5e096928c0b65df023137f57a2d35a0))
- **storage**: add storage_audit table for tracking manual deletions ([87dd13f](https://github.com/rvben/vedetta/commit/87dd13f555b3bdb44cae3ac5159ef1fa980fdbcf))
- **recording**: add SaveEventSnapshot serialized via segmentOpMu ([6738852](https://github.com/rvben/vedetta/commit/673885240055a45e5664def64758dd973c167ee8))
- **storage**: add clip query helpers with COALESCE for nullable end_time ([20d9a46](https://github.com/rvben/vedetta/commit/20d9a4670f8d93af34da9314b733a6bcec707da1))
- **storage**: add segment query helpers for scoped deletion ([487d88c](https://github.com/rvben/vedetta/commit/487d88c01b521fca379dd310a92f559fd96e25e4))
- **recording**: add CurrentSegmentPaths exposing active writers ([7845c85](https://github.com/rvben/vedetta/commit/7845c855310f38757061e4671c2ce87d62035e83))
- **media**: expose Camera() and CurrentSegmentPath() on RecordingConsumer ([943c436](https://github.com/rvben/vedetta/commit/943c436e0508244298ecd010076a6f797f64dc96))

### Fixed

- **recording**: propagate open-segment protection in target=all deletes ([c981bf1](https://github.com/rvben/vedetta/commit/c981bf12dfa973730c1e0062d8f1b18f09420a21))

## [0.2.14](https://github.com/rvben/vedetta/compare/v0.2.13...v0.2.14) - 2026-05-11

### Fixed

- **webrtc**: keep m=audio in BUNDLE so ICE candidates land on an active m-line ([5b1cc1b](https://github.com/rvben/vedetta/commit/5b1cc1b0b79e5ab61fbb6f10649954892e07d7c7))

## [0.2.13](https://github.com/rvben/vedetta/compare/v0.2.12...v0.2.13) - 2026-05-11

### Fixed

- **webrtc**: cap answer level_idc at 3.1 so Chrome can allocate decoder ([44152d6](https://github.com/rvben/vedetta/commit/44152d647ad287db7af2797570e39d37b4c1791d))

## [0.2.12](https://github.com/rvben/vedetta/compare/v0.2.11...v0.2.12) - 2026-05-11

### Fixed

- **webrtc**: sniff in-band SPS/PPS so cameras without sprop-parameter-sets negotiate the right profile ([2ad06b0](https://github.com/rvben/vedetta/commit/2ad06b006a823d167d8b56e7426f50068042cc94))

## [0.2.11](https://github.com/rvben/vedetta/compare/v0.2.10...v0.2.11) - 2026-05-11

### Fixed

- **webrtc**: clear marker bit on SPS/PPS so Chrome assembles full access unit ([117eb82](https://github.com/rvben/vedetta/commit/117eb82fd5c3793953cec8b591ba3db01717ca4e))

## [0.2.10](https://github.com/rvben/vedetta/compare/v0.2.9...v0.2.10) - 2026-05-11

### Fixed

- **webrtc**: default to sub-stream so Chrome can decode ([f482025](https://github.com/rvben/vedetta/commit/f482025315850845c8b3c9973ca3bdf05da46ca3))

## [0.2.9](https://github.com/rvben/vedetta/compare/v0.2.8...v0.2.9) - 2026-05-11

### Fixed

- **webrtc**: advertise rtcp-fb in answer SDP so Chrome decoder commits ([38fc49b](https://github.com/rvben/vedetta/commit/38fc49b568f74780f66fcb74daf8da66e661bf1d))

## [0.2.8](https://github.com/rvben/vedetta/compare/v0.2.7...v0.2.8) - 2026-05-11

### Fixed

- **webrtc**: rewrite answer profile-level-id to match camera bitstream ([9281a60](https://github.com/rvben/vedetta/commit/9281a6016e733c6706491d0d993d2385ca8cf40b))

## [0.2.7](https://github.com/rvben/vedetta/compare/v0.2.6...v0.2.7) - 2026-05-11

### Fixed

- **webrtc**: refragment oversized FU-A and disable NACK responder ([7a182ef](https://github.com/rvben/vedetta/commit/7a182efc2dcaab98f1ac3d35d31f7cf06d2f7b04))

## [0.2.6](https://github.com/rvben/vedetta/compare/v0.2.5...v0.2.6) - 2026-05-11

### Fixed

- **camera**: derive Online from frame freshness, not raw RTSP Connected() ([2116259](https://github.com/rvben/vedetta/commit/21162590f488cc646500260fc7fcbb34adcbae7d))

## [0.2.5](https://github.com/rvben/vedetta/compare/v0.2.4...v0.2.5) - 2026-05-11

### Fixed

- **api**: snapshot endpoint serves live frames with no-cache headers ([3816adc](https://github.com/rvben/vedetta/commit/3816adc46ef662d86aac15732fd5249b809a1c4d))

## [0.2.4](https://github.com/rvben/vedetta/compare/v0.2.3...v0.2.4) - 2026-05-08

### Added

- **stream**: allow ?quality=low to route MSE to the detect substream ([07af2dc](https://github.com/rvben/vedetta/commit/07af2dc06aae0b6458dc3b00d8603b39d64bf8d8))
- **web**: clamp name popover and show click-to-start on autoplay block ([b4d7970](https://github.com/rvben/vedetta/commit/b4d79702f3a69df6e922e6f9655428678078d3a6))
- **api**: expose source_fps in camera detail response ([309ea14](https://github.com/rvben/vedetta/commit/309ea14b452e0f35b8a8c335d786ba2e0426fb23))

### Performance

- **stream**: halve MSE fragment cadence and normalize sample durations ([5273bd7](https://github.com/rvben/vedetta/commit/5273bd7c45667be2607bfbdafb72fa9abad7d8cd))

## [0.2.3](https://github.com/rvben/vedetta/compare/v0.2.2...v0.2.3) - 2026-05-08

### Fixed

- **web**: drift-correct MSE playback to smooth out live preview ([d739707](https://github.com/rvben/vedetta/commit/d7397073526d3ec871cf44f43ce08dec05a89997))

## [0.2.2](https://github.com/rvben/vedetta/compare/v0.2.1...v0.2.2) - 2026-05-08

### Added

- **web**: click a tracked object on the live view to name it ([1c3e3e0](https://github.com/rvben/vedetta/commit/1c3e3e09c6e60463f8375ff95ab9df2723ce1ce7))
- **api**: add POST /api/cameras/{name}/objects to name a live track ([8c1dcd4](https://github.com/rvben/vedetta/commit/8c1dcd4484fa7f18e96ac64e1ebad511ce249484))
- **main**: push matched object names back to the camera overlay ([b613eed](https://github.com/rvben/vedetta/commit/b613eed4ce3e7e55a589f48fbf6cca1e081b1932))
- **camera**: track per-object display names and expose live frame ([27c05fa](https://github.com/rvben/vedetta/commit/27c05fa94693ca3b16b21f5ca83bb928253fff5e))

### Fixed

- **stream**: batch fMP4 fragments and stabilize live-edge auto-seek ([6c6af5d](https://github.com/rvben/vedetta/commit/6c6af5d057eeb7eafb31e4f3cec76bcb59fda97a))
- **camera**: age tracks every frame so events resume after quiet periods ([e340981](https://github.com/rvben/vedetta/commit/e34098190c7e6aafdd3549f89a3712a358fab887))
- **detect**: preserve stationary tracks across motion-gated quiet periods ([3447041](https://github.com/rvben/vedetta/commit/3447041d4123a8292e80b2a342a9dac520f3e1e6))
- **media**: rewrite fMP4 trim/concat to handle multi-track moofs ([668c025](https://github.com/rvben/vedetta/commit/668c025be1a549e13ef228acea929120860ee955))

## [0.2.1](https://github.com/rvben/vedetta/compare/v0.2.0...v0.2.1) - 2026-05-02

### Added

- **web**: pick a tracked-object thumbnail from sightings or references ([e3d7892](https://github.com/rvben/vedetta/commit/e3d7892a7f0b91d811ca1c5ae6b96115490227bd))
- **web**: redesigned tracked objects page ([1d0064a](https://github.com/rvben/vedetta/commit/1d0064a8fdbb7c495461660514dcf4b565c3f013))
- **web**: mask RTSP credentials in camera settings with reveal toggle ([a78eec4](https://github.com/rvben/vedetta/commit/a78eec4a4c1d9df2b627aec087b47d792849d9e4))
- **web**: camera page live view UX improvements ([b473ff6](https://github.com/rvben/vedetta/commit/b473ff62ff3c7b5729bb1480f25320fc904a942f))
- **web**: add tile-density selector to dashboard ([c2c3f11](https://github.com/rvben/vedetta/commit/c2c3f1120c972c3c2fafb6669c3cedec461bc994))
- **web**: auto-fill camera grid layout ([f309a25](https://github.com/rvben/vedetta/commit/f309a25cefb75a4552f82b1bf6e39cc5e11b8f09))
- **web**: cross-cutting UX improvements (W2.4) ([ad60c86](https://github.com/rvben/vedetta/commit/ad60c86344d96beb5749f1db537c3693a4f78032))
- **web**: fix event-card badge legibility and add badge legend ([17991ee](https://github.com/rvben/vedetta/commit/17991eeec5d548512ca33abe01f7de09f9278cc0))
- **web**: replace cryptic identity codes with readable labels on event tiles ([b5d5256](https://github.com/rvben/vedetta/commit/b5d525677086d40c1675b891487f9a8481018448))
- **web**: eager-load camera snapshots on dashboard tiles ([953baf7](https://github.com/rvben/vedetta/commit/953baf78675b02869e9d1fe029a3b0d3b23ddb53))
- **web**: enrich PWA manifest with id, description, screenshots ([8a787c5](https://github.com/rvben/vedetta/commit/8a787c5aab66ac9d69dbb0916b54afd6a093bae8))
- **web**: add PWA chrome to login page ([6769c44](https://github.com/rvben/vedetta/commit/6769c4458364d78298e70704b3b81f60ef6be085))
- **api**: redirect extensionless paths and serve app-shell 404 ([6a32fb5](https://github.com/rvben/vedetta/commit/6a32fb575177c7df219024457bef28d0edb08d74))
- **web**: add sticky jump nav to settings page ([1dd214c](https://github.com/rvben/vedetta/commit/1dd214c7ccbc9459bb77427168e8ff54e62c1782))
- **web**: bump mobile touch targets and landscape camera layout ([9242bc1](https://github.com/rvben/vedetta/commit/9242bc1a7efa07c2df5bc30c11860d48b8823151))
- **web**: live bounding-box overlay on camera view ([b4d5b2e](https://github.com/rvben/vedetta/commit/b4d5b2e183a93cd1eec087a10beda59f859dd188))
- **web**: RTSP test-connection button in camera forms ([f01aca0](https://github.com/rvben/vedetta/commit/f01aca0295ec9563660bb6f10892b0eb2175794d))
- **web**: UI/UX pass across dashboard, streaming, mobile, and PWA ([3138f9e](https://github.com/rvben/vedetta/commit/3138f9e76cebc1e2c17e19cdcb916d62cb2d78d4))

### Fixed

- **mqtt**: assign client before connect to avoid OnConnect race ([de52000](https://github.com/rvben/vedetta/commit/de520008c7b7b19486b11a1e5987e462499a89e7))
- **web**: auto-regenerate missing tracked-object crops from recent sightings ([55848ca](https://github.com/rvben/vedetta/commit/55848caea423012d7924085b716f064148d77530))
- **web**: tracked-object thumbnails fall back when crop file missing ([b0fa986](https://github.com/rvben/vedetta/commit/b0fa986a54dbbf0ae4264c6c44ac0c9923ea3e15))
- **web**: camera events badge shows true total via X-Total-Count ([695f469](https://github.com/rvben/vedetta/commit/695f4695422f1bb8fb27169bfbcede6d70753264))
- **web**: cap camera-page events at 24 with View all link ([114254e](https://github.com/rvben/vedetta/commit/114254ea6bfc1baf825f482717d3a6ae59190647))
- **web**: proceed optimistically on non-404 camera validation errors ([fbbfbaa](https://github.com/rvben/vedetta/commit/fbbfbaa3cfdb6e8ebeab196524626232c83be428))
- **web**: prevent event clip player from collapsing before metadata loads ([9f8855f](https://github.com/rvben/vedetta/commit/9f8855f52917e7973d712b81a97ef61c8e051e53))
- **web**: move notifications card styles out of body innerHTML ([8fe4456](https://github.com/rvben/vedetta/commit/8fe44562c891afc693597d308d629872dcf1d3e1))

## [0.2.0](https://github.com/rvben/vedetta/compare/v0.1.0...v0.2.0) - 2026-04-19

### Added

- **events**: fall back to local disk for snapshots when primary volume is full ([b94761e](https://github.com/rvben/vedetta/commit/b94761e2d86e19cc3a18fa91e75272dfe7d462f6))
- **mqtt**: publish disk status and recording-paused sensors with HA discovery ([5da2bc1](https://github.com/rvben/vedetta/commit/5da2bc1872ee2ed27845c3184ef72a9f2c60b291))
- **recording**: configurable recompress interval and size-priority selection ([c82f956](https://github.com/rvben/vedetta/commit/c82f95664143b49ae46dffdfd924c47c560895c5))
- **recording**: support per-camera retain_days override ([2468cff](https://github.com/rvben/vedetta/commit/2468cff818846c70788a779dceac4f507fcfc99f))
- **recording**: add floor-breaking emergency cleanup to prevent silent recording pause ([c1dd3a3](https://github.com/rvben/vedetta/commit/c1dd3a3539c544e6c20be9fa6406f96b62412c4c))
- **media**: make disk-free threshold configurable and dynamic ([9f07611](https://github.com/rvben/vedetta/commit/9f07611407d773190841d5bd97923cc8bc32a2e0))
- **storage**: add queries for emergency cleanup floor and size-ordered recompress candidates ([f084557](https://github.com/rvben/vedetta/commit/f084557e7f59d96d7afab95d8f0b0715463e7844))
- **config**: add min_disk_free, urgent_cleanup, tiered_storage interval/priority, per-camera retain_days ([0708cd4](https://github.com/rvben/vedetta/commit/0708cd4c27fa1ddc676c3638ee32f6ea244e11ea))
- **config**: add notifications.vapid_subscriber config field ([b0348c4](https://github.com/rvben/vedetta/commit/b0348c4cbbae451d0f47370d72393ca4977b935e))
- **notify**: derive friendly camera names for notification titles ([ff19099](https://github.com/rvben/vedetta/commit/ff190992c48e8c20c32aa96fcd02b3e09666f3d7))
- **api**: add public GET /api/push/snapshot/{id} handler ([3230ecd](https://github.com/rvben/vedetta/commit/3230ecd3983415535fc3f489da8e92d8b59cf9f8))
- **notify**: use signed URLs in push payload image field ([32d64cd](https://github.com/rvben/vedetta/commit/32d64cd33c0608941a7dbadc9dd12c207a41d4e2))
- **notify**: add HMAC-signed snapshot URL signer ([63145d5](https://github.com/rvben/vedetta/commit/63145d5dd5d47ca58955cc8e792cf8d57e5a39ca))
- **ui**: add Notifications section with Enable, prefs matrix, devices list ([669c985](https://github.com/rvben/vedetta/commit/669c985424ce20ebfd7be5d35a7a411a7220e24e))
- **ui**: register service worker, install hint, Remember-me promotion ([d48d7d5](https://github.com/rvben/vedetta/commit/d48d7d56e94d090df437ec5a239109f75cf712c6))
- **ui**: add PWA manifest link to every HTML page ([c24689c](https://github.com/rvben/vedetta/commit/c24689cee433f53da39ff5b4a9551758b5425913))
- **ui**: add PWA manifest and service worker ([4b41233](https://github.com/rvben/vedetta/commit/4b41233928e3064f4eaf2545ec03ef3c832f7324))
- **ui**: add PWA app icons ([a6ae5ff](https://github.com/rvben/vedetta/commit/a6ae5ff9cdbfcbf7d0a31647523aa4ca399c1113))
- **api**: expose notify metrics through /metrics ([38e1d44](https://github.com/rvben/vedetta/commit/38e1d4469dda047306d7136f4faba164057a0058))
- **vedetta**: enqueue events to push dispatcher after snapshot save ([c2c12fd](https://github.com/rvben/vedetta/commit/c2c12fda2211dd381c3f0b9d1783ab4f7778aebc))
- **vedetta**: instantiate notification dispatcher at startup ([fa3f108](https://github.com/rvben/vedetta/commit/fa3f108bf2266e23d77343923e211f0937785f2c))
- **api**: register /api/push/* routes on server mux ([8199925](https://github.com/rvben/vedetta/commit/81999258d4602664d6f4711559dfccc4690936e3))
- **api**: add push subscription, prefs, and test handlers ([5a06298](https://github.com/rvben/vedetta/commit/5a0629849b58fa9677708b7379bbb8ed2f1c8e0f))
- **notify**: add WebPushSender production adapter ([e8e10c7](https://github.com/rvben/vedetta/commit/e8e10c710fdc3e68106adedc940e61b2ecbd10e3))
- **notify**: scaffold NotificationDispatcher with Store interface ([3c7ded0](https://github.com/rvben/vedetta/commit/3c7ded0186a79b6c5e5ce71957362764ab984a5f))
- **notify**: add lock-free metrics counters ([318e5d4](https://github.com/rvben/vedetta/commit/318e5d4b4d04f624da02cf2630e7881b47e72eed))
- **notify**: add push payload builder ([c6ee1c8](https://github.com/rvben/vedetta/commit/c6ee1c86ba7b961816e201dad21896f9797c2216))
- **notify**: add CooldownCache with injectable clock ([00853f8](https://github.com/rvben/vedetta/commit/00853f83f94fe60a7d7ba5f0e3079388e66548f5))
- **notify**: add subscription endpoint and key validation ([6c98cd8](https://github.com/rvben/vedetta/commit/6c98cd88389227ec1f27e8791575b3d39a4eb374))
- **notify**: add VAPID keypair load/generate with fail-closed policy ([164f43d](https://github.com/rvben/vedetta/commit/164f43de98ef965a68f869e56a8aba89c412a67e))
- **storage**: add notification_prefs CRUD with default-enabled semantics ([6fd3b7a](https://github.com/rvben/vedetta/commit/6fd3b7a2a4dac2a2225681e055c7944d931ed379))
- **storage**: add push_subscriptions CRUD ([8fcf243](https://github.com/rvben/vedetta/commit/8fcf2431c3ab36ffd959d03ce0307301987ce61f))
- **storage**: add push_subscriptions and notification_prefs tables ([ebe2ed4](https://github.com/rvben/vedetta/commit/ebe2ed45fbf55586f8f498cafbc570c0247b0c03))
- **storage**: add steady-state and linear projection to StorageStats ([eae759f](https://github.com/rvben/vedetta/commit/eae759f67bf76fe8db98e33c46576209f3add031))
- **codecs**: auto-install OpenH264 on startup when missing ([843f123](https://github.com/rvben/vedetta/commit/843f12327a66a8cc82826937b79886d40f10a84c))
- **health**: expose detection subsystem status in /api/health ([4d14796](https://github.com/rvben/vedetta/commit/4d14796699b044567d3d1bdb0c0f94ccde1bde30))
- **ui**: add stop/start toggle on dashboard camera cards ([10a42ff](https://github.com/rvben/vedetta/commit/10a42ffca4fb79246e0bf7f1d9555c79a2c23800))
- **mqtt**: publish 'stopped' status for stopped cameras ([4b58218](https://github.com/rvben/vedetta/commit/4b5821886126c5c0b1e901f955415f2db9b9110a))
- **api**: add stop/start camera endpoints with OpenAPI spec ([22879cd](https://github.com/rvben/vedetta/commit/22879cdbb5d9b32ee1be5e0cbd9f31e45cc12fcb))
- skip stopped cameras on startup ([608dcd6](https://github.com/rvben/vedetta/commit/608dcd6161445a5066fc1628bd1572eeec056879))
- **recording**: per-camera stop/start recording ([6e66f0d](https://github.com/rvben/vedetta/commit/6e66f0d4d03d287bc8dd2be0a2f63cdf9c8b5071))
- **camera**: per-camera context with StopCamera/StartCamera/IsStopped ([75a809e](https://github.com/rvben/vedetta/commit/75a809e27bb1c49576264ba867654feb57613545))
- **storage**: add camera stopped state persistence via kv_store ([7fc741c](https://github.com/rvben/vedetta/commit/7fc741c5608661e94f665a9e6cd2655092b6a243))
- **mqtt**: publish object counts and event end messages ([90417ff](https://github.com/rvben/vedetta/commit/90417ff2820527f41375fda8a9eb92dff44703f4))
- **mqtt**: add PublishObjectCount for per-camera per-label object counts ([27571d0](https://github.com/rvben/vedetta/commit/27571d059616129d400186208d9883553cd43d33))
- **ui**: add camera management page with CRUD operations ([bdfe140](https://github.com/rvben/vedetta/commit/bdfe140628c3c90d14d8a09b462f2046d7cce042))
- **ui**: add recording, detection, and password cards to settings page ([2e5b971](https://github.com/rvben/vedetta/commit/2e5b9715ee1d4120e4d9ce2a838f2e47f6eaf86b))
- **api**: add camera management CRUD endpoints ([f115070](https://github.com/rvben/vedetta/commit/f1150709e97f7b873b15f49989bf48735713391c))
- **api**: add password change and auth info endpoints ([771585a](https://github.com/rvben/vedetta/commit/771585a81d2f0e5e2213dfd2d2b2918ffd79fde6))
- **api**: add recording and detection settings endpoints with hot-reload ([c09c3a0](https://github.com/rvben/vedetta/commit/c09c3a0c4ec1efbd927aed769066eb41ee5ae04b))
- **api**: wire detector and recording config into server ([527426e](https://github.com/rvben/vedetta/commit/527426e39132ddbc49dbb029a6e9af5bc22833fc))
- **config**: add camera update/remove and auth password config writers ([e13856a](https://github.com/rvben/vedetta/commit/e13856abe16ee7f735eb5d9d479817917691bc31))
- **detect**: add SetScoreThreshold and SetLabels for hot-reload ([df1fee3](https://github.com/rvben/vedetta/commit/df1fee3fe70c3a55a5b154efdde3b19d8263bf4b))
- **config**: add UpdateRecording and UpdateDetect config writers ([027cb30](https://github.com/rvben/vedetta/commit/027cb30cb10b28fa1c1147a45cbe774f59b355bf))
- **ui**: add Settings link to navigation across all pages ([f02327e](https://github.com/rvben/vedetta/commit/f02327e21848571e0943a64751ff6be99cca53f2))
- **ui**: add settings page with MQTT config and update checker UI ([0cf9ceb](https://github.com/rvben/vedetta/commit/0cf9ceb947aaccd67e36a302ec2422a64ee8d2b8))
- **api**: show update badge on system page when new version available ([dd76387](https://github.com/rvben/vedetta/commit/dd76387ec29f312be38d11c5a4a1af416dfe2d0c))
- **api**: add settings endpoints for MQTT config and update checking ([d43727f](https://github.com/rvben/vedetta/commit/d43727fcf6e9e8eec2701750a8189bb5f42a09e2))
- wire update checker into startup and server ([f709ab7](https://github.com/rvben/vedetta/commit/f709ab7fdad6a94195aad53e19cb4ba2a329896f))
- **config**: add UpdateMQTT and UpdateUpdates for live config writes ([f272043](https://github.com/rvben/vedetta/commit/f2720431b36ed09218d091bd9e745bf158866fad))
- **mqtt**: add mDNS broker discovery via zeroconf ([9946f33](https://github.com/rvben/vedetta/commit/9946f3340f369191cb893280cbb48c95c79cfc42))
- **update**: add GitHub release checker with semver comparison ([d7aec4c](https://github.com/rvben/vedetta/commit/d7aec4c003fbd4d2a7f9ad4d51a32b0c7eac8df7))
- **config**: add updates section for update checker settings ([6f94eca](https://github.com/rvben/vedetta/commit/6f94eca90085d1580c42bc0c9bc8fb2d29beabea))
- **storage**: add kv_store table for persistent settings ([4fbae12](https://github.com/rvben/vedetta/commit/4fbae1207ef4f24743d47d437af1e5b60b2a80fc))
- **ui**: harden frontend with action whitelisting and setup token flow ([96c91ad](https://github.com/rvben/vedetta/commit/96c91add1511cf02af5e48a9012e805e4a27a717))
- **api**: add setup token security, body limits, CSP headers, and version embedding ([641199d](https://github.com/rvben/vedetta/commit/641199dd3672d9edad6373d35e9f50f99583ba70))
- add config validation, auth token scoping, and recording improvements ([f566525](https://github.com/rvben/vedetta/commit/f566525cd3ffe01a22e97829787b7247dd60e239))
- **api**: wire ServerInterface for compile-time API contract enforcement ([95b7680](https://github.com/rvben/vedetta/commit/95b7680c5b2e39ba431dc969060b536e76fcb55c))
- **api**: add GET /api/tokens endpoint for listing API tokens ([f556396](https://github.com/rvben/vedetta/commit/f556396165144cdabb142db014c04d811e9d1a54))
- **api**: add object and streaming endpoints to OpenAPI spec ([4fd8236](https://github.com/rvben/vedetta/commit/4fd82367e1d23c851a3d2cd2263e154dbbe6693c))
- **api**: add people and face endpoints to OpenAPI spec ([d44bd60](https://github.com/rvben/vedetta/commit/d44bd60570cba3e7c22b1c36d70c7d1e6406f020))
- **api**: add recording endpoints to OpenAPI spec, expose segment IDs ([5248938](https://github.com/rvben/vedetta/commit/5248938f40d77061544afb56e8ec36506f5a517a))
- **api**: add event endpoints to OpenAPI spec, add since filter and list envelope ([7e6e8f7](https://github.com/rvben/vedetta/commit/7e6e8f7f6d1e1c5bbf3721b5e21028e0a97b1ae3))
- **api**: add camera endpoints to OpenAPI spec, add GET /api/cameras/{name} ([f06576e](https://github.com/rvben/vedetta/commit/f06576e7b2311ab7dacf026adef8bf0364049d1e))
- **api**: add auth endpoints to OpenAPI spec with contract tests ([23d9c5a](https://github.com/rvben/vedetta/commit/23d9c5ae0ee618a38f5a14c79a8ce23ff511ef44))
- **api**: serve OpenAPI spec at /api/openapi.json with contract test harness ([e10bf20](https://github.com/rvben/vedetta/commit/e10bf20e2c6f72d6c77b51fe0a1f2396e54eeab4))
- **api**: add OpenAPI 3.1 spec skeleton with health endpoints ([412d8b5](https://github.com/rvben/vedetta/commit/412d8b5ca3fde7c823e1b49e7ef1263c9a0a80d9))
- **ui**: improve account modal for proxy and session auth ([2f5830f](https://github.com/rvben/vedetta/commit/2f5830ff238c1719263ec15edaa095ce246bf71a))
- **ui**: hide change password form for proxy-authenticated users ([5367ccf](https://github.com/rvben/vedetta/commit/5367ccf1975bd4a3d366378e594c345532c11082))
- **api**: redirect already-authenticated users away from login page ([2992b21](https://github.com/rvben/vedetta/commit/2992b2178a5fa477db21c144f521fbcd769ede6d))
- **auth**: add debug logging for proxy authentication ([8a335c4](https://github.com/rvben/vedetta/commit/8a335c4ed7b4ffd9459ee40a31aaf5b64d78f304))
- **auth**: add reverse proxy header authentication ([6688898](https://github.com/rvben/vedetta/commit/6688898ff1a2fde3a397ebeeee92b1c42a6db449))
- **config**: add auth.proxy.header config for reverse proxy authentication ([a105e78](https://github.com/rvben/vedetta/commit/a105e783dda0b2d1b345a3039191aec6f2af0f6c))
- **recording**: add manual recompression trigger ([70367a3](https://github.com/rvben/vedetta/commit/70367a34a50772e204ff8b0141e680f80831a513))
- **recording**: expose recompression runtime stats (last_run, segments, bytes_reclaimed) ([030b5f9](https://github.com/rvben/vedetta/commit/030b5f9fa0e5f3f61584cae8f6feba911aa07e4f))
- **recording**: clean stale .tmp files from interrupted recompression on startup ([6fa80a7](https://github.com/rvben/vedetta/commit/6fa80a70755f2f56648983bdc817ee8e63a0039b))
- **recording**: wire up tiered storage recompressor and expose stats ([14291bf](https://github.com/rvben/vedetta/commit/14291bfc8ec10f2f0051c5d412e70761de48e1c6))
- **recording**: add tiered storage recompression job ([20d7019](https://github.com/rvben/vedetta/commit/20d7019ccb296113ba2bf7ee8a9d434c0f2d0636))
- **media**: implement TranscodeSegment for tiered storage recompression ([529763b](https://github.com/rvben/vedetta/commit/529763bc162bdc0b98b1fab9eebae728eb87999c))
- **media**: add resolution check and source resolution reader for transcoder ([de97cbd](https://github.com/rvben/vedetta/commit/de97cbda69f375fd94bc225e46a1b5180d0887a6))
- **media**: add YCbCr scaler for tiered storage transcoding ([341a7e9](https://github.com/rvben/vedetta/commit/341a7e90a074689ddb98f2039d8bcddd0f3cc0f1))
- **media**: track HLS segment paths in use for recompression safety ([a395a6d](https://github.com/rvben/vedetta/commit/a395a6de09ce890a3b8d36b31a54dc6dd81206d6))
- **config**: add TieredStorageConfig with per-camera overrides and schedule parsing ([6d0d5eb](https://github.com/rvben/vedetta/commit/6d0d5eb9b317b0872aa4ec5b8f1eb0f399a94ecb))
- **storage**: add recompression tracking columns to segments ([e3ea738](https://github.com/rvben/vedetta/commit/e3ea738a31f01690d67c3665523e1d9dc246a9e2))
- server-side re-segmenting for HLS playback ([407540b](https://github.com/rvben/vedetta/commit/407540b3091ff0b9a70d11f48181b76dcff3eb97))
- HLS playback for recorded video ([b1c9c6a](https://github.com/rvben/vedetta/commit/b1c9c6a989803b3a624aac7d66b2162bcc637db6))
- **ui**: snap to event start time when clicking event bars on timeline ([6ec2935](https://github.com/rvben/vedetta/commit/6ec29352be716ca415f1e23b1c2f1d9f1d2810bf))
- **ui**: render waveform timeline with motion activity data ([69cc05b](https://github.com/rvben/vedetta/commit/69cc05bc6b4430c915877254688caae12e2d25e0))
- **ui**: add canvas element and CSS for waveform timeline ([a9ca55f](https://github.com/rvben/vedetta/commit/a9ca55f1402c06f5fcb40b6cb144ce9367dbad9d))
- **api**: add motion activity and event end_time to timeline response ([bf3ef76](https://github.com/rvben/vedetta/commit/bf3ef76a97fd919aa94ae01ee493a6f1cbbbfe61))
- wire motion activity channel from cameras to DB ([2755e56](https://github.com/rvben/vedetta/commit/2755e566064893e860b3d68171ed699429b07a5a))
- **recording**: add motion activity retention cleanup ([3d779f4](https://github.com/rvben/vedetta/commit/3d779f4c87729518cd7ea46b4925824c71c8186e))
- **camera**: add per-minute motion activity accumulation ([42435b8](https://github.com/rvben/vedetta/commit/42435b82a64d4344fe5a0ea440d4387d25187782))
- **storage**: add motion_activity table and methods ([b377672](https://github.com/rvben/vedetta/commit/b3776724e59ce6bf5257e5614662f26fe167b88e))
- **detect**: expose frame coverage from motion detector ([338d5d7](https://github.com/rvben/vedetta/commit/338d5d7e6dcf629d730f0438a625efa6dac90ccd))
- **ui**: YouTube-style video control bar overlay ([92d18ee](https://github.com/rvben/vedetta/commit/92d18ee7ebc91b2ec221077f2dc3562451d77e55))
- **ui**: click video to pause/play with centered indicator ([63354cc](https://github.com/rvben/vedetta/commit/63354ccc4d120ebcff28e35955359f3ec65810e2))
- **ui**: add pause/play button to video overlay ([1d4b27c](https://github.com/rvben/vedetta/commit/1d4b27cf8cc155fb8ca275794994b67a45bec627))
- **ui**: hide stream toolbar, show only during playback ([4182f38](https://github.com/rvben/vedetta/commit/4182f38f00cadec8508c611e495b8384d4b7d303))
- **ui**: move mute/PiP/fullscreen to video hover overlay ([521f25f](https://github.com/rvben/vedetta/commit/521f25fc9661b97cfd5a25ba2bd19c13b189d347))
- **ptz**: add press-and-hold controls and keyboard shortcuts ([76363c2](https://github.com/rvben/vedetta/commit/76363c213584e774cfc05470af6224b934eff6a8))
- **ptz**: probe cameras for PTZ support at startup ([599b69d](https://github.com/rvben/vedetta/commit/599b69d8e16e2d6fce46c7d993ae121dfe410bf5))
- **ptz**: add D-pad and zoom controls UI ([89fc9e1](https://github.com/rvben/vedetta/commit/89fc9e1e1ec89f66886d6641ad4a783d1e62cc60))
- **ptz**: add PTZ API endpoint and camera status field ([3401881](https://github.com/rvben/vedetta/commit/3401881090f8bc140627367e94ff273cf85c3a0e))
- **ptz**: ContinuousMove and Stop SOAP commands ([eb1b920](https://github.com/rvben/vedetta/commit/eb1b9204132c74dc184fc17b80b95a32c60db252))
- **ptz**: ONVIF capability detection with auth fallback ([eaf2f37](https://github.com/rvben/vedetta/commit/eaf2f3716cd5054766ae980a99724eb746036d5f))
- **ptz**: add ONVIF SOAP helpers and WS-Security auth ([1f6748c](https://github.com/rvben/vedetta/commit/1f6748c2aba3c91ebaf6f7454b15f14c1fac86bf))
- **auth**: password change and remember-me sessions ([6e4eabe](https://github.com/rvben/vedetta/commit/6e4eabeafc81b5cdc4dff9a3f026a9200e809e83))
- **auth**: add remember-me with extended session TTL ([e5ed8b7](https://github.com/rvben/vedetta/commit/e5ed8b712f9344f13be496540297eb730cdf6641))
- **auth**: add change password endpoint ([18ff115](https://github.com/rvben/vedetta/commit/18ff115297ce949a4aeae1421fa42b1c03ebd827))
- web-based onboarding flow ([7081a33](https://github.com/rvben/vedetta/commit/7081a336d540c482d52e5d102878c56c09c7b10c))
- **onboarding**: add camera thumbnails and editable names during discovery ([fdb2372](https://github.com/rvben/vedetta/commit/fdb237218c7bd13be51108f52946b95f2dd3f0c1))
- **ui**: empty dashboard state with discover and add-manual CTAs ([7204e7f](https://github.com/rvben/vedetta/commit/7204e7f453fb1a8528814487c91a8955c12608af))
- **ui**: add onboarding setup page with account creation and camera discovery ([2e1b400](https://github.com/rvben/vedetta/commit/2e1b4001d67e025706e2e830edd189f8a4621224))
- **camera**: add hot-add support to camera manager ([eec8462](https://github.com/rvben/vedetta/commit/eec84621a448157cb10012d44ec1b8a177468ddb))
- setup mode startup path in main ([d578eb9](https://github.com/rvben/vedetta/commit/d578eb91dd7c8e7a1479739bff5c4223578aa6c1))
- **api**: add setup mode routing and transition to full mode ([2101e7a](https://github.com/rvben/vedetta/commit/2101e7aa0a390c9af50f367d0714dcdb2ea4d3a0))
- **api**: add setup mode handlers for onboarding ([8d734d1](https://github.com/rvben/vedetta/commit/8d734d10abe83149d7dd49cdc239d9a4a3f74f3d))
- **auth**: seed config users into DB on startup ([eeea997](https://github.com/rvben/vedetta/commit/eeea997b76ac2a50399d28008f1aa2f6d6fe8f0a))
- **auth**: add DB-primary auth with NewFromDB constructor ([fae08b5](https://github.com/rvben/vedetta/commit/fae08b55d8b3827b60588782e26a121ea3820665))
- **storage**: add auth_users table with save, seed, and list ([9a6e2e8](https://github.com/rvben/vedetta/commit/9a6e2e87f92a57d7aec16e07c4960514624c9277))
- **config**: add config file writing with yaml.Node preservation ([109198a](https://github.com/rvben/vedetta/commit/109198a493216462bf806fcdbef5237c1fbea646))
- **config**: add LoadOrDefault and allow zero cameras ([84387b2](https://github.com/rvben/vedetta/commit/84387b26113003db26609d143a6f67243dd9afdc))
- **ui**: unify unmatched faces and appearances into same identification modal ([d347f10](https://github.com/rvben/vedetta/commit/d347f104c378589df4e1d9590538bd030cc9b9cf))
- **api**: draw bounding boxes on-the-fly when serving event snapshots ([d95f9ff](https://github.com/rvben/vedetta/commit/d95f9ffd918b5d5ff67110cd417755e6843795a1))
- **ui**: full-screen identification modal for unidentified appearances ([622a447](https://github.com/rvben/vedetta/commit/622a447353446b365940d03ce2e911f30f8f7729))
- **ui**: dismiss/ignore unidentified appearances ([e1dfee5](https://github.com/rvben/vedetta/commit/e1dfee55a3c007e66f33cc8346c32ebb81184c5c))
- **ui**: inline identify picker for unidentified appearances ([aacd31d](https://github.com/rvben/vedetta/commit/aacd31daa99204a01693b914fcccfc013b85ed32))
- **ui**: unidentified appearances section on People page ([1c62426](https://github.com/rvben/vedetta/commit/1c62426d5a101e0f4d5dd51aef71c1e9ba1a0b89))
- **ui**: show face and appearance counts, use best face for thumbnail ([44ecfcc](https://github.com/rvben/vedetta/commit/44ecfccc99816a3a10cf7ba2721400900fac171e))
- **ui**: show faces and appearances when expanding a person ([4e70b83](https://github.com/rvben/vedetta/commit/4e70b83da45fde4dc439f354d8fea3028e75f3cc))
- **ui**: searchable identify picker replaces button list ([ae47ca3](https://github.com/rvben/vedetta/commit/ae47ca319eba70ec5b5ef7c80a05f4ab8da9fa67))
- **ui**: compact face-chip picker replaces button list for identification ([a2eee8d](https://github.com/rvben/vedetta/commit/a2eee8d68f1ea9a2a7000d876e2bfc4227024067))
- **ui**: interactive detection overlay with click-to-identify ([42e2084](https://github.com/rvben/vedetta/commit/42e20841c1b8f3b471cea9a528b8d99f2fa28844))
- assign person events to existing people from event detail ([ad8687b](https://github.com/rvben/vedetta/commit/ad8687bd2fec44b41203ddb0695a9feb899219d2))
- body re-ID fallback and source event linking for person tracking ([efa7a9d](https://github.com/rvben/vedetta/commit/efa7a9d14b0e0d38fb7b70a8b8faf73a48a8c0b9))
- person tracking creates People entries, event detail reloads after tracking ([2644934](https://github.com/rvben/vedetta/commit/2644934a01e336fa5deb38beb566388062f5ad9b))
- **ui**: detection crop preview on event detail for tracking clarity ([5b170b2](https://github.com/rvben/vedetta/commit/5b170b2e40196849db0ab4eb27483c16e2b9e5a9))
- **ui**: real-time doorbell notifications via Server-Sent Events ([06f5c73](https://github.com/rvben/vedetta/commit/06f5c73ea5b49f95e12cd42c79e92b4286d2d08c))
- ONVIF event subscription for native doorbell detection ([3b841dc](https://github.com/rvben/vedetta/commit/3b841dc91c266dbad041ce8ff6dd08de7a74a67e))
- doorbell webhook with face recognition and MQTT snapshots ([5f1ab0a](https://github.com/rvben/vedetta/commit/5f1ab0ae2d8f67311ff0073df023a3edb9b29d95))
- **mqtt**: publish detection snapshots for HA notifications ([29efd83](https://github.com/rvben/vedetta/commit/29efd83ef78f7676fd6c3e9716fcfa6089ce71f8))
- **face**: set sub_label on events when faces match known people ([d0fb9d8](https://github.com/rvben/vedetta/commit/d0fb9d8837c10445d02401526745e8dd6921fe8b))
- per-object threshold, false positive dismissal, and event object filter ([f8c9e4b](https://github.com/rvben/vedetta/commit/f8c9e4bfbf3f692bcd1f8380187efb307985df6f))
- sub-labels, background re-matching, and configurable threshold ([fa71878](https://github.com/rvben/vedetta/commit/fa7187881f5c41301ac1efec8e2850523fb6f2dd))
- **config**: configurable object match threshold ([f6fa077](https://github.com/rvben/vedetta/commit/f6fa077de32cfa5268446c3ff607d9ccef51dc15))
- **ui**: expert-level objects page, input modals, and event filtering ([cb3e827](https://github.com/rvben/vedetta/commit/cb3e8276c1f68bea10ef06fdd14607a1a9ea15f7))
- async object matching, enriched MQTT presence, and HA discovery ([5d67fa3](https://github.com/rvben/vedetta/commit/5d67fa3c456017a5c243dee94c7592f02d006b04))
- MQTT object sightings, presence publishing, and event gallery badges ([2d46278](https://github.com/rvben/vedetta/commit/2d462787007ff10d5489094595f6d9a801cc250b))
- **ui**: add Objects tab to navigation across all pages ([172b2f0](https://github.com/rvben/vedetta/commit/172b2f0c8f6c797289c8f5873be64f4167d8fbfc))
- objects page, multiple references, and improved event tracking UX ([6c929de](https://github.com/rvben/vedetta/commit/6c929de10bde6780da866bf480faf133824f2d93))
- **onnx**: add ReduceMean operator for OSNet model support ([e7e245a](https://github.com/rvben/vedetta/commit/e7e245a0ab60e6493da8d143dc238c070ed189b3))
- object re-identification — track and recognize specific objects ([7194b85](https://github.com/rvben/vedetta/commit/7194b854dded217111a452858e66a11d6a663011))
- **storage**: add known_objects and object_sightings tables ([0e474fe](https://github.com/rvben/vedetta/commit/0e474fec1bc9503a6a77d9f22b6972d2847e15dd))
- **detect**: add OSNet object re-identification embedder ([25889e8](https://github.com/rvben/vedetta/commit/25889e8b535d9680230319547ac4d34dadcb47ff))
- **face**: auto-cluster unmatched faces into unnamed persons ([aa504ef](https://github.com/rvben/vedetta/commit/aa504ef97964c3f2e926268a0dedfe4efdd3aebc))
- **ui**: auto-refresh camera status badges on dashboard ([0e20c22](https://github.com/rvben/vedetta/commit/0e20c2226201245fe2c19c637cd3aae39614631c))
- wire v1 auth and event pipeline into main loop ([010caca](https://github.com/rvben/vedetta/commit/010cacace0bca5c0ef3a58a3544a19507fa08857))
- **recording**: event metadata retention and media availability reconciliation ([84999c7](https://github.com/rvben/vedetta/commit/84999c7ed83ae33e54753f16d02379cfd49820ba))
- **api**: health probes, metrics, face backfill, and polygon zone endpoints ([4a731a8](https://github.com/rvben/vedetta/commit/4a731a86de09d9672e2e2fad458f5a3054c31301))
- **auth**: session auth with CSRF protection and scoped API tokens ([944273e](https://github.com/rvben/vedetta/commit/944273ea6c16d58291cf66f62c4b9b9ac2d654ca))
- **storage**: auth sessions, API tokens, event availability, and zone polygons ([869f469](https://github.com/rvben/vedetta/commit/869f4696f419fcde435931859eb24e72d23ecf26))
- **camera**: polygon zones, detect toggle, degraded status, and event snapshots ([9a47e28](https://github.com/rvben/vedetta/commit/9a47e288dbbfd6971c7b9c3fba3212f9bc00ce03))
- **detect**: remove runtime downloads, fix ONNX ops, and harden decode pipeline ([7f253a8](https://github.com/rvben/vedetta/commit/7f253a8777ac925dcda206a5b1c8b0e30a17a7ed))
- **face**: wire face recognition pipeline into camera loop with people UI ([ad2d8e1](https://github.com/rvben/vedetta/commit/ad2d8e17eaaccac99a62412fd1d4655d182b27cc))
- **face**: SCRFD + MobileFaceNet face detection and embedding pipeline ([d3e78ba](https://github.com/rvben/vedetta/commit/d3e78bae72a994e208eab8ddbd9602a0889eab89))
- **ui**: zone drawing and management on camera page ([3a56b45](https://github.com/rvben/vedetta/commit/3a56b453399403f4ebe653f2d8ab5df35958f0ad))
- zones with presence tracking, timeline thumbnails, ONNX PRelu/Gemm ops ([3153572](https://github.com/rvben/vedetta/commit/3153572cc7856ee21504ae511d39247f520f22fb))
- **ui**: redesign recordings page with per-camera timeline cards ([af18486](https://github.com/rvben/vedetta/commit/af18486bb302757cd8dde0bab1cdc635399ff48a))
- **api**: add POST /api/events/{id}/clip endpoint for clip re-extraction ([b8c803b](https://github.com/rvben/vedetta/commit/b8c803bb27b43e371e7358a353f651ec14990607))
- **api**: recording export endpoint with segment concat and range trim ([5526a4b](https://github.com/rvben/vedetta/commit/5526a4bcd4ae22672bdcae88681f54f20f6860b8))
- **api**: optional HTTPS/TLS support with config validation ([043f2fd](https://github.com/rvben/vedetta/commit/043f2fdf3022402d6fcf6c2f4ee53d4a52941ee2))
- **api**: graceful HTTP shutdown with hardened server timeouts ([3f4edd0](https://github.com/rvben/vedetta/commit/3f4edd0eaf86ea81ded65ca0d26c06805d50bb60))
- **auth**: add HTTP and RTSP authentication with rate limiting ([8cd182b](https://github.com/rvben/vedetta/commit/8cd182b105864456795e53e759e07790bfe16228))
- **stream**: MSE live streaming over WebSocket with fMP4 ([9e9ed8a](https://github.com/rvben/vedetta/commit/9e9ed8afffee1bbad26d600f11d012971c1d29b0))
- **recording**: disk space monitoring with pause/resume and urgent cleanup ([6ffefa7](https://github.com/rvben/vedetta/commit/6ffefa7b4ef339a48b5f799b298d884f858e666f))
- **detect**: auto-download YOLO model from GitHub releases ([51dd9a2](https://github.com/rvben/vedetta/commit/51dd9a26d795789cc772d685d7fa12ac5d1c8b45))
- **stream**: add UDP transport and sub-stream support to RTSP server ([f143d87](https://github.com/rvben/vedetta/commit/f143d87a24d465b8a8166529560f9587e4719499))
- **stream**: add RTSP re-publishing server for Home Assistant integration ([9e89691](https://github.com/rvben/vedetta/commit/9e89691b1702eacd36275fff29a2ac90d74241e4))
- **ui**: camera page stream controls, audio, fullscreen, and stats overlay ([f01ca71](https://github.com/rvben/vedetta/commit/f01ca71952dd6b581e51d72570049ce01d015093))
- **ui**: auto-start WebRTC live stream when opening camera page ([264fac7](https://github.com/rvben/vedetta/commit/264fac7eec03b9e0db2df0168fc9866d4a9f21c8))
- **ui**: show event duration badge in gallery + add tests ([a0468a6](https://github.com/rvben/vedetta/commit/a0468a632a515d27669800d5d3b0b98c9ff1b243))
- **events**: dynamic event duration with max cap ([62999a6](https://github.com/rvben/vedetta/commit/62999a69ded3586ecffc4cfeb1c6b831747714f3))
- **detect**: add configurable label filtering ([5c37efa](https://github.com/rvben/vedetta/commit/5c37efa61e345e0b1468d0a266963388af68a8ae))
- **events**: add recording link and fix clip extraction timing ([27f7cef](https://github.com/rvben/vedetta/commit/27f7cef3dbd08f0abc68957ed344c1e3f5bc0e45))
- **snapshot**: generate annotated event snapshots with bounding boxes ([9e7f481](https://github.com/rvben/vedetta/commit/9e7f481b7061797f06ee2b621c4d23404a68c76a))
- **deploy**: add log rotation configs for macOS and Linux ([fd97075](https://github.com/rvben/vedetta/commit/fd97075b9a57165a9c73cc5834f760c50697f71b))
- **deploy**: add systemd and launchd service files ([e8b73e4](https://github.com/rvben/vedetta/commit/e8b73e4efa6be9689c2937fba27d74def52220aa))
- **media**: auto-download OpenH264 from Cisco on first run ([d0001df](https://github.com/rvben/vedetta/commit/d0001df913c808d7a1a7ceec8f93128d00e6d23a))
- **media**: replace ffmpeg with native Go media pipeline ([c395cf2](https://github.com/rvben/vedetta/commit/c395cf2e0663098f1d70e03aa6acecce26765809))
- **recordings**: add play and download buttons to recording segments ([1880ff7](https://github.com/rvben/vedetta/commit/1880ff71f7d6c7f81e5a0827be4676d8b04d9287))
- **camera**: cache snapshots to disk for offline camera display ([6ec1ff5](https://github.com/rvben/vedetta/commit/6ec1ff5c55ed7d7a9fa4d36d62b6217029c61c1d))
- **ui**: integrate shortcut modal, search, and date picker into all pages ([dfe1da1](https://github.com/rvben/vedetta/commit/dfe1da1e83c7e0b67ceaff59089b16d475f127ea))
- **ui**: add keyboard shortcut modal, timeline hover, infinite scroll, and search ([a01437b](https://github.com/rvben/vedetta/commit/a01437be0a60482aecd1b04577eb901232276c04))
- **ui**: enhance frontend with theme toggle, birdseye, timeline, and playback ([85a2687](https://github.com/rvben/vedetta/commit/85a26875a91283770f5669d095cb588a0a794313))
- **api**: add endpoints for timeline, calendar, events, and playback ([81632b1](https://github.com/rvben/vedetta/commit/81632b16faf1e4be2062161a19346284a80a81e9))
- **storage**: add query methods and fix errcheck warnings ([764445c](https://github.com/rvben/vedetta/commit/764445c95e02fbd4e1f0f009185d8b76ef59d027))
- **api**: add timeline, calendar, event counts, and pagination endpoints ([96d0a3f](https://github.com/rvben/vedetta/commit/96d0a3fbf0784c09780fd642838bd8facc0fc3ec))
- **ui**: complete frontend overhaul with 7 improvements ([154022a](https://github.com/rvben/vedetta/commit/154022a8f8f313f52985176793067c7e028c315b))
- **mqtt**: publish periodic camera status updates ([3e86e4c](https://github.com/rvben/vedetta/commit/3e86e4c9172488cada9842ca0beeb34b0458fd2b))
- **mqtt**: add Home Assistant discovery, availability, and auto-reconnect ([b2f9a54](https://github.com/rvben/vedetta/commit/b2f9a54ca3aae0061341a24664950486cbdcb150))
- **detect**: dual-backend architecture with optional C ONNX Runtime ([675c21e](https://github.com/rvben/vedetta/commit/675c21e17e65b30e9e3f777992f2db0d718bb535))
- **detect**: add pure Go ONNX runtime inference engine ([cf1ad44](https://github.com/rvben/vedetta/commit/cf1ad44ae6e121edf057905455b847c8984f2938))
- **config**: human-readable max_storage setting and remux temp cleanup ([bf30d1a](https://github.com/rvben/vedetta/commit/bf30d1a8d81c1db663d90ae759516ac1cc1fa376))
- **api**: add htmx partial endpoints and wire recorder to server ([86faaad](https://github.com/rvben/vedetta/commit/86faaad374e20e842ae87145c9b0fc60c45c974e))
- **ui**: redesign web dashboard with Control Room Noir theme ([4ba7bd1](https://github.com/rvben/vedetta/commit/4ba7bd1c05a0f2447ccdc453657bb1ec5ff22994))
- **storage**: add data layer queries for UI dashboard ([4899028](https://github.com/rvben/vedetta/commit/4899028d2f78dde1ee63019f2f1db7f0981e64a6))
- complete Phase 1 core features ([3543309](https://github.com/rvben/vedetta/commit/35433091138a90efea3b79793fea8a28cca9b105))
- initial Watchpost scaffold ([8f01cf3](https://github.com/rvben/vedetta/commit/8f01cf3bdc6b9820fe087c4eab8dc4bac12c3e6f))

### Fixed

- **recording**: copy subscribers slice in disk monitor and guard zero interval ([396d89a](https://github.com/rvben/vedetta/commit/396d89ab02aaa40a3c0116d62ada2411afa779dd))
- **ui**: prefer pre-generated MP4 clip over HLS re-segmenter for event playback ([a1395c3](https://github.com/rvben/vedetta/commit/a1395c36301b288949ca392838d74894b9658f0a))
- **ui**: event page video playback uses .m3u8 and hls.js fallback ([9fe9e78](https://github.com/rvben/vedetta/commit/9fe9e78cf2606199cce4a281bb5887cabf6866be))
- **api**: serve event clip inline by default, attachment on ?download=1 ([a2767cf](https://github.com/rvben/vedetta/commit/a2767cf423e7bbe2dee6e2e245b4dc7157fc9c55))
- **ui**: iOS PWA navigation via sw postMessage ([5a011c2](https://github.com/rvben/vedetta/commit/5a011c2f9d8e44851598df651f79f88484950823))
- **notify**: pass raw email to webpush-go, not mailto: URI ([f80a8c0](https://github.com/rvben/vedetta/commit/f80a8c08e86c5b284e2844791a90b28a3c1aae2f))
- **notify**: capture push service response body on non-2xx ([9670dc9](https://github.com/rvben/vedetta/commit/9670dc94b676e780319b7fb964c27e07ba68fc97))
- **vedetta**: use real domain in VAPID subscriber claim ([feb9aac](https://github.com/rvben/vedetta/commit/feb9aac98b4cc09f3010ac7eec7b869bd94ec8aa))
- **storage**: dispatch fanout iterates push_subscriptions, not auth_users ([ad3e26a](https://github.com/rvben/vedetta/commit/ad3e26a0dfbdef4e87bec15761286867db1e8c0a))
- **storage**: drop FK from push_subscriptions to auth_users ([b2daabc](https://github.com/rvben/vedetta/commit/b2daabc572cbc7c67a6f786c49ed21396fe2a754))
- **api**: accept proxy-kind principal on push endpoints ([a46a152](https://github.com/rvben/vedetta/commit/a46a152a36cb4cd1a0f8411d23d792ef230a531b))
- **api**: allow anonymous access to PWA manifest, service worker, and icons ([d3215d7](https://github.com/rvben/vedetta/commit/d3215d7baa9e39ad38e6868ba0aa64d2da248d78))
- **notify**: separate 60s 429 backoff, log timeouts, guard nil vapid, per-sub context ([be33d58](https://github.com/rvben/vedetta/commit/be33d587c3e412165631e9bef4cdaac70baa1e19))
- **onvif**: attach RTSP packet handler after SetupAll ([6a8bd97](https://github.com/rvben/vedetta/commit/6a8bd9748c2e4da3705751f32c5309fd98bc1d98))
- **stream**: honor X-Forwarded-Proto in MSE origin check ([685755d](https://github.com/rvben/vedetta/commit/685755d65cc0bcfcca7eeb49180010306048cbf0))
- **media**: eliminate GC-unsafe C pointer aliasing in transcoder ([997f75d](https://github.com/rvben/vedetta/commit/997f75d44ba306ca7bca9ac6ba2f824452c3866f))
- **recompression**: reset stuck failure counters on startup ([ee77d19](https://github.com/rvben/vedetta/commit/ee77d19f10f9451b87ec9ebd5925c26157ebbe53))
- **retention**: clean orphan segments from removed cameras ([8278c7e](https://github.com/rvben/vedetta/commit/8278c7ee548224ae8fcf624373c5a0abb237e9b7))
- **detect**: handle NaN in fastSigmoid ([75ce3c5](https://github.com/rvben/vedetta/commit/75ce3c5564cd7001b0ff4ded049b6feeb36d40da))
- **ci**: move sgemmThreshold to darwin-only file ([20aeead](https://github.com/rvben/vedetta/commit/20aeeade727a8d398c7c20481c43b4c678dcf169))
- **ci**: upgrade to golangci-lint v2 and resolve all lint findings ([4a28cba](https://github.com/rvben/vedetta/commit/4a28cbaab37b63ef01507f98e1125c6da9a93e8a))
- resolve all golangci-lint v2 findings ([d634722](https://github.com/rvben/vedetta/commit/d63472211f4f121f6cc4cdc0e79125bc0a7d1c8c))
- **onvif**: probe RTSP with credentials when unauthenticated fails ([d80dbdc](https://github.com/rvben/vedetta/commit/d80dbdc4736a8c2a1d8536c0b99266cfb02382e2))
- **api**: use app context for camera start and disconnect RTSP on stop ([5969dda](https://github.com/rvben/vedetta/commit/5969ddad8eb5fda87c5e985051d47315df96aaa4))
- **recording**: recover from OpenH264 panics during recompression ([6a7d322](https://github.com/rvben/vedetta/commit/6a7d32248c8268e43d6c6f15436bc6226b55a37a))
- **recording**: fix flaky export cleanup when context is canceled ([5dbafab](https://github.com/rvben/vedetta/commit/5dbafabad9fe7ea93bf8fee174b2a3ae1c089bcf))
- **media**: fix transcoder failing to decode any frames ([f12d200](https://github.com/rvben/vedetta/commit/f12d2002a7a4f4b550c273f38c5a4600ea7ddffc))
- **media**: serialize OpenH264 C library calls to prevent memory corruption ([b8d3293](https://github.com/rvben/vedetta/commit/b8d32935a1f774c1d253fcfc4c871c68da326eb6))
- **recording**: prevent send on closed channel panic in RecordingConsumer ([262a3d2](https://github.com/rvben/vedetta/commit/262a3d22299a8ae2157b715a0486fb25c0cc1abd))
- **ui**: use 'Single sign-on' label instead of 'reverse proxy' ([301b029](https://github.com/rvben/vedetta/commit/301b0299721a4b70bb5039bb45b0df1ba7712c81))
- **api**: use application context for manual recompression trigger ([678c49b](https://github.com/rvben/vedetta/commit/678c49b2ddf14cbb7d64b54aeff3dfad2c13364e))
- **media**: compute encoder fps from actual sample duration, improve audio track test ([bda68c9](https://github.com/rvben/vedetta/commit/bda68c9ef5b46de7acc2308207e740e554ea6009))
- **storage**: preserve recompression state in SaveSegment upsert; add tests ([27afa37](https://github.com/rvben/vedetta/commit/27afa375af12656640fc464d6d2ef081b78c63ff))
- **playback**: preserve partial fragments from in-progress segments ([45b012c](https://github.com/rvben/vedetta/commit/45b012cdc662a5a343d7a39984dbaf16bdb95263))
- **playback**: skip unreadable segments in HLS playlist generation ([1d8b480](https://github.com/rvben/vedetta/commit/1d8b480b72ce45c04f31ff25cc9733e81f560684))
- **playback**: strip in-band SPS/PPS from HLS segments for Safari compat ([73dcf0e](https://github.com/rvben/vedetta/commit/73dcf0e5185f3963777c16e12b38887a221cbf3c))
- **playback**: serve init segment directly instead of byte-range ([b5d7a2e](https://github.com/rvben/vedetta/commit/b5d7a2eedeb83f196838d5705207f7cbaedb63b4))
- **playback**: split multi-track moofs into single-track for MSE compat ([9c7cb0f](https://github.com/rvben/vedetta/commit/9c7cb0fba9d74c9c5175b3aeb9eb8ab351b710cb))
- **ui**: cap waveform coverage at current time when viewing today ([2c513e3](https://github.com/rvben/vedetta/commit/2c513e3cd7b17e9db159ea6c2ce01365cd5e2291))
- **ui**: render waveform in local time instead of UTC ([c51b764](https://github.com/rvben/vedetta/commit/c51b764d4bf725b7a73875509d577e790f33dc5e))
- **ui**: remove duplicate track variable declaration in scrubTimeline ([7624eb5](https://github.com/rvben/vedetta/commit/7624eb56425c128471356273c8768dfc3ef54be1))
- **ui**: render waveform as distinct bars with gaps instead of continuous line ([ffe2217](https://github.com/rvben/vedetta/commit/ffe2217999ce217fe67bfdb70e73d31196d6583a))
- **ui**: show baseline waveform bars for recorded minutes without motion data ([adf7e2a](https://github.com/rvben/vedetta/commit/adf7e2a6f1bcd4e8e5abb210c9506f82fa55c466))
- **ui**: suppress auto-seek after resume to allow catch-up playback ([b854214](https://github.com/rvben/vedetta/commit/b854214630002dbd20fa7fb50d8035f72988f5ca))
- **ui**: disable auto-seek to live edge while paused ([206b8b8](https://github.com/rvben/vedetta/commit/206b8b8ded2ee1959d6ceb835d8a15446c29a1e8))
- **ui**: seek back to paused position on resume ([d007be6](https://github.com/rvben/vedetta/commit/d007be60111233a74009652da1a50fb5fb1cb56d))
- **ui**: live TV-style pause with seek-to-live button ([bd53429](https://github.com/rvben/vedetta/commit/bd534291923929e899440612acfe25a3fac4e99e))
- **ui**: pause freezes video frame instead of killing stream ([defecb9](https://github.com/rvben/vedetta/commit/defecb9c355bc295bec90bc5d4c14ab7d467e7fb))
- **ptz**: defer context cancel until after reading response body ([fe464c0](https://github.com/rvben/vedetta/commit/fe464c013579deb4cf1c591b85305aff0c28454f))
- **ptz**: try Tapo ONVIF port 2020 first, increase timeout ([2bbd65d](https://github.com/rvben/vedetta/commit/2bbd65dcebcb1c57183a43abe95dc78e0240ffca))
- **ptz**: fallback to WS-Security for GetProfiles ([a76b6e0](https://github.com/rvben/vedetta/commit/a76b6e0b021a3fb0949a456162936951798a27b3))
- **ptz**: probe multiple ONVIF ports for device discovery ([c787c50](https://github.com/rvben/vedetta/commit/c787c50323f8fda018f4bec9884f4c850affd6b2))
- **ui**: hide detection overlay when playing event video ([712d85a](https://github.com/rvben/vedetta/commit/712d85a936f3005396e2462e3baef7f4fa51c878))
- **onboarding**: redirect to login page after setup completes ([056fff1](https://github.com/rvben/vedetta/commit/056fff148a35d7ab1d7e78b50ed9bf49f4867c60))
- ignoring a face in the modal also deletes the face record ([6e394a0](https://github.com/rvben/vedetta/commit/6e394a06784eeaec1ffb790da811a20d7d62d37e))
- **ui**: filter unidentified appearances by score >= 0.65 to reduce false positives ([058e02e](https://github.com/rvben/vedetta/commit/058e02ec60da28f8cb79575afd38bdae0a895c7c))
- **ui**: unwrap events API response for unidentified appearances ([0584d5b](https://github.com/rvben/vedetta/commit/0584d5b4c51b45f6cacc97c99e4adc8b985692cb))
- **api**: include source_event_id in people list response for body-tracked persons ([fde63ef](https://github.com/rvben/vedetta/commit/fde63efa910c6a7e2ca03a305c438d34ce31e961))
- **ui**: preserve original case in 'New: <name>' identify chip ([47450d3](https://github.com/rvben/vedetta/commit/47450d388cc11fe1778a5a8749298f98d4425045))
- save clean snapshots to disk, use annotated only for MQTT display ([8debb57](https://github.com/rvben/vedetta/commit/8debb57d11d70f36f321b54ff2c7181bf876f59b))
- **ui**: show tracked status instead of tracking form on identified events ([6424caf](https://github.com/rvben/vedetta/commit/6424caf03e221c2e36557a534d3efb77dd79838d))
- **detect**: correct pixel indexing for SubImage crops in object embedder ([a4382bb](https://github.com/rvben/vedetta/commit/a4382bb5a2ed1a994322678b09cdeeef04cd963e))
- **ui**: add bottom nav to objects page and link references to source events ([40bf97a](https://github.com/rvben/vedetta/commit/40bf97a9b7ef5c8270102233783b515e94b6d1d1))
- **camera**: scale event bounding box to snapshot resolution ([b48ad7a](https://github.com/rvben/vedetta/commit/b48ad7abc8bd7312097dee3a04d2e8771e6971a0))
- **detect**: fix OSNet model compatibility and add embedding test ([7802f64](https://github.com/rvben/vedetta/commit/7802f64848deef787530e97b80216e0dcb6e7166))
- **face**: save unrecognized faces as unmatched instead of creating persons ([2b23c66](https://github.com/rvben/vedetta/commit/2b23c66de75bb57a382be850749f3b9485a995af))
- **face**: restore correct pixel offset in SCRFD input preprocessing ([f9dd2fa](https://github.com/rvben/vedetta/commit/f9dd2fae7138669bf96e36da109cd87ba45cbd6a))
- **ui**: remove motion state from camera status dot ([65e75bf](https://github.com/rvben/vedetta/commit/65e75bf485b091e88a9d0c4a0db2816876b3ac2e))
- **face**: correct MobileFaceNet download URL and startup race ([f1b6d97](https://github.com/rvben/vedetta/commit/f1b6d9707e23eb474949c31aa9558985637b1036))
- **rtsp-server**: re-packetize H264 RTP to fix oversized packet drops ([eba54e5](https://github.com/rvben/vedetta/commit/eba54e5b2955573f071ac43d18b559f4ed6b083f))
- **ui**: add mobile responsive styles for recordings page ([35b03f5](https://github.com/rvben/vedetta/commit/35b03f5c5ec025b09dade24ac3da5fdc7118220d))
- **ui**: play recording from segment directly instead of downloading clip ([be305d3](https://github.com/rvben/vedetta/commit/be305d3468a5cce35b3b46f4acad1dac482b1986))
- **ui**: show snapshot first on event page, play clip on demand ([88eb003](https://github.com/rvben/vedetta/commit/88eb003e0ea6d3102a16d2c31797bbfca0711c7c))
- **media**: use per-track timescales in fMP4 trim to prevent oversized clips ([0f49918](https://github.com/rvben/vedetta/commit/0f49918522f4bae666e6a119e950787f9b646441))
- **api**: return camera array from /api/cameras so birdseye grid works ([c779bf8](https://github.com/rvben/vedetta/commit/c779bf8376f4c4e6b8ad6a7c2227b6387e9726c5))
- **ui**: order cameras by config file instead of random map iteration ([a5c28ce](https://github.com/rvben/vedetta/commit/a5c28ce25be6a46224bad8f162534236624e4f11))
- **recording**: register segments in DB at creation and hide missing recordings ([e360c53](https://github.com/rvben/vedetta/commit/e360c53281801a98777514aa904be5ad6edbda58))
- **ui**: continuous recording playback across segment boundaries ([84c7375](https://github.com/rvben/vedetta/commit/84c7375182c897be00403d06e8202404305920cd))
- **events**: purge orphaned events with missing snapshot files on startup ([5d6d8cf](https://github.com/rvben/vedetta/commit/5d6d8cf9601be0d06d043ccee215255391d69f6a))
- **api**: fall back to camera snapshot when event snapshot file is missing ([3a30398](https://github.com/rvben/vedetta/commit/3a303981db3ac9b9ed608898974a52d8e96fd365))
- **api**: client-side timezone localization and export handler timeout ([b2b8454](https://github.com/rvben/vedetta/commit/b2b8454e4fdb8d10559a6c248d90f6b2fab994ef))
- **recording**: escalate ensureSegment errors instead of silently dropping them ([abfb52b](https://github.com/rvben/vedetta/commit/abfb52b4d8b0b08d1fabaae9d8545abc3a338c01))
- **recording**: add timeout to export segment processing ([d4a3e28](https://github.com/rvben/vedetta/commit/d4a3e2857d16e0aee4b1647cf7e2a56510a959f8))
- **api**: eliminate health endpoint blocking from SQLite contention and mutex deadlock ([cd860a9](https://github.com/rvben/vedetta/commit/cd860a928944f17ba492dc8dadc9ee016085fbfa))
- **playback**: server-side fMP4 trimming for accurate timeline scrubbing ([c290e25](https://github.com/rvben/vedetta/commit/c290e251fe57a29e91b6fd0ffa84297eab783911))
- **storage**: normalize timestamps to UTC for consistent SQLite comparisons ([d671193](https://github.com/rvben/vedetta/commit/d67119312471e1f78fa308ffd71fcc7c560c3929))
- **webrtc**: reliable live streaming with proper codec negotiation and IPv4 ([acc4c8e](https://github.com/rvben/vedetta/commit/acc4c8efcf3ef9af6da4ee6fc98d5ab5b20f6e81))
- **ui**: recordings page shows no recordings due to timezone and race conditions ([2bb0df6](https://github.com/rvben/vedetta/commit/2bb0df6b84e92ef5dc7937b348d1071c33c1e89b))
- **ui**: mobile bottom tabs not stretching to full width ([bcccb0f](https://github.com/rvben/vedetta/commit/bcccb0fc5fd18662e067a0946273700c8f4a1808))
- **events**: stop emitting track-end events ([a8ea774](https://github.com/rvben/vedetta/commit/a8ea774c22ddda1c5015c3c6fa3d953917ab6691))
- **snapshot**: async decode for main stream, remove debug logging ([db26880](https://github.com/rvben/vedetta/commit/db268804dc0152210d8c39f7e7ffea3392925614))
- **detect**: prepend SPS/PPS for Tapo camera H264 decode ([3681ed6](https://github.com/rvben/vedetta/commit/3681ed69561acdf7dfd6badd91819f67860c22a8))
- **recording**: harden shutdown, startup, and operational observability ([8299391](https://github.com/rvben/vedetta/commit/8299391d8f51193d17028d3bac5856076ebdce48))
- **recording**: graceful shutdown, startup clip race, and operational improvements ([9a3fb6d](https://github.com/rvben/vedetta/commit/9a3fb6de7c0acabe293f35ed538684c7351338c2))
- **camera**: base IsOnline on RTSP connection state instead of decoded frames ([3b6bb86](https://github.com/rvben/vedetta/commit/3b6bb86dd775eaf80aa73b18968e0bdbcf5d84d8))
- **rtsp**: strip credentials from URLs instead of masking them ([244f431](https://github.com/rvben/vedetta/commit/244f4317054ffb0cb79a0303e2d8f19d57bd17fd))
- **rtsp**: redact credentials from RTSP URLs in log output ([262704b](https://github.com/rvben/vedetta/commit/262704b1a8d9089ad0ea79c7133fb84cc81fee17))
- **rtsp**: use single OnPacketRTPAny handler instead of per-media loop ([c6b5440](https://github.com/rvben/vedetta/commit/c6b5440a423086216c15ad984e5666f8ba3447b5))
- **ui**: replace htmx polling with in-place snapshot and stats refresh ([f05e4c7](https://github.com/rvben/vedetta/commit/f05e4c79509161365d0ec23117560b810e7eb08a))
- **detect**: clamp sigmoid LUT index to prevent out-of-bounds panic ([942aa7e](https://github.com/rvben/vedetta/commit/942aa7eacd18da09364d8aa5052eb881fd2115ad))
- **ui**: cap live viewport height so timeline is visible without scrolling ([1cb9241](https://github.com/rvben/vedetta/commit/1cb924162243f8e2784a641c1d87b7b7fdce1193))
- **lint**: resolve all golangci-lint warnings and update .gitignore ([121c68b](https://github.com/rvben/vedetta/commit/121c68bf87d0d96906346b00380f279fd3b28a83))
- **config**: fix parseByteSize suffix ordering and add tests ([06ff8b3](https://github.com/rvben/vedetta/commit/06ff8b3ed2ce129f62a1aeaf5f531cfdf6e4f6f2))
- **api**: use event snapshots in gallery and fix recordings template ([ec63262](https://github.com/rvben/vedetta/commit/ec63262d0e090bb5791b3e42cb6a8fcbd0bf8830))
- **recording**: TOCTOU safety and single-pass clip extraction ([6f9f35a](https://github.com/rvben/vedetta/commit/6f9f35a8ef60df6e8a54b067c2d0970c83e96d67))
- **recording**: fix race condition, retention efficiency, and missing timeouts ([a434f14](https://github.com/rvben/vedetta/commit/a434f1413771fa3f7f4fb0bbfeaa52843a2397dc))
- **detect**: serialize concurrent Detect calls with mutex ([4d41e10](https://github.com/rvben/vedetta/commit/4d41e105bea38ac2a7d8c903cdcaaf9fb3cfbb98))
- **recording**: resolve three bugs preventing segment recording ([61431e0](https://github.com/rvben/vedetta/commit/61431e09118474a6b14ec5feb86c2ee2c1a008fa))

### Performance

- **media**: narrow OpenH264 mutex to create/destroy and encoder ops ([e8d2c19](https://github.com/rvben/vedetta/commit/e8d2c19546e0da3229e983b835163d433bf641a5))
- **recording**: move segment scanning to background goroutine ([6c143ce](https://github.com/rvben/vedetta/commit/6c143cec113da5dcc1528f7cda9c60c9f4c4f2f0))
- **snapshot**: optimize drawing and file I/O ([d428dda](https://github.com/rvben/vedetta/commit/d428ddafbf525f109b074ef4fd1ec778d0e93fdf))
- **stream**: eliminate per-frame allocations in MJPEG handler ([312a765](https://github.com/rvben/vedetta/commit/312a76547efc4c8c8bbc2f64f95d85c3a5df2e49))
- **detect**: eliminate per-frame allocations in motion detector ([2febf47](https://github.com/rvben/vedetta/commit/2febf479072e648b005465fd7f0bc0f85e1736b1))
- **camera**: eliminate per-frame RGBA allocation in frame pipeline ([6096041](https://github.com/rvben/vedetta/commit/60960419fbac9238b4b21c03a15e48d148cfa26d))
- **detect**: reuse preprocessing buffer across inference calls ([ce577e0](https://github.com/rvben/vedetta/commit/ce577e023bd9fffbd28a6d32cb090e0890695b9a))
- **detect**: optimize ONNX runtime from 97ms to 72ms per inference ([d45baf8](https://github.com/rvben/vedetta/commit/d45baf8ddd4fca1bd9dfe3841a6e5659db5c4caf))
- **detect**: optimize pure Go ONNX runtime from 533ms to 97ms per inference ([c9774c8](https://github.com/rvben/vedetta/commit/c9774c83e64ca99780778c7d9c5c02fe30366b46))
- **recording**: optimize continuous recording storage ([b3807a6](https://github.com/rvben/vedetta/commit/b3807a69c4cbd0048c9182b9e27e65b27b3285bb))
