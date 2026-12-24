"""Prepare the published D-FINE nano ONNX export for Vedetta's backends.

The published export accepts any input size, returns two outputs and contains
operators the Core ML translation refuses. This script writes an equivalent
model that every backend can run:

- the input is fixed at 1x3x640x640 and shape arithmetic is folded away;
- the best-300 proposal selection and the four highest edge probabilities are
  expressed as matrix arithmetic in place of TopK and GatherElements;
- the reference boxes keep their logits in place of the logarithm that
  recovers them, and the edge offsets are weighed by a column, not a vector;
- boxes and class logits are joined into one (1, 300, 84) output.

The result is checked against the original before it is written.

Run through `make dfine-model`.
"""

from __future__ import annotations

import math
import sys

import numpy as np
from onnx import helper

from graph import Graph, attribute, int64, main, select_proposals, selection_matrix

INPUT_SIZE = 640
QUERIES = 300
CLASSES = 80


def select_edge_probabilities(g: Graph) -> None:
    """Replaces the TopK that finds the highest probabilities of each box edge,
    from which the model judges how certain the box is."""
    (topk,) = g.nodes("TopK")
    shape = g.shapes[topk.input[0]]
    best = g.shapes[topk.output[0]][-1]
    if attribute(topk, "axis") not in (-1, len(shape) - 1) or g.consumers(topk.output[1]):
        raise SystemExit("unexpected selection of edge probabilities")
    *outer, count = shape
    edges = 1
    for dim in outer:
        edges *= dim
    nodes, matrix = selection_matrix(g, topk.input[0], edges, count, best, "edges")
    g.replace(
        [topk],
        [
            *nodes,
            # The column holds the probabilities, one per entry.
            helper.make_node("MatMul", [matrix, "edges/column"], ["edges/best"], "edges/best"),
            helper.make_node("Reshape", ["edges/best", g.constant(int64(*outer, best))], [topk.output[0]]),
        ],
    )


def keep_reference_logits(g: Graph) -> None:
    """Replaces the inverse of a sigmoid with the sigmoid's input.

    The decoder turns the proposals' box logits into coordinates p and then
    computes log(max(p, e) / max(1 - p, e)), which is the logit limited to the
    range that e allows.
    """
    (log,) = g.nodes("Log")
    divide = g.producer(log.input[0])
    lower, upper = (g.producer(name) for name in divide.input)
    clip, complement = g.producer(lower.input[0]), g.producer(upper.input[0])
    sigmoid = g.producer(clip.input[0])
    epsilon = float(g.constants[lower.input[1]])
    if (
        [n.op_type for n in (divide, lower, upper, clip, complement, sigmoid)]
        != ["Div", "Clip", "Clip", "Clip", "Sub", "Sigmoid"]
        or [float(g.constants[name]) for name in clip.input[1:]] != [0, 1]
        or any(len(n.input) > 2 and n.input[2] for n in (lower, upper))
        or float(g.constants[upper.input[1]]) != epsilon
        or float(g.constants[complement.input[0]]) != 1
        or complement.input[1] != clip.output[0]
    ):
        raise SystemExit("unexpected use of a logarithm")
    limit = math.log((1 - epsilon) / epsilon)
    low, high = (g.constant(np.array(v, np.float32)) for v in (-limit, limit))
    g.replace(
        [divide, lower, upper, clip, complement, log],
        [helper.make_node("Clip", [sigmoid.input[0], low, high], list(log.output))],
    )


def weigh_edges_by_column(g: Graph) -> None:
    """Gives the products with a vector a column instead. Their results gain a
    last axis of size one, which the reshape behind them absorbs."""
    for product in g.nodes("MatMul"):
        weights = g.constants.get(product.input[1])
        if weights is None or weights.ndim != 1:
            continue
        if any(n.op_type != "Reshape" for n in g.consumers(product.output[0])):
            raise SystemExit(f"unexpected product {product.name}")
        product.input[1] = g.constant(weights.reshape(-1, 1))


def rewrite(g: Graph) -> None:
    (proposals,) = [n for n in g.nodes("TopK") if len(g.shapes[n.input[0]]) == 2]
    select_proposals(g, proposals, QUERIES)
    select_edge_probabilities(g)
    keep_reference_logits(g)
    weigh_edges_by_column(g)


if __name__ == "__main__":
    sys.exit(main(__doc__.splitlines()[0], INPUT_SIZE, QUERIES, CLASSES, (0, 1), rewrite))
