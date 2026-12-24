"""Prepare the published RF-DETR nano ONNX export for Vedetta's backends.

The published export accepts any input size, returns two outputs and contains
operators the Core ML translation refuses. This script writes an equivalent
model that every backend can run:

- the input is fixed at 1x3x384x384 and shape arithmetic is folded away;
- tensors have at most five dimensions, the most Core ML allows;
- the best-300 proposal selection is expressed as matrix arithmetic in place
  of TopK and GatherElements;
- boxes and class logits are joined into one (1, 300, 95) output.

The result is checked against the original before it is written.

Run through `make rfdetr-model`.
"""

from __future__ import annotations

import argparse
import hashlib
import sys
from pathlib import Path

import numpy as np
import onnx
import onnxruntime as ort
from onnx import TensorProto, helper, numpy_helper, shape_inference
from onnxsim import simplify

INPUT_SIZE = 384
QUERIES = 300
CLASSES = 91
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


def flatten_window_transposes(g: Graph) -> None:
    """Rewrites (1,a,b,c,d,e) -> (1,a,c,b,d,e) as a transpose of (a,b,c,d*e).

    This is how the backbone moves between the image and its attention windows.
    The final reshape already names the shape it wants, so it stays as it is.
    """
    for transpose in g.nodes("Transpose"):
        shape = g.shapes[transpose.input[0]]
        if len(shape) != 6:
            continue
        reshape = g.producer(transpose.input[0])
        if (
            list(attribute(transpose, "perm")) != [0, 1, 3, 2, 4, 5]
            or shape[0] != 1
            or reshape.op_type != "Reshape"
            or len(g.consumers(transpose.input[0])) != 1
            or any(n.op_type != "Reshape" for n in g.consumers(transpose.output[0]))
        ):
            raise SystemExit(f"unexpected six-dimensional transpose {transpose.name}")
        _, a, b, c, d, e = shape
        flat = f"{transpose.name}_flat"
        g.replace(
            [reshape, transpose],
            [
                helper.make_node("Reshape", [reshape.input[0], g.constant(int64(a, b, c, d * e))], [flat]),
                helper.make_node("Transpose", [flat], list(transpose.output), perm=[0, 2, 1, 3]),
            ],
        )


def flatten_deformable_attention(g: Graph) -> None:
    """Drops the batch and feature-level axes, both of size one, from the
    decoder's sampling points: (1, queries, heads, 1, points, 2) becomes
    (queries, heads, points, 2)."""
    for unsqueeze in g.nodes("Unsqueeze"):
        if g.shapes[unsqueeze.output[0]] != [1, QUERIES, 1, 1, 1, 4]:
            continue
        for part in g.consumers(unsqueeze.output[0]):
            if part.op_type != "Slice" or g.constants[part.input[3]].tolist() != [5]:
                raise SystemExit(f"unexpected use of the reference boxes in {part.name}")
            part.input[3] = g.constant(int64(3))
        g.replace(
            [unsqueeze],
            [helper.make_node("Reshape", [unsqueeze.input[0], g.constant(int64(QUERIES, 1, 1, 4))], list(unsqueeze.output))],
        )

    for reshape in g.nodes("Reshape"):
        shape = g.shapes.get(reshape.output[0], [])
        if len(shape) == 6 and shape[:2] == [1, QUERIES] and shape[3] == 1:
            _, queries, heads, _, points, xy = shape
            reshape.input[1] = g.constant(int64(queries, heads, points, xy))

    for gather in g.nodes("Gather"):
        if len(g.shapes[gather.input[0]]) != 6:
            continue
        (transpose,) = g.consumers(gather.output[0])
        if attribute(gather, "axis") != 3 or list(attribute(transpose, "perm")) != [0, 2, 1, 3, 4]:
            raise SystemExit(f"unexpected feature-level selection {gather.name}")
        g.replace(
            [gather, transpose],
            [helper.make_node("Transpose", [gather.input[0]], list(transpose.output), perm=[1, 0, 2, 3])],
        )


