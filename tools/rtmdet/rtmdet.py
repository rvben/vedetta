"""Write OpenMMLab's RTMDet-tiny detector as an ONNX model for Vedetta.

OpenMMLab publishes RTMDet as a PyTorch checkpoint, and exporting one takes an
installation of MMDetection. This script needs neither: it reads the weights
from the checkpoint and writes the network they belong to as an ONNX graph.
The network follows mmdetection v3.3.0, configs/rtmdet/rtmdet_tiny_8xb32-300e_coco.py.

The model has the input and output of a YOLOv8 export:

- the input is an RGB image from 0 to 1. The network was trained on normalized
  BGR images, and the conversion is part of the model;
- the output has a column for each of the 8400 candidates, holding the center
  and size of its box in pixels and a score for each class;
- batch normalization is folded into the convolutions;
- the scores are spread out, see SCORE_SCALE. This does not change their order.

Run through `make rtmdet-model`.
"""

from __future__ import annotations

import argparse
import hashlib
import pickle
import sys
from collections import OrderedDict
from pathlib import Path

import numpy as np
import onnx
from onnx import TensorProto, helper, numpy_helper

SOURCE = "https://download.openmmlab.com/mmdetection/v3.0/rtmdet/rtmdet_tiny_8xb32-300e_coco/rtmdet_tiny_8xb32-300e_coco_20220902_112414-78e30dcc.pth"
SOURCE_SHA256 = "78e30dcce0c6f594eaff0d6977b84b4103688b4aff0ad1aa16008a8cc854a7fb"

INPUT_SIZE = 640
CLASSES = 80
STRIDES = (8, 16, 32)

# MMDetection's default for a normalization layer whose configuration names
# none, as in the RTMDet configurations.
BATCH_NORM_EPSILON = 1e-5

# RTMDet is trained to score a box by how well it fits, which leaves most scores
# near the middle. A score p becomes sigmoid(SCORE_SCALE * logit(p) + SCORE_SHIFT),
# so that detect.score_threshold has a useful range: of the people the model
# finds in COCO val2017, 90% are right at a threshold of 0.3 and 98% at 0.65.
# The two numbers follow from those two percentages.
SCORE_SCALE = 2.0
SCORE_SHIFT = 0.08

NOTICE = (
    "RTMDet-tiny, trained on COCO, Copyright 2018-2023 OpenMMLab. All rights reserved. "
    "https://github.com/open-mmlab/mmdetection/tree/v3.3.0/configs/rtmdet, "
    "licensed under the Apache License, Version 2.0. "
    "Changed by the Vedetta project: converted to ONNX, with the input normalization and "
    "the box decoding built in and the scores rescaled."
)


class Storage:
    """Stands in for a PyTorch storage type while the checkpoint is read."""

    def __init__(self, dtype: str):
        self.dtype = np.dtype(dtype)


class CheckpointReader(pickle.Unpickler):
    """Reads a checkpoint in PyTorch's older format as NumPy arrays.

    A pickle can name any function for the reader to call. This one resolves
    the few names that describe tensors, and leaves out the training log.
    """

    def __init__(self, file):
        super().__init__(file)
        self.storages: dict[str, tuple[np.dtype, int]] = {}
        self.tensors: list[tuple[str, int, tuple, tuple]] = []

    def find_class(self, module: str, name: str):
        allowed = {
            ("collections", "OrderedDict"): OrderedDict,
            ("torch._utils", "_rebuild_tensor_v2"): self.tensor,
            ("torch", "FloatStorage"): Storage("<f4"),
            ("torch", "LongStorage"): Storage("<i8"),
        }
        return allowed.get((module, name), Ignored)

    def persistent_load(self, saved):
        kind, storage, key, _device, count, *_ = saved
        if kind != "storage" or not isinstance(storage, Storage):
            raise pickle.UnpicklingError(f"unexpected reference to {kind}")
        self.storages[key] = (storage.dtype, count)
        return key

    def tensor(self, key, offset, shape, strides, *_):
        return Tensor(key, offset, shape, strides)


