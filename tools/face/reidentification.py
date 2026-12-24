"""Convert Intel's face-reidentification-retail-0095 from OpenVINO IR to ONNX.

Vedetta compares faces with this model. Intel publishes it, under the Apache
License 2.0, only as an OpenVINO network: an .xml file with the layers and a
.bin file with the weights. This script translates that network layer by layer
and leaves the weights as they are, so the result computes the same function.
It is checked against OpenVINO before it is written.

Run through `make face-model`.
"""

from __future__ import annotations

import argparse
import hashlib
import sys
import xml.etree.ElementTree as ET
from pathlib import Path

import numpy as np
import onnx
import onnxruntime as ort
import openvino as ov
from onnx import TensorProto, helper, numpy_helper

NAME = "face-reidentification-retail-0095"
SOURCE = f"https://storage.openvinotoolkit.org/repositories/open_model_zoo/2023.0/models_bin/1/{NAME}/FP32/"
SOURCE_SHA256 = {
    ".xml": "6cf60c341452155e35c467510c6c50a96ade5b2bd8f88c5a90902e905d8a80c3",
    ".bin": "21319b95e54181857f99e22dc32ec89770eca2969a1432cfa1594bffc94edd62",
}

# The license asks that a changed file says so.
NOTICE = (
    f"{NAME} from the Open Model Zoo, Copyright (c) 2023-2024 Intel Corporation, "
    "licensed under the Apache License, Version 2.0. "
    "Changed by the Vedetta project: converted from OpenVINO IR to ONNX."
)

INPUT_SHAPE = [1, 3, 128, 128]
EMBEDDING = 256

# How far a value of the vector may move. Both run the same arithmetic, so what
# remains is rounding. The values themselves are around one.
TOLERANCE = 1e-4

BINARY = {"Add": "Add", "Multiply": "Mul", "PReLU": "PRelu"}


def integers(text: str) -> list[int]:
    return [int(part) for part in text.split(",")] if text else []


def translate(xml: bytes, weights: bytes) -> onnx.ModelProto:
    """Writes one ONNX node for each layer of the network."""
    network = ET.fromstring(xml)
    sources = {
        (edge.get("to-layer"), edge.get("to-port")): edge.get("from-layer") for edge in network.find("edges")
    }
    nodes: list[onnx.NodeProto] = []
    initializers: dict[str, np.ndarray] = {}
    # What each layer produces: the name of a tensor, or the value of a constant.
    produced: dict[str, str | np.ndarray] = {}

    def tensor(value: str | np.ndarray, name: str) -> str:
        if isinstance(value, str):
            return value
        initializers[name] = value
        return name

    for layer in network.find("layers"):
        number, kind = layer.get("id"), layer.get("type")
        data = layer.find("data").attrib if layer.find("data") is not None else {}
        ports = layer.find("input")
        inputs = [produced[sources[number, port.get("id")]] for port in (ports if ports is not None else [])]
        output = f"layer{number}"
        produced[number] = output

        if kind == "Parameter":
            if integers(data["shape"]) != INPUT_SHAPE:
                raise SystemExit(f"unexpected input shape {data['shape']}")
            produced[number] = "input"
        elif kind == "Const":
            if data["element_type"] != "f32":
                raise SystemExit(f"unexpected element type {data['element_type']}")
            count, offset = int(data["size"]) // 4, int(data["offset"])
            produced[number] = np.frombuffer(weights, "<f4", count, offset).reshape(integers(data["shape"]))
        elif kind in ("Convolution", "GroupConvolution"):
            kernel, group = inputs[1], 1
            if kind == "GroupConvolution":
                group, per_group, *rest = kernel.shape
                kernel = kernel.reshape(group * per_group, *rest)
            nodes.append(
                helper.make_node(
                    "Conv",
                    [inputs[0], tensor(kernel, f"{output}/weights")],
                    [output],
                    output,
                    kernel_shape=list(kernel.shape[2:]),
                    strides=integers(data["strides"]),
                    dilations=integers(data["dilations"]),
                    pads=integers(data["pads_begin"]) + integers(data["pads_end"]),
                    group=group,
                )
            )
        elif kind in BINARY:
            names = [tensor(value, f"{output}/constant{i}") for i, value in enumerate(inputs)]
            nodes.append(helper.make_node(BINARY[kind], names, [output], output))
        elif kind == "Sigmoid":
            nodes.append(helper.make_node("Sigmoid", inputs, [output], output))
        elif kind == "AvgPool":
            size = [int(dim.text) for dim in ports[0]][2:]
            if integers(data["kernel"]) != size:
                raise SystemExit("unexpected average that does not cover the whole picture")
            nodes.append(helper.make_node("GlobalAveragePool", inputs, [output], output))
        elif kind == "Result":
            nodes.append(helper.make_node("Flatten", inputs, ["embedding"], "embedding", axis=1))
        else:
            raise SystemExit(f"unexpected layer type {kind}")

    join_biases(nodes, initializers)
    graph = helper.make_graph(
        nodes,
        NAME,
        [helper.make_tensor_value_info("input", TensorProto.FLOAT, INPUT_SHAPE)],
        [helper.make_tensor_value_info("embedding", TensorProto.FLOAT, [1, EMBEDDING])],
        [numpy_helper.from_array(value, name) for name, value in initializers.items()],
    )
    model = helper.make_model(
        graph, opset_imports=[helper.make_opsetid("", 13)], producer_name="vedetta", doc_string=NOTICE, ir_version=8
    )
    helper.set_model_props(model, {"license": "Apache-2.0", "source": SOURCE})
    onnx.checker.check_model(model, full_check=True)
    return model