def select_proposals_by_rank(g: Graph) -> None:
    """Replaces TopK, Tile and GatherElements with a selection matrix.

    A proposal's rank is the number of proposals that beat it: those with a
    higher score, and those with an equal score and a lower index, which is the
    order TopK uses. Row k of the matrix has its one at the proposal of rank k,
    so multiplying it with the boxes lists the best ones in order.
    """
    (topk,) = g.nodes("TopK")
    (gather,) = g.nodes("GatherElements")
    (unsqueeze,) = g.consumers(topk.output[1])
    (tile,) = g.consumers(unsqueeze.output[0])
    if gather.input[1] != tile.output[0] or attribute(gather, "axis") != 1 or g.consumers(topk.output[0]):
        raise SystemExit("unexpected proposal selection")
    count = g.shapes[topk.input[0]][1]

    zero, one = (g.constant(np.array(v, np.float32)) for v in (0, 1))
    gain = g.constant(np.array(STEP_GAIN, np.float32))
    lower_index = g.constant(np.tril(np.ones((1, count, count), np.float32), -1))
    slots = g.constant(np.arange(QUERIES, dtype=np.float32).reshape(1, QUERIES, 1))

    def node(op: str, inputs: list[str], output: str, **attrs) -> onnx.NodeProto:
        return helper.make_node(op, inputs, [f"select/{output}"], f"select/{output}", **attrs)

    g.replace(
        [topk, unsqueeze, tile, gather],
        [
            node("Reshape", [topk.input[0], g.constant(int64(1, count, 1))], "column"),
            node("Reshape", [topk.input[0], g.constant(int64(1, 1, count))], "row"),
            node("Sub", ["select/row", "select/column"], "lead"),
            node("Mul", ["select/lead", gain], "lead_steep"),
            node("Clip", ["select/lead_steep", zero, one], "above"),
            node("Transpose", ["select/above"], "below", perm=[0, 2, 1]),
            node("Sub", [lower_index, "select/above"], "tie_or_above"),
            node("Sub", ["select/tie_or_above", "select/below"], "tie_only"),
            node("Clip", ["select/tie_only", zero, one], "tie"),
            node("Add", ["select/above", "select/tie"], "beats"),
            node("ReduceSum", ["select/beats", g.constant(int64(2))], "rank", keepdims=0),
            node("Reshape", ["select/rank", g.constant(int64(1, 1, count))], "rank_row"),
            node("Sub", ["select/rank_row", slots], "after"),
            node("Sub", [slots, "select/rank_row"], "before"),
            node("Max", ["select/after", "select/before"], "distance"),
            node("Sub", [one, "select/distance"], "nearness"),
            node("Relu", ["select/nearness"], "matrix"),
            helper.make_node("MatMul", ["select/matrix", gather.input[0]], list(gather.output)),
        ],
    )


def simplify_masks(g: Graph) -> None:
    """Expresses a constant mask as a product and a repeat as a concatenation."""
    for where in g.nodes("Where"):
        mask, value, data = (where.input[i] for i in range(3))
        if mask not in g.constants or g.constants[value] != 0:
            raise SystemExit(f"unexpected mask {where.name}")
        keep = g.constant(1 - g.constants[mask].astype(np.float32))
        g.replace([where], [helper.make_node("Mul", [data, keep], list(where.output))])
    for tile in g.nodes("Tile"):
        repeats = g.constants[tile.input[1]].tolist()
        if any(r != 1 for r in repeats[1:]):
            raise SystemExit(f"unexpected repeat {tile.name}")
        g.replace([tile], [helper.make_node("Concat", [tile.input[0]] * repeats[0], list(tile.output), axis=0)])


def join_outputs(g: Graph) -> None:
    g.graph.node.append(helper.make_node("Concat", ["pred_boxes", "logits"], [OUTPUT_NAME], axis=2))
    del g.graph.output[:]
    g.graph.output.append(
        helper.make_tensor_value_info(OUTPUT_NAME, TensorProto.FLOAT, [1, QUERIES, 4 + CLASSES])
    )


def prepare(source: onnx.ModelProto) -> onnx.ModelProto:
    name = source.graph.input[0].name
    fixed, ok = simplify(source, overwrite_input_shapes={name: [1, 3, INPUT_SIZE, INPUT_SIZE]})
    if not ok:
        raise SystemExit("the simplified model does not match the original")
    g = Graph(fixed)
    flatten_window_transposes(g)
    flatten_deformable_attention(g)
    select_proposals_by_rank(g)
    simplify_masks(g)
    join_outputs(g)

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


def largest_difference(source: Path, prepared: bytes) -> float:
    """Compares both models on structured images and on noise."""
    options = ort.SessionOptions()
    options.intra_op_num_threads = 2
    before = ort.InferenceSession(str(source), options, providers=["CPUExecutionProvider"])
    after = ort.InferenceSession(prepared, options, providers=["CPUExecutionProvider"])
    rng = np.random.default_rng(1)
    ramp = np.linspace(-2, 2, INPUT_SIZE, dtype=np.float32)
    blocks = np.kron(rng.normal(size=(3, 8, 8)), np.ones((48, 48))).astype(np.float32)
    images = [
        np.broadcast_to(ramp, (3, INPUT_SIZE, INPUT_SIZE)),
        blocks,
        rng.normal(size=(3, INPUT_SIZE, INPUT_SIZE)).astype(np.float32),
    ]
    worst = 0.0
    for image in images:
        feed = {before.get_inputs()[0].name: np.ascontiguousarray(image)[None]}
        want = np.concatenate(before.run(["pred_boxes", "logits"], feed), axis=2)
        got = after.run(None, {after.get_inputs()[0].name: feed[before.get_inputs()[0].name]})[0]
        # A NaN compares false against any bound, so it has to be refused by
        # name or it would pass as agreement.
        if not (np.isfinite(want).all() and np.isfinite(got).all()):
            raise SystemExit("a model returned values that are not finite")
        worst = max(worst, float(np.abs(want - got).max()))
    return worst


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("source", type=Path, help="published RF-DETR nano ONNX export")
    parser.add_argument("out", type=Path, help="prepared model to write")
    args = parser.parse_args()

    model = prepare(onnx.load(args.source))
    data = model.SerializeToString()
    difference = largest_difference(args.source, data)
    if not difference <= TOLERANCE:
        raise SystemExit(f"prepared model differs from the original by {difference}")

    args.out.parent.mkdir(parents=True, exist_ok=True)
    args.out.write_bytes(data)
    print(f"operators: {', '.join(sorted({n.op_type for n in model.graph.node}))}")
    print(f"largest output difference: {difference:.2g}")
    print(f"{args.out}  {len(data)} bytes  sha256 {hashlib.sha256(data).hexdigest()}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