class Ignored:
    """Takes the place of everything in the checkpoint that is not a tensor."""

    def __new__(cls, *_args, **_kwargs):
        return super().__new__(cls)

    def __setstate__(self, _state):
        pass


class Tensor:
    def __init__(self, key, offset, shape, strides):
        self.key, self.offset, self.shape, self.strides = key, offset, shape, strides

    def array(self, storage: np.ndarray) -> np.ndarray:
        step = storage.itemsize
        return np.ascontiguousarray(
            np.lib.stride_tricks.as_strided(
                storage[self.offset :], self.shape, [s * step for s in self.strides], writeable=False
            )
        )


def read_checkpoint(path: Path) -> dict[str, np.ndarray]:
    """Returns the weights of the checkpoint by name."""
    with path.open("rb") as file:
        for _ in range(3):  # format number, version and byte order
            CheckpointReader(file).load()
        reader = CheckpointReader(file)
        weights = reader.load()["state_dict"]
        arrays = {}
        for key in CheckpointReader(file).load():
            dtype, count = reader.storages[key]
            if int.from_bytes(file.read(8), "little") != count:
                raise SystemExit(f"{path} does not hold the weights it lists")
            arrays[key] = np.frombuffer(file.read(count * dtype.itemsize), dtype)
    return {name: tensor.array(arrays[tensor.key]) for name, tensor in weights.items()}


