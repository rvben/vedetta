"""Rewrites shared by the scripts that prepare detection transformers.

These models select their best proposals with TopK and GatherElements, which
the Core ML translation refuses, and return boxes and class logits separately.
The helpers here express the selection as matrix arithmetic, join the outputs
and check the result against the original.
"""

from __future__ import annotations

import argparse
import hashlib
from collections.abc import Callable
from pathlib import Path

import numpy as np
import onnx
import onnxruntime as ort
from onnx import TensorProto, helper, numpy_helper, shape_inference
from onnxsim import simplify

OUTPUT_NAME = "detections"

# Turns any difference two distinct float32 scores can have into at least 1.
STEP_GAIN = 1e30

# How far an output may move. The rewrites compute the same function, so what
# remains is rounding.
TOLERANCE = 1e-2


class Graph:
    """An ONNX graph with the lookups and edits the rewrites need."""

    def __init__(self, model: onnx.ModelProto):
        self.model = shape_inference.infer_shapes(model, data_prop=True)
        self.graph = self.model.graph
        # A constant may be a node as well as an initializer; keep one form.
        for node in [n for n in self.graph.node if n.op_type == "Constant"]:
            value = numpy_helper.to_array(attribute(node, "value"))
            self.graph.initializer.append(numpy_helper.from_array(value, node.output[0]))
            self.graph.node.remove(node)
        values = [*self.graph.value_info, *self.graph.input, *self.graph.output]
        self.shapes = {
            v.name: [d.dim_value for d in v.type.tensor_type.shape.dim] for v in values
        }
        self.constants = {i.name: numpy_helper.to_array(i) for i in self.graph.initializer}
        self.shapes.update({name: list(c.shape) for name, c in self.constants.items()})
        self.count = 0

    def nodes(self, op_type: str) -> list[onnx.NodeProto]:
        return [n for n in self.graph.node if n.op_type == op_type]

    def producer(self, name: str) -> onnx.NodeProto:
        return next(n for n in self.graph.node if name in n.output)

    def consumers(self, name: str) -> list[onnx.NodeProto]:
        return [n for n in self.graph.node if name in n.input]

    def constant(self, value: np.ndarray) -> str:
        self.count += 1
        name = f"vedetta_const_{self.count}"
        self.graph.initializer.append(numpy_helper.from_array(value, name))
        return name

    def replace(self, old: list[onnx.NodeProto], new: list[onnx.NodeProto]) -> None:
        """Puts new where the last of old stood and drops old."""
        at = max(i for i, n in enumerate(self.graph.node) if any(n is o for o in old))
        self.graph.node.insert(at + 1, new[0])
        for offset, node in enumerate(new[1:], start=2):
            self.graph.node.insert(at + offset, node)
        for node in old:
            self.graph.node.remove(node)


def attribute(node: onnx.NodeProto, name: str):
    return next(helper.get_attribute_value(a) for a in node.attribute if a.name == name)


def int64(*values: int) -> np.ndarray:
    return np.array(values, np.int64)


def selection_matrix(g: Graph, scores: str, batch: int, count: int, best: int, prefix: str) -> tuple[list[onnx.NodeProto], str]:
    """Builds the (batch, best, count) matrix that picks the highest scores.

    An entry's rank is the number of entries that beat it: those with a higher
    score, and those with an equal score and a lower index, which is the order
    TopK uses. Row k of the matrix has its one at the entry of rank k, so
    multiplying it with a value per entry lists the best ones in order.

    Every pair is compared once, by the entry with the lower index: it is
    beaten by the later ones that score higher, and beats the others.
    """
    zero, one = (g.constant(np.array(v, np.float32)) for v in (0, 1))
    gain = g.constant(np.array(STEP_GAIN, np.float32))
    index = np.arange(count, dtype=np.float32)
    row_index = g.constant(index.reshape(1, 1, count))
    column_index = g.constant(index.reshape(1, count, 1))
    slots = g.constant(index[:best].reshape(1, best, 1))

    def name(output: str) -> str:
        return f"{prefix}/{output}"

    def node(op: str, inputs: list[str], output: str, **attrs) -> onnx.NodeProto:
        return helper.make_node(op, inputs, [name(output)], name(output), **attrs)

    nodes = [
        node("Reshape", [scores, g.constant(int64(batch, count, 1))], "column"),
        node("Reshape", [scores, g.constant(int64(batch, 1, count))], "row"),
        node("Sub", [name("row"), name("column")], "lead"),
        node("Mul", [name("lead"), gain], "lead_steep"),
        node("Clip", [name("lead_steep"), zero, one], "above"),
        node("Sub", [row_index, column_index], "offset"),
        node("Clip", [name("offset"), zero, one], "later"),
        node("Mul", [name("above"), name("later")], "later_above"),
        node("ReduceSum", [name("later_above"), g.constant(int64(2))], "lost", keepdims=0),
        node("ReduceSum", [name("later_above"), g.constant(int64(1))], "won", keepdims=0),
        node("Sub", [name("lost"), name("won")], "balance"),
        node("Reshape", [name("balance"), g.constant(int64(batch, 1, count))], "balance_row"),
        node("Add", [name("balance_row"), row_index], "rank"),
        node("Sub", [name("rank"), slots], "after"),
        node("Sub", [slots, name("rank")], "before"),
        node("Max", [name("after"), name("before")], "distance"),
        node("Sub", [one, name("distance")], "nearness"),
        node("Relu", [name("nearness")], "matrix"),
    ]
    return nodes, name("matrix")


