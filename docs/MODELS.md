# Models

Vedetta's source code is licensed under the Apache License 2.0. The neural
networks it runs are separate works by other people. They are not part of the
source code, the binaries or the container images: Vedetta downloads a model to
your machine when a feature needs it, and refuses a file whose checksum is not
the pinned one.

This page records, for every model, who made it, which license its makers
publish it under, what it was trained on, and what was changed before it was
published here. The license of a model does not settle every question about the
pictures it was trained on; [Training pictures](#training-pictures) lists what
their publishers say. This is a description of the sources, not legal advice.

| Model | Used for | License | The license lets everyone use, change and redistribute it, also commercially |
| --- | --- | --- | --- |
| [RTMDet-tiny](#rtmdet-tiny) | Object detection, the default | Apache-2.0 | Yes, keep the license and notices |
| [YOLOv8n](#yolov8n) | Object detection with `detect.model: yolov8n` | AGPL-3.0 | Only under the terms of the AGPL, or with a license bought from Ultralytics |
| [YuNet](#yunet) | Finding faces | MIT | Yes, keep the license and copyright notice |
| [face-reidentification-retail-0095](#face-reidentification-retail-0095) | Comparing faces | Apache-2.0 | Yes, keep the license and notices |
| [OSNet x0.25](#osnet-x025) | Recognizing the same object again | MIT | Yes, keep the license and copyright notice |

The files are published in the
[`v0.0.1-models`](https://github.com/rvben/vedetta/releases/tag/v0.0.1-models)
release, together with their license texts. Their checksums are in
`internal/detect/pinned_models.go`.

The optional models for crying recognition are not downloaded by Vedetta. See
the [audio benchmark guide](../tools/audiobench/README.md).

## Object detection

### RTMDet-tiny

- **Made by:** OpenMMLab, [MMDetection](https://github.com/open-mmlab/mmdetection/tree/v3.3.0/configs/rtmdet).
- **License:** [Apache-2.0](https://github.com/open-mmlab/mmdetection/blob/v3.3.0/LICENSE).
- **Source:** the checkpoint `rtmdet_tiny_8xb32-300e_coco_20220902_112414-78e30dcc.pth`.
- **Trained on:** COCO. Its backbone, CSPNeXt-tiny, was
  [trained by OpenMMLab](https://github.com/open-mmlab/mmdetection/tree/v3.3.0/configs/rtmdet/classification)
  on ImageNet-1k, from scratch and without another model as its teacher.
- **Changes:** `make rtmdet-model` converts the checkpoint to ONNX without
  changing what the network computes. It builds the normalization of the picture
  and the decoding of the boxes into the model, and spreads out the scores. The
  Core ML version is made from it with `make coreml-model`.

RTMDet scores a box by how well it fits, which leaves most scores close together
in the middle. The conversion stretches them so that `detect.score_threshold`
has a useful range: of the people the model finds in COCO's validation pictures,
90% are right at a threshold of 0.3 and 98% at 0.65. The order of the scores stays
the same, so the accuracy does too.

### YOLOv8n

- **Made by:** Ultralytics.
- **License:** [AGPL-3.0](https://github.com/ultralytics/ultralytics/blob/main/LICENSE).
  According to [Ultralytics](https://www.ultralytics.com/license), the license
  covers its trained models as well as its code, and whoever uses either has to
  publish their whole project under AGPL-3.0 or buy an Enterprise License. Choose
  another model if that does not suit you.
- **Trained on:** COCO.
- **Changes:** exported to ONNX with Ultralytics 8.4.24, and from there to Core
  ML with `make coreml-model`.

### Accuracy of object detection

Measured on the 5,000 validation pictures of COCO, scaled the way Vedetta scales
a frame, which is why the figures are a little below the published ones:

| Model | AP, all 80 classes | AP, people | People found at 0.5 | Of those found, really people |
| --- | --- | --- | --- | --- |
| YOLOv8n | 36.0 | 51.5 | 51% | 95% |
| RTMDet-tiny | 39.9 | 52.5 | 52% | 96% |

At a threshold of 0.5, RTMDet-tiny also finds more vehicles than YOLOv8n (38%
against 34%) and more animals (51% against 47%), at about the same share of
mistakes. COCO holds many small and partly hidden objects, so the shares found
are lower than on a camera that looks at a driveway. The
[README](../README.md#other-detection-models) compares the time per frame.

### Models that Vedetta runs but does not publish

`detect.model_path` also accepts these. You download them from their makers and
prepare them yourself, see the [README](../README.md#other-detection-models).

**D-FINE nano**, by [Peng et al.](https://github.com/Peterande/D-FINE), is
published under [Apache-2.0](https://github.com/Peterande/D-FINE/blob/master/LICENSE)
and was trained on COCO. Its backbone starts from
[PP-HGNetV2-B0](https://github.com/PaddlePaddle/PaddleClas/blob/release/2.6/docs/zh_CN/models/ImageNet1k/PP-HGNetV2.md)
by Baidu, also under Apache-2.0. Baidu trained that with
[knowledge distillation](https://github.com/PaddlePaddle/PaddleClas/blob/release/2.6/docs/zh_CN/training/advanced/ssld.md)
on ImageNet-1k and on pictures chosen from ImageNet-22k. The model that chose
them, ResNeXt101 32x16d WSL, is published by Facebook under
[CC BY-NC 4.0](https://github.com/facebookresearch/WSL-Images). D-FINE holds none
of its weights, but whether choosing pictures with it affects the license of the
result is not settled. RTMDet-tiny does not raise that question.

**RF-DETR nano**, by Roboflow, is published under
[Apache-2.0](https://github.com/roboflow/rf-detr/blob/develop/LICENSE). Its
makers do not say which pictures its first training stage used.

## Face recognition

Both models are downloaded when a zone uses `face_recognition`, which is off by
default. Recognizing people is subject to privacy law in many places, whatever
the license of the model says.

### YuNet

- **Made by:** Shiqi Yu and others, [libfacedetection](https://github.com/ShiqiYu/libfacedetection.train).
- **License:** [MIT](https://huggingface.co/opencv/face_detection_yunet/blob/main/LICENSE).
- **Source:** `face_detection_yunet_2023mar.onnx` of the
  [OpenCV Zoo](https://huggingface.co/opencv/face_detection_yunet).
- **Trained on:** WIDER FACE.
- **Changes:** none.

### face-reidentification-retail-0095

- **Made by:** Intel, for the
  [Open Model Zoo](https://github.com/openvinotoolkit/open_model_zoo/tree/master/models/intel/face-reidentification-retail-0095).
- **License:** [Apache-2.0](https://github.com/openvinotoolkit/open_model_zoo/blob/master/LICENSE).
- **Trained on:** VGGFace2, according to the
  [training code](https://github.com/grib0ed0v/face_recognition.pytorch) that
  Intel published with the checkpoint. The convolutions of the two are the same
  apart from their scale in 79 of 80 layers.
- **Changes:** converted from OpenVINO's format to ONNX by `make face-model`,
  without changing the weights, and checked against the original.

### Accuracy of face recognition

Measured with Vedetta's own code on 1,583 pictures of
[Labeled Faces in the Wild](https://vis-www.cs.umass.edu/lfw/), 1,973 pairs of
the same person and 1,250,180 pairs of different people:

| Size of the face | Recognized, 1 false match in 1,000 | Recognized, 1 false match in 10,000 | Highest similarity of two different people |
| --- | --- | --- | --- |
| About 110 pixels | 98.7% | 96.7% | 0.59 |
| 60 pixels | 98.2% | 93.6% | 0.58 |

Vedetta recognizes a person from a similarity of 0.62, above what any two
different people reached here. A single pair of pictures of the same person gets
there in 71% of the cases, and in 57% with faces of 60 pixels, so naming several
faces of someone helps. These are pictures of adult public figures. Children and
members of one family look more alike, and that was not measured.

### Changing over from the InsightFace models

Versions up to 0.9.5 recognized faces with SCRFD and MobileFaceNet by
InsightFace, whose weights are for non-commercial research only. The two
networks describe a face in different ways, so stored faces have to be converted
once. Vedetta does that by itself when face recognition starts, from the saved
pictures of the faces.

- A person is recognized again if at least one of their faces still has its
  picture. The log names the numbers of the people for whom none is left; assign
  a new face to each of them on the People page.
- A converted face is recognized a little less often than a new one, because the
  saved picture was cut out by the old model. If someone is missed often, assign
  one or two new faces to them.
- If the drive with the snapshots is not there at that moment, the log says so.
  Restart Vedetta when it is back, and the remaining faces are converted.
- Going back to an earlier version takes a copy of the database from before the
  change. An earlier version does not recognize converted faces.

## Re-identification

### OSNet x0.25

- **Made by:** Kaiyang Zhou and others,
  [Torchreid](https://github.com/KaiyangZhou/deep-person-reid).
- **License:** [MIT](https://github.com/KaiyangZhou/deep-person-reid/blob/master/LICENSE),
  the license of the project that publishes the weights.
- **Trained on:** ImageNet only. All 78 weight arrays are those of the ImageNet
  checkpoint in Torchreid's model zoo; the checkpoints trained on collections of
  people, Market-1501 and MSMT17, are not used.
- **Changes:** exported to ONNX.

## Training pictures

The makers of a model decide on the license of its weights. The pictures they
trained it on belong to other people, and come with terms of their own:

| Pictures | Models trained on them | What their publishers say |
| --- | --- | --- |
| [COCO](https://cocodataset.org/#termsofuse) | YOLOv8n, RTMDet-tiny, D-FINE nano, RF-DETR nano | The annotations are licensed under CC BY 4.0. "The COCO Consortium does not own the copyright of the images", which are photos from Flickr with a license chosen by each photographer. In the annotation file, 69% of the 118,287 training pictures have a Creative Commons license that excludes commercial use. |
| [ImageNet](https://www.image-net.org/download.php) | OSNet x0.25, the backbones of RTMDet-tiny and D-FINE nano | Whoever requests access agrees to use the pictures "only for non-commercial research and educational purposes". |
| [WIDER FACE](http://shuoyang1213.me/WIDERFACE/) | YuNet | No license is stated. |
| [VGGFace2](https://web.archive.org/web/20191216191335/http://www.robots.ox.ac.uk/~vgg/data/vgg_face2/) | face-reidentification-retail-0095 | Offered "for commercial/research purposes under a Creative Commons Attribution-ShareAlike 4.0 International License", while "the copyright remains with the original owners of the image". |

Vedetta does not contain or publish any of these pictures. Whether a trained
network is an adaptation of the pictures it learned from, so that their terms
reach its users, is not settled. None of the models on this page avoids that
question.

## Adding a model

A model that Vedetta downloads needs a license that allows everyone to use,
change and redistribute it, and a record here of its origin. Check the weights
and not only the code: a repository can put its code under a free license while
its weights come from somewhere else. The questions to answer are:

1. Which license do the makers put on the weights?
2. What did the training start from, and which model taught it? A backbone or a
   teacher with a restricted license belongs in the record.
3. Which pictures was it trained on, and under which terms?
4. Which file at which revision was used, and what was changed? A script in
   `tools/` makes the change, so that anyone can repeat it.
5. Which notices have to accompany a copy?