class Network:
    """Builds the ONNX graph, taking each layer's weights by its name."""

    def __init__(self, weights: dict[str, np.ndarray]):
        self.weights = weights
        self.unused = {name for name in weights if not name.endswith("num_batches_tracked")}
        self.nodes: list[onnx.NodeProto] = []
        self.initializers: list[onnx.TensorProto] = []

    def weight(self, name: str) -> np.ndarray:
        self.unused.discard(name)
        return self.weights[name]

    def constant(self, name: str, value: np.ndarray) -> str:
        self.initializers.append(numpy_helper.from_array(value, name))
        return name

    def add(self, op_type: str, inputs: list[str], name: str, **attributes) -> str:
        self.nodes.append(helper.make_node(op_type, inputs, [name], name, **attributes))
        return name

    def convolve(self, x: str, name: str, weight: np.ndarray, bias: np.ndarray, stride=1, groups=1) -> str:
        size = weight.shape[-1]
        return self.add(
            "Conv",
            [x, self.constant(f"{name}.weight", weight), self.constant(f"{name}.bias", bias)],
            name,
            kernel_shape=[size, size],
            strides=[stride, stride],
            pads=[size // 2] * 4,
            group=groups,
        )

    def silu(self, x: str) -> str:
        return self.add("Mul", [x, self.add("Sigmoid", [x], f"{x}/sigmoid")], f"{x}/silu")

    def conv(self, x: str, name: str, stride=1, groups=1) -> str:
        """A convolution, its batch normalization and the activation."""
        weight = self.weight(f"{name}.conv.weight")
        scale, shift, mean, variance = (
            self.weight(f"{name}.bn.{part}") for part in ("weight", "bias", "running_mean", "running_var")
        )
        gain = scale / np.sqrt(variance + BATCH_NORM_EPSILON)
        return self.silu(
            self.convolve(x, name, weight * gain[:, None, None, None], shift - mean * gain, stride, groups)
        )

    def separable_conv(self, x: str, name: str) -> str:
        channels = self.weights[f"{name}.depthwise_conv.conv.weight"].shape[0]
        return self.conv(self.conv(x, f"{name}.depthwise_conv", groups=channels), f"{name}.pointwise_conv")

    def attention(self, x: str, name: str) -> str:
        """Weighs the channels by their mean over the image. The weights go
        through a hard sigmoid, which is x / 6 + 0.5 limited to 0 and 1; the
        convolution before it includes the scaling."""
        mean = self.add("GlobalAveragePool", [x], f"{name}/mean")
        weight, bias = (self.weight(f"{name}.fc.{part}") for part in ("weight", "bias"))
        scaled = self.convolve(mean, f"{name}.fc", weight / 6, bias / 6 + 0.5)
        return self.add("Mul", [x, self.add("Clip", [scaled, "zero", "one"], f"{name}/gate")], name)

    def csp_layer(self, x: str, name: str, add_identity: bool, attention: bool) -> str:
        short = self.conv(x, f"{name}.short_conv")
        main = self.conv(x, f"{name}.main_conv")
        block = self.separable_conv(self.conv(main, f"{name}.blocks.0.conv1"), f"{name}.blocks.0.conv2")
        if add_identity:
            block = self.add("Add", [block, main], f"{name}.blocks.0")
        joined = self.concat([block, short], f"{name}/concat")
        if attention:
            joined = self.attention(joined, f"{name}.attention")
        return self.conv(joined, f"{name}.final_conv")

    def spatial_pyramid(self, x: str, name: str) -> str:
        x = self.conv(x, f"{name}.conv1")
        pools = [
            self.add("MaxPool", [x], f"{name}/pool{k}", kernel_shape=[k, k], strides=[1, 1], pads=[k // 2] * 4)
            for k in (5, 9, 13)
        ]
        return self.conv(self.concat([x, *pools], f"{name}/concat"), f"{name}.conv2")

    def concat(self, inputs: list[str], name: str, axis=1) -> str:
        return self.add("Concat", inputs, name, axis=axis)

    def backbone(self, x: str) -> list[str]:
        for i, stride in enumerate((2, 1, 1)):
            x = self.conv(x, f"backbone.stem.{i}", stride)
        features = []
        for stage in range(1, 5):
            name = f"backbone.stage{stage}"
            last = stage == 4
            x = self.conv(x, f"{name}.0", stride=2)
            if last:
                x = self.spatial_pyramid(x, f"{name}.1")
            x = self.csp_layer(x, f"{name}.{2 if last else 1}", add_identity=not last, attention=True)
            features.append(x)
        return features[1:]

    def neck(self, features: list[str]) -> list[str]:
        scales = self.constant("neck/scales", np.array([1, 1, 2, 2], np.float32))
        inner = features[-1]
        lateral = []
        for i, feature in enumerate(reversed(features[:-1])):
            inner = self.conv(inner, f"neck.reduce_layers.{i}")
            lateral.insert(0, inner)
            larger = self.add(
                "Resize",
                [inner, "", scales],
                f"neck/upsample{i}",
                mode="nearest",
                coordinate_transformation_mode="asymmetric",
                nearest_mode="floor",
            )
            joined = self.concat([larger, feature], f"neck/top_down{i}")
            inner = self.csp_layer(joined, f"neck.top_down_blocks.{i}", add_identity=False, attention=False)
        outputs = [inner]
        for i, feature in enumerate(lateral):
            smaller = self.conv(outputs[-1], f"neck.downsamples.{i}", stride=2)
            joined = self.concat([smaller, feature], f"neck/bottom_up{i}")
            outputs.append(self.csp_layer(joined, f"neck.bottom_up_blocks.{i}", add_identity=False, attention=False))
        return [self.conv(x, f"neck.out_convs.{i}") for i, x in enumerate(outputs)]

    def branch(self, x: str, name: str, level: int) -> str:
        for i in range(2):
            x = self.conv(x, f"bbox_head.{name}.{level}.{i}")
        return x

    def head(self, features: list[str]) -> str:
        boxes, scores = [], []
        for level, (feature, stride) in enumerate(zip(features, STRIDES)):
            columns = (INPUT_SIZE // stride) ** 2

            name = f"bbox_head.rtm_cls.{level}"
            logits = self.convolve(
                self.branch(feature, "cls_convs", level),
                name,
                self.weight(f"{name}.weight") * np.float32(SCORE_SCALE),
                self.weight(f"{name}.bias") * np.float32(SCORE_SCALE) + np.float32(SCORE_SHIFT),
            )
            scores.append(self.reshape(self.add("Sigmoid", [logits], f"{name}/sigmoid"), (1, CLASSES, columns)))

            # The network predicts how far each edge is from the candidate's
            # point, in strides and in the order left, top, right, bottom.
            name = f"bbox_head.rtm_reg.{level}"
            center_and_size = stride * np.array(
                [[-0.5, 0, 0.5, 0], [0, -0.5, 0, 0.5], [1, 0, 1, 0], [0, 1, 0, 1]], np.float32
            )
            regression = self.convolve(
                self.branch(feature, "reg_convs", level),
                name,
                np.tensordot(center_and_size, self.weight(f"{name}.weight"), 1),
                center_and_size @ self.weight(f"{name}.bias"),
            )
            boxes.append(self.reshape(regression, (1, 4, columns)))
        points = self.constant("points", candidate_points())
        placed = self.add("Add", [self.concat(boxes, "boxes/concat", axis=2), points], "boxes")
        return self.concat([placed, self.concat(scores, "scores", axis=2)], "output0")

    def reshape(self, x: str, shape: tuple[int, ...]) -> str:
        return self.add("Reshape", [x, self.constant(f"{x}/shape", np.array(shape, np.int64))], f"{x}/reshape")

    def normalize(self, image: str) -> str:
        """Turns an RGB image from 0 to 1 into the network's normalized image.

        The checkpoint holds the mean and deviation of images from 0 to 255 in
        BGR order. The channels stay in RGB order here; the first convolution
        has its weights reordered to match.
        """
        mean, deviation = (
            self.weight(f"data_preprocessor.{part}")[::-1].reshape(1, 3, 1, 1) for part in ("mean", "std")
        )
        gain = self.constant("normalize/gain", (255 / deviation).astype(np.float32))
        shift = self.constant("normalize/shift", (-mean / deviation).astype(np.float32))
        return self.add("Add", [self.add("Mul", [image, gain], "normalize/scaled"), shift], "normalize")

    def model(self) -> onnx.ModelProto:
        self.constant("zero", np.array(0, np.float32))
        self.constant("one", np.array(1, np.float32))
        first = "backbone.stem.0.conv.weight"
        self.weights[first] = self.weights[first][:, ::-1].copy()
        output = self.head(self.neck(self.backbone(self.normalize("images"))))
        if self.unused:
            raise SystemExit(f"weights without a layer: {sorted(self.unused)[:5]}")
        candidates = sum((INPUT_SIZE // stride) ** 2 for stride in STRIDES)
        graph = helper.make_graph(
            self.nodes,
            "rtmdet-tiny",
            [helper.make_tensor_value_info("images", TensorProto.FLOAT, [1, 3, INPUT_SIZE, INPUT_SIZE])],
            [helper.make_tensor_value_info(output, TensorProto.FLOAT, [1, 4 + CLASSES, candidates])],
            self.initializers,
        )
        model = helper.make_model(graph, opset_imports=[helper.make_opsetid("", 17)], producer_name="vedetta", doc_string=NOTICE, ir_version=8)
        onnx.checker.check_model(model, full_check=True)
        return model


def candidate_points() -> np.ndarray:
    """The point each candidate's box is relative to: the top left corner of its
    cell. The rows for the box size stay zero."""
    levels = []
    for stride in STRIDES:
        along = np.arange(0, INPUT_SIZE, stride, dtype=np.float32)
        y, x = np.meshgrid(along, along, indexing="ij")
        levels.append(np.stack([x.ravel(), y.ravel(), np.zeros(x.size), np.zeros(x.size)]))
    return np.concatenate(levels, axis=1)[None].astype(np.float32)


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("source", type=Path, help="the checkpoint OpenMMLab publishes")
    parser.add_argument("output", type=Path, help="ONNX model to write")
    args = parser.parse_args()

    if hashlib.sha256(args.source.read_bytes()).hexdigest() != SOURCE_SHA256:
        raise SystemExit(f"{args.source} is not the checkpoint this script was written for; download it from {SOURCE}")
    model = Network(read_checkpoint(args.source)).model()
    data = model.SerializeToString(deterministic=True)
    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.write_bytes(data)
    print(f"{hashlib.sha256(data).hexdigest()}  {args.output} ({len(data)} bytes)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
