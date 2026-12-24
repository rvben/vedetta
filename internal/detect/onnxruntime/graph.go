package onnxruntime

import (
	"fmt"
	"log/slog"
)

// Session holds a loaded ONNX model ready for inference.
type Session struct {
	inputNames   []string
	inputShapes  map[string][]int64
	outputNames  []string
	outputShapes map[string][]int64
	// Execution order: optimized nodes (fused ops applied).
	execOrder []*NodeProto
	// cachedAttrs holds pre-parsed attributes per node.
	cachedAttrs []*Attributes
	// initializers holds pre-loaded weight tensors by name.
	initializers map[string]*Tensor

	// Indexed tensor storage for Run() — avoids map[string]*Tensor overhead.
	// tensorIDs maps tensor names to integer indices in the values slice.
	tensorIDs   map[string]int
	numTensors  int
	initIDs     []int // indices of initializers in values slice
	initTensors []*Tensor
	inputIDs    []int // indices of user inputs (ordered by inputNames)
	outputIDs   []int // indices of outputs (ordered by outputNames)
	// Per-node: precomputed input/output indices into values slice.
	nodeInputIDs  [][]int
	nodeOutputIDs [][]int
	// releaseAfter lists, per node, the tensor IDs no later node reads. Graph
	// outputs are absent: the caller reads them after the run.
	releaseAfter [][]int
	// Pre-resolved op functions — avoids map lookup during inference.
	nodeFuncs []OpFunc
	// Pre-allocated buffers reused across Run() calls.
	values   []*Tensor
	inputBuf []*Tensor
	// owner maps a tensor ID to the ID whose pooled buffer it reads, or -1 when
	// its data is not pooled. Reshape-like operators return views, so several
	// IDs can share one owner. refs counts, per owner, the IDs still in use.
	owner []int
	refs  []int
	// Previous run's output tensors — returned to free list at start of next run.
	prevOutputs [][]float32
}

// NewSession loads an ONNX model from raw bytes and prepares it for inference.
func NewSession(modelData []byte) (*Session, error) {
	model, err := ParseModel(modelData)
	if err != nil {
		return nil, fmt.Errorf("parse model: %w", err)
	}

	s := &Session{
		inputShapes:  make(map[string][]int64),
		outputShapes: make(map[string][]int64),
		initializers: make(map[string]*Tensor),
		tensorIDs:    make(map[string]int),
	}

	// Load initializers (model weights)
	for _, init := range model.Graph.Initializers {
		t, err := tensorFromProto(init)
		if err != nil {
			return nil, fmt.Errorf("load initializer %q: %w", init.Name, err)
		}
		s.initializers[init.Name] = t
	}

	// Collect input/output names
	for _, inp := range model.Graph.Inputs {
		if _, isInit := s.initializers[inp.Name]; !isInit {
			s.inputNames = append(s.inputNames, inp.Name)
			s.inputShapes[inp.Name] = inp.Shape
		}
	}
	for _, out := range model.Graph.Outputs {
		s.outputNames = append(s.outputNames, out.Name)
		s.outputShapes[out.Name] = out.Shape
	}

	// Apply graph optimizations (operator fusion)
	s.execOrder = fuseGraph(model.Graph.Nodes)

	// Pre-parse attributes and resolve op functions once at load time
	s.cachedAttrs = make([]*Attributes, len(s.execOrder))
	s.nodeFuncs = make([]OpFunc, len(s.execOrder))
	for i, node := range s.execOrder {
		attrs, err := nodeAttrsToAttributes(node.Attrs)
		if err != nil {
			return nil, fmt.Errorf("node %q (%s): %w", node.Name, node.OpType, err)
		}
		s.cachedAttrs[i] = attrs
		// String and tensor attributes are slices of modelData, and one of them
		// is enough to keep the whole file in memory.
		node.Attrs = nil
		fn, ok := Registry[node.OpType]
		if !ok {
			return nil, fmt.Errorf("unsupported operator %q", node.OpType)
		}
		s.nodeFuncs[i] = fn
	}

	// Build tensor ID index for fast lookup
	s.buildTensorIndex()

	slog.Info("ONNX session loaded",
		"nodes", len(s.execOrder),
		"initializers", len(s.initializers),
		"inputs", s.inputNames,
		"outputs", s.outputNames,
		"opset", model.OpsetVersion,
	)

	return s, nil
}