def join_biases(nodes: list[onnx.NodeProto], initializers: dict[str, np.ndarray]) -> None:
    """Gives a convolution the bias that the network adds in a layer of its own."""
    producers = {node.output[0]: node for node in nodes}
    uses: dict[str, int] = {}
    for node in nodes:
        for name in node.input:
            uses[name] = uses.get(name, 0) + 1
    for add in [node for node in nodes if node.op_type == "Add"]:
        convolution, bias = producers.get(add.input[0]), initializers.get(add.input[1])
        if convolution is None or bias is None or convolution.op_type != "Conv" or uses[add.input[0]] != 1:
            continue
        if bias.ndim != 4 or bias.size != bias.shape[1]:
            continue
        initializers[add.input[1]] = bias.reshape(-1)
        convolution.input.append(add.input[1])
        convolution.output[0] = add.output[0]
        nodes.remove(add)


def largest_difference(source: Path, model: bytes) -> float:
    """Compares the vectors of both networks for flat pictures and for noise."""
    after = ort.InferenceSession(model, providers=["CPUExecutionProvider"])
    core = ov.Core()
    # The default on some processors is half precision.
    before = core.compile_model(core.read_model(source), "CPU", {"INFERENCE_PRECISION_HINT": "f32"})
    rng = np.random.default_rng(1)
    pictures = [np.full(INPUT_SHAPE, 127, np.float32)]
    pictures += [rng.uniform(0, 255, INPUT_SHAPE).astype(np.float32) for _ in range(4)]
    pictures += [np.kron(rng.uniform(0, 255, (1, 3, 8, 8)), np.ones((16, 16))).astype(np.float32) for _ in range(4)]
    worst = 0.0
    for picture in pictures:
        want = np.asarray(before(picture)[before.output(0)]).reshape(-1)
        got = after.run(None, {"input": picture})[0].reshape(-1)
        if want.shape != (EMBEDDING,) or got.shape != want.shape:
            raise SystemExit(f"unexpected vector of {want.shape} and {got.shape} values")
        worst = max(worst, float(np.abs(want - got).max()))
    return worst


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("source", type=Path, help=f"{NAME}.xml, with {NAME}.bin beside it")
    parser.add_argument("output", type=Path)
    args = parser.parse_args()

    parts = {}
    for suffix, want in SOURCE_SHA256.items():
        path = args.source.with_suffix(suffix)
        parts[suffix] = path.read_bytes()
        got = hashlib.sha256(parts[suffix]).hexdigest()
        if got != want:
            raise SystemExit(f"{path} has SHA-256 {got}, want {want}; download it from {SOURCE}")

    model = translate(parts[".xml"], parts[".bin"]).SerializeToString(deterministic=True)
    worst = largest_difference(args.source, model)
    if not worst <= TOLERANCE:
        raise SystemExit(f"the converted model differs by {worst:g}, more than {TOLERANCE:g}")
    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.write_bytes(model)
    print(f"{args.output}: {len(model)} bytes, SHA-256 {hashlib.sha256(model).hexdigest()}, largest difference {worst:.2g}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