def select_proposals(g: Graph, topk: onnx.NodeProto, best: int) -> None:
    """Replaces the TopK over all proposals, and the Tile and GatherElements
    that fetch what belongs to the winners, with a selection matrix."""
    (unsqueeze,) = g.consumers(topk.output[1])
    tiles = g.consumers(unsqueeze.output[0])
    gathers = [n for tile in tiles for n in g.consumers(tile.output[0])]
    if (
        not gathers
        or g.consumers(topk.output[0])
        or any(n.op_type != "Tile" for n in tiles)
        or any(n.op_type != "GatherElements" or attribute(n, "axis") != 1 for n in gathers)
    ):
        raise SystemExit("unexpected proposal selection")

    batch, count = g.shapes[topk.input[0]]
    nodes, matrix = selection_matrix(g, topk.input[0], batch, count, best, "select")
    g.replace([topk], nodes)
    for gather in gathers:
        g.replace([gather], [helper.make_node("MatMul", [matrix, gather.input[0]], list(gather.output))])
    for node in [unsqueeze, *tiles]:
        g.graph.node.remove(node)


def prepare(
    source: onnx.ModelProto, input_size: int, queries: int, classes: int, rewrite: Callable[[Graph], None]
) -> onnx.ModelProto:
    """Fixes the input size, applies the rewrites and joins the outputs."""
    name = source.graph.input[0].name
    fixed, ok = simplify(source, overwrite_input_shapes={name: [1, 3, input_size, input_size]})
    if not ok:
        raise SystemExit("the simplified model does not match the original")
    g = Graph(fixed)
    rewrite(g)

    g.graph.node.append(helper.make_node("Concat", ["pred_boxes", "logits"], [OUTPUT_NAME], axis=2))
    del g.graph.output[:]
    g.graph.output.append(
        helper.make_tensor_value_info(OUTPUT_NAME, TensorProto.FLOAT, [1, queries, 4 + classes])
    )

    # Shapes recorded before the rewrites no longer hold.
    del g.graph.value_info[:]
    used = {name for n in g.graph.node for name in n.input}
    for initializer in [i for i in g.graph.initializer if i.name not in used]:
        g.graph.initializer.remove(initializer)
    model = shape_inference.infer_shapes(g.model, strict_mode=True, data_prop=True)
    onnx.checker.check_model(model, full_check=True)
    deep = [v.name for v in model.graph.value_info if len(v.type.tensor_type.shape.dim) > 5]
    if deep:
        raise SystemExit(f"tensors with more than five dimensions remain: {deep}")
    return model


def largest_difference(source: Path, prepared: bytes, input_size: int, low: float, high: float) -> float:
    """Compares both models on structured images and on noise, whose values
    run from about low to high."""
    options = ort.SessionOptions()
    options.intra_op_num_threads = 2
    before = ort.InferenceSession(str(source), options, providers=["CPUExecutionProvider"])
    after = ort.InferenceSession(prepared, options, providers=["CPUExecutionProvider"])
    rng = np.random.default_rng(1)
    middle, spread = (low + high) / 2, (high - low) / 4
    ramp = np.linspace(low, high, input_size, dtype=np.float32)
    cell = input_size // 8
    images = [
        np.broadcast_to(ramp, (3, input_size, input_size)),
        np.kron(rng.normal(middle, spread, size=(3, 8, 8)), np.ones((cell, cell))).astype(np.float32),
        rng.normal(middle, spread, size=(3, input_size, input_size)).astype(np.float32),
    ]
    worst = 0.0
    for image in images:
        pixels = np.ascontiguousarray(image)[None]
        want = np.concatenate(before.run(["pred_boxes", "logits"], {before.get_inputs()[0].name: pixels}), axis=2)
        got = after.run(None, {after.get_inputs()[0].name: pixels})[0]
        # A NaN compares false against any bound, so it has to be refused by
        # name or it would pass as agreement.
        if not (np.isfinite(want).all() and np.isfinite(got).all()):
            raise SystemExit("a model returned values that are not finite")
        worst = max(worst, float(np.abs(want - got).max()))
    return worst


def main(
    description: str,
    input_size: int,
    queries: int,
    classes: int,
    pixel_range: tuple[float, float],
    rewrite: Callable[[Graph], None],
) -> int:
    parser = argparse.ArgumentParser(description=description)
    parser.add_argument("source", type=Path, help="published ONNX export")
    parser.add_argument("out", type=Path, help="prepared model to write")
    args = parser.parse_args()

    model = prepare(onnx.load(args.source), input_size, queries, classes, rewrite)
    data = model.SerializeToString()
    difference = largest_difference(args.source, data, input_size, *pixel_range)
    if not difference <= TOLERANCE:
        raise SystemExit(f"prepared model differs from the original by {difference}")

    args.out.parent.mkdir(parents=True, exist_ok=True)
    args.out.write_bytes(data)
    print(f"operators: {', '.join(sorted({n.op_type for n in model.graph.node}))}")
    print(f"largest output difference: {difference:.2g}")
    print(f"{args.out}  {len(data)} bytes  sha256 {hashlib.sha256(data).hexdigest()}")
    return 0