// buildTensorIndex assigns integer IDs to all tensor names for indexed access.
func (s *Session) buildTensorIndex() {
	id := func(name string) int {
		if idx, ok := s.tensorIDs[name]; ok {
			return idx
		}
		idx := s.numTensors
		s.tensorIDs[name] = idx
		s.numTensors++
		return idx
	}

	// Assign IDs to initializers
	for name, t := range s.initializers {
		idx := id(name)
		s.initIDs = append(s.initIDs, idx)
		s.initTensors = append(s.initTensors, t)
	}

	// Assign IDs to inputs
	for _, name := range s.inputNames {
		s.inputIDs = append(s.inputIDs, id(name))
	}

	// Assign IDs to all node inputs/outputs
	s.nodeInputIDs = make([][]int, len(s.execOrder))
	s.nodeOutputIDs = make([][]int, len(s.execOrder))
	for i, node := range s.execOrder {
		inIDs := make([]int, len(node.Inputs))
		for j, name := range node.Inputs {
			if name == "" {
				inIDs[j] = -1
			} else {
				inIDs[j] = id(name)
			}
		}
		s.nodeInputIDs[i] = inIDs

		outIDs := make([]int, len(node.Outputs))
		for j, name := range node.Outputs {
			if name == "" {
				outIDs[j] = -1
			} else {
				outIDs[j] = id(name)
			}
		}
		s.nodeOutputIDs[i] = outIDs
	}

	// Assign IDs to outputs
	for _, name := range s.outputNames {
		s.outputIDs = append(s.outputIDs, id(name))
	}

	// A tensor is released after the last node that reads it, or after the node
	// that produces it when nothing does.
	last := make([]int, s.numTensors)
	for i := range last {
		last[i] = -1
	}
	for i := range s.execOrder {
		for _, ids := range [][]int{s.nodeInputIDs[i], s.nodeOutputIDs[i]} {
			for _, tid := range ids {
				if tid >= 0 {
					last[tid] = i
				}
			}
		}
	}
	for _, tid := range s.outputIDs {
		last[tid] = -1
	}
	s.releaseAfter = make([][]int, len(s.execOrder))
	for tid, i := range last {
		if i >= 0 {
			s.releaseAfter[i] = append(s.releaseAfter[i], tid)
		}
	}
}

// trackOwner records which pooled buffer the tensor just stored under tid
// reads: its own, or that of the node input it is a view of.
func (s *Session) trackOwner(tid int, t *Tensor, inIDs []int) {
	for _, in := range inIDs {
		if in >= 0 && s.owner[in] >= 0 && sharesBuffer(t.Data, s.values[in].Data) {
			s.owner[tid] = s.owner[in]
			s.refs[s.owner[in]]++
			return
		}
	}
	if t.pooled {
		s.owner[tid] = tid
		s.refs[tid] = 1
	}
}

// release drops tid's claim on its pooled buffer and returns the buffer to the
// free list once no other tensor reads it.
func (s *Session) release(tid int) {
	owner := s.owner[tid]
	if owner < 0 {
		return
	}
	s.owner[tid] = -1
	s.refs[owner]--
	if s.refs[owner] == 0 {
		putTensorData(s.values[owner].Data)
	}
}

// sharesBuffer reports whether a and b are slices of one allocation. Slicing
// keeps the end of the capacity, so this also holds for views at an offset.
func sharesBuffer(a, b []float32) bool {
	return cap(a) > 0 && cap(b) > 0 && &a[:cap(a)][cap(a)-1] == &b[:cap(b)][cap(b)-1]
}

// InputNames returns the model input tensor names.
func (s *Session) InputNames() []string {
	return s.inputNames
}

// InputShape returns the shape the model declares for an input. A dimension
// the model leaves open is 0 or negative, and a model that declares no shape
// yields nil.
func (s *Session) InputShape(name string) []int64 {
	return s.inputShapes[name]
}

// OutputShape returns the shape the model declares for an output, under the
// same conventions as InputShape.
func (s *Session) OutputShape(name string) []int64 {
	return s.outputShapes[name]
}

