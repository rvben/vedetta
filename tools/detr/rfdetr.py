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

import sys

import numpy as np
from onnx import helper

from graph import Graph, attribute, int64, main, select_proposals

INPUT_SIZE = 384
QUERIES = 300
CLASSES = 91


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


def rewrite(g: Graph) -> None:
    flatten_window_transposes(g)
    flatten_deformable_attention(g)
    (topk,) = g.nodes("TopK")
    select_proposals(g, topk, QUERIES)
    simplify_masks(g)


if __name__ == "__main__":
    # The input is normalized with the ImageNet statistics.
    sys.exit(main(__doc__.splitlines()[0], INPUT_SIZE, QUERIES, CLASSES, (-2, 2), rewrite))
