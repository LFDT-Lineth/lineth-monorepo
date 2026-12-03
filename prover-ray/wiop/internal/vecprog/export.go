package vecprog

import "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"

// NodeKind is the kind of an exported node.
type NodeKind uint8

// Node kinds of an [Export].
const (
	NodeScalar  NodeKind = NodeKind(kScalar)
	NodeVecBase NodeKind = NodeKind(kVecBase)
	NodeVecExt  NodeKind = NodeKind(kVecExt)
	NodeOp      NodeKind = NodeKind(kOp)
	NodeLinear  NodeKind = NodeKind(kLinear)
)

// SinkKind is the kind of an exported sink.
type SinkKind uint8

// Sink kinds of an [Export].
const (
	SinkAccumulate SinkKind = SinkKind(sinkAccumulate)
	SinkStore      SinkKind = SinkKind(sinkStore)
	SinkAddTo      SinkKind = SinkKind(sinkAddTo)
	SinkCheck      SinkKind = SinkKind(sinkCheck)
)

// ExportNode is a node of a compiled program, see [Export].
type ExportNode struct {
	Kind   NodeKind
	IsBase bool
	Op     Op
	Args   []int     // NodeOp
	S      field.Ext // NodeScalar: the value; NodeLinear: the constant term
	// NodeVecBase / NodeVecExt: the table (one of the two) and the offset
	// within a coset.
	TableBase []field.Element
	TableExt  []field.Ext
	Offset    int
	Padded    bool // the leaf is a padded single coset, see [Builder.BasePadded]
	Pad       field.Element
	Start     int
	Atoms     []int
	Coefs     []field.Ext
}

// ExportStep computes Node, or runs Sink when Sink >= 0.
type ExportStep struct{ Node, Sink int }

// ExportSink is a sink of a compiled program.
type ExportSink struct {
	Kind         SinkKind
	Root         int
	Cancellation []field.Element
	Coef         field.Ext
	Dst          []field.Ext // Store, AddTo
	Guard        int         // Check
}

// Export is a compiled program as plain data, for an evaluator outside this
// package (the GPU backend). Its semantics are those of [Program.Run]: steps
// in order, a computed node writing register Reg[node] of its field, leaves
// reading their table at row (i + Offset) mod N of the program's coset k,
// which starts at k·Stride in the table.
type Export struct {
	Nodes         []ExportNode
	Steps         []ExportStep
	Reg           []int
	Sinks         []ExportSink
	NbBase, NbExt int
	N, Ratio      int
	Stride        int
}

// Export returns p as plain data. The slices are shared with p.
func (p *Program) Export() Export {
	e := Export{
		Reg:    p.reg,
		NbBase: p.nbBase, NbExt: p.nbExt,
		N: p.n, Ratio: p.ratio, Stride: p.stride,
	}
	e.Nodes = make([]ExportNode, len(p.nodes))
	for i := range p.nodes {
		nd := &p.nodes[i]
		e.Nodes[i] = ExportNode{
			Kind: NodeKind(nd.kind), IsBase: nd.isBase, Op: nd.op, Args: nd.args, S: nd.s,
			TableBase: nd.vecBase, TableExt: nd.vecExt, Offset: nd.offset, Padded: nd.padded,
			Pad: nd.pad, Start: nd.start,
			Atoms: nd.atoms, Coefs: nd.coefs,
		}
	}
	e.Steps = make([]ExportStep, len(p.steps))
	for i, st := range p.steps {
		e.Steps[i] = ExportStep{Node: st.node, Sink: st.sink}
	}
	e.Sinks = make([]ExportSink, len(p.sinks))
	for i := range p.sinks {
		sk := &p.sinks[i]
		e.Sinks[i] = ExportSink{Kind: SinkKind(sk.kind), Root: sk.root, Cancellation: sk.cancellation, Coef: sk.coef,
			Dst: sk.dst, Guard: sk.guard}
	}
	return e
}