// ModelShapes returns the declared shapes of a model's first input and first
// output without loading its weights.
func ModelShapes(modelData []byte) (input, output []int64, err error) {
	model, err := ParseModel(modelData)
	if err != nil {
		return nil, nil, fmt.Errorf("parse model: %w", err)
	}
	if len(model.Graph.Outputs) == 0 {
		return nil, nil, fmt.Errorf("model has no outputs")
	}
	weights := make(map[string]bool, len(model.Graph.Initializers))
	for _, init := range model.Graph.Initializers {
		weights[init.Name] = true
	}
	for _, candidate := range model.Graph.Inputs {
		if !weights[candidate.Name] {
			return candidate.Shape, model.Graph.Outputs[0].Shape, nil
		}
	}
	return nil, nil, fmt.Errorf("model has no inputs")
}

// OutputNames returns the model output tensor names.
func (s *Session) OutputNames() []string {
	return s.outputNames
}

// Run executes the model with the given input tensors and returns the output tensors.
func (s *Session) Run(inputs map[string]*Tensor) (map[string]*Tensor, error) {
	// Inference must not touch the process-global GC setting. Sessions are
	// per-camera and run concurrently, so a per-call SetGCPercent save/restore
	// races: one goroutine reads a value another already lowered and then
	// "restores" it, latching GC off process-wide and letting the heap ramp
	// until the memory guard restarts the process. GC pacing is governed
	// globally instead (GOGC plus the GOMEMLIMIT backstop set at startup).

	// Return previous run's output buffers to the free list
	for _, buf := range s.prevOutputs {
		putTensorData(buf)
	}
	s.prevOutputs = s.prevOutputs[:0]

	// Reuse the values slice across runs
	if s.values == nil {
		s.values = make([]*Tensor, s.numTensors)
		s.inputBuf = make([]*Tensor, 8)
		s.owner = make([]int, s.numTensors)
		s.refs = make([]int, s.numTensors)
	}
	values := s.values
	for i := range values {
		values[i] = nil
		s.owner[i] = -1
	}

	// Pre-populate initializers
	for i, idx := range s.initIDs {
		values[idx] = s.initTensors[i]
	}

	// Pre-populate user inputs
	for i, name := range s.inputNames {
		t, ok := inputs[name]
		if !ok {
			return nil, fmt.Errorf("input %q not provided", name)
		}
		values[s.inputIDs[i]] = t
	}

	// Execute nodes in order
	for i, node := range s.execOrder {
		// Gather inputs using precomputed IDs
		inIDs := s.nodeInputIDs[i]
		nIn := len(inIDs)
		var nodeInputs []*Tensor
		if nIn <= len(s.inputBuf) {
			nodeInputs = s.inputBuf[:nIn]
		} else {
			nodeInputs = make([]*Tensor, nIn)
		}
		for j, tid := range inIDs {
			if tid < 0 {
				nodeInputs[j] = nil
			} else {
				nodeInputs[j] = values[tid]
			}
		}

		// Execute using pre-resolved function pointer
		outputs, err := s.nodeFuncs[i](nodeInputs, s.cachedAttrs[i])
		if err != nil {
			return nil, fmt.Errorf("node %d (%s/%s): %w", i, node.Name, node.OpType, err)
		}

		// Store outputs using precomputed IDs
		outIDs := s.nodeOutputIDs[i]
		for j, tid := range outIDs {
			if tid >= 0 && j < len(outputs) {
				values[tid] = outputs[j]
				s.trackOwner(tid, outputs[j], inIDs)
			}
		}

		// Hand finished buffers to the next nodes: the free lists then hold the
		// tensors alive at once rather than every intermediate of the graph.
		for _, tid := range s.releaseAfter[i] {
			s.release(tid)
		}
	}

	// Collect requested outputs
	result := make(map[string]*Tensor, len(s.outputNames))
	for i, name := range s.outputNames {
		t := values[s.outputIDs[i]]
		if t == nil {
			return nil, fmt.Errorf("output %q not produced by graph", name)
		}
		result[name] = t
		// The caller reads the outputs until the next run, so their buffers go
		// back then. Outputs that share a buffer return it once.
		if owner := s.owner[s.outputIDs[i]]; owner >= 0 && s.refs[owner] > 0 {
			s.prevOutputs = append(s.prevOutputs, values[owner].Data)
			s.refs[owner] = 0
		}
	}

	return result, nil
}

// fuseGraph applies graph-level optimizations to the node list.
// Currently fuses Conv + Sigmoid + Mul patterns into ConvSiLU.
func fuseGraph(nodes []*NodeProto) []*NodeProto {
	// Build output -> node index
	nodeByOutput := make(map[string]*NodeProto, len(nodes))
	for _, n := range nodes {
		for _, out := range n.Outputs {
			nodeByOutput[out] = n
		}
	}

	// Count consumers per tensor name
	consumers := make(map[string]int, len(nodes)*2)
	for _, n := range nodes {
		for _, inp := range n.Inputs {
			if inp != "" {
				consumers[inp]++
			}
		}
	}

	// Identify Sigmoid + Mul pairs that form SiLU: x * sigmoid(x)
	// Mark them for removal and tag the Conv that produces x as ConvSiLU
	fusedNodes := make(map[*NodeProto]bool)
	siluConvs := make(map[*NodeProto]string) // Conv node -> final output name

	for _, n := range nodes {
		if n.OpType != "Mul" || len(n.Inputs) < 2 {
			continue
		}

		// Check both input orderings: Mul(x, sigmoid(x)) or Mul(sigmoid(x), x)
		for sigIdx := range 2 {
			otherIdx := 1 - sigIdx
			sigNode, ok := nodeByOutput[n.Inputs[sigIdx]]
			if !ok || sigNode.OpType != "Sigmoid" {
				continue
			}

			sigInput := sigNode.Inputs[0]
			if n.Inputs[otherIdx] != sigInput {
				continue
			}

			// Found SiLU pattern. Check if the producer is Conv.
			producer, ok := nodeByOutput[sigInput]
			if !ok || producer.OpType != "Conv" {
				continue
			}

			// Verify Conv output is only consumed by Sigmoid and Mul (2 consumers)
			if consumers[sigInput] != 2 {
				continue
			}

			// Fuse: mark Conv as ConvSiLU, skip Sigmoid and Mul nodes
			siluConvs[producer] = n.Outputs[0]
			fusedNodes[sigNode] = true
			fusedNodes[n] = true
			break
		}
	}

	if len(siluConvs) == 0 {
		return nodes
	}

	// Rebuild node list with fusions applied
	result := make([]*NodeProto, 0, len(nodes)-2*len(siluConvs))
	for _, n := range nodes {
		if fusedNodes[n] {
			continue
		}
		if finalOutput, ok := siluConvs[n]; ok {
			// Replace Conv with ConvSiLU, output goes to the Mul's output name
			fused := &NodeProto{
				Name:    n.Name,
				OpType:  "ConvSiLU",
				Inputs:  n.Inputs,
				Outputs: []string{finalOutput},
				Attrs:   n.Attrs,
			}
			result = append(result, fused)
		} else {
			result = append(result, n)
		}
	}

	slog.Info("graph optimization", "fused_conv_silu", len(siluConvs),
		"nodes_before", len(nodes), "nodes_after", len(result))
	return result
}

// nodeAttrsToAttributes converts ONNX proto attributes to our Attributes type.
func nodeAttrsToAttributes(protoAttrs []*AttributeProto) (*Attributes, error) {
	attrs := NewAttributes()
	for _, a := range protoAttrs {
		switch {
		case a.Type == attrFloat || (a.Type == 0 && a.F != 0):
			attrs.Floats[a.Name] = a.F
		case a.Type == attrInt || (a.Type == 0 && a.I != 0):
			attrs.Ints[a.Name] = a.I
		case a.Type == attrString || (a.Type == 0 && len(a.S) > 0):
			attrs.Strings[a.Name] = string(a.S)
		case a.Type == attrTensor:
			if a.T != nil {
				t, err := tensorFromProto(a.T)
				if err != nil {
					return nil, fmt.Errorf("attribute %q: %w", a.Name, err)
				}
				attrs.Tensors[a.Name] = t
			}
		case a.Type == attrFloats:
			attrs.FloatLists[a.Name] = a.Floats
		case a.Type == attrInts:
			attrs.IntLists[a.Name] = a.Ints
		}
	}
	return attrs, nil
}

// tensorFromProto decodes a TensorProto and checks that its data fills the shape
// it declares. A tensor short of its declared element count loads without
// complaint and then indexes out of range during inference, which surfaces as a
// recovered panic on every frame rather than as a model that fails to load.
func tensorFromProto(tp *TensorProto) (*Tensor, error) {
	data, err := tp.ToFloat32()
	if err != nil {
		return nil, err
	}
	if want := tp.ElementCount(); int64(len(data)) != want {
		return nil, fmt.Errorf("shape %v needs %d elements, data holds %d", tp.Dims, want, len(data))
	}
	return NewTensor(tp.Dims, data), nil
}
