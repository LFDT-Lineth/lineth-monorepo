package wiop

import (
	"fmt"
	"runtime"
	"sync"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/fiatshamir"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/fri"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils"
)

// ColumnSizeMaxSupported is the maximum supported size of a column. The value
// comes from the 2-adicity of the koalabear field and having an upper-bound
// is required to permit the construction of the global constraints quotient.
const ColumnSizeMaxSupported = 1 << 22

// Runtime is the execution context for protocol [ProverAction]s. It holds column
// assignments, cell values, coin values, and an arbitrary state bag. A single
// Runtime serves both prover-side (assign) and verifier-side (read) usage
// through the same [ProverAction] interface.
//
// Pass Runtime by value: all mutable storage lives in map and pointer fields
// (reference types), so mutations made inside an [ProverAction] propagate to the
// caller. The sole exception is [Runtime.AdvanceRound], which must be called
// on a pointer to update [Runtime.currentRound].
type Runtime struct {
	// System is the protocol specification this Runtime executes against.
	System *System
	// currentRound is the round currently being processed.
	currentRound *Round
	// fs is the Fiat-Shamir state. It is updated with cell assignments at the
	// end of each round and used to derive coin values for the next round.
	fs *fiatshamir.FiatShamir
	// columns maps each column's [ObjectID] to its concrete vector assignment.
	columns map[ObjectID]*ConcreteVector
	// cells maps each cell's [ObjectID] to its concrete scalar value.
	cells map[ObjectID]field.Gen
	// coins maps each coin's [ObjectID] to its sampled coin value.
	coins map[ObjectID]field.Gen
	// state is a free-form key-value store for stateful actions. Including, for
	// instance a prover state.
	state map[string]any
	// dynamicSizes maps the index of each dynamic module to its domain size for
	// this Runtime. Populated lazily by [Runtime.AssignColumn] on the first
	// column assignment to each dynamic module.
	dynamicSizes map[int]int
	// deviceCopies holds the device-backed column assignments (see
	// [NewDeviceBackedVector]), whose device copies [Runtime.ReleaseDeviceCopies]
	// frees.
	deviceCopies *deviceCopies
	// lock is a concurrency lock to prevent concurrent access to the maps in
	// the runtime.
	lock *sync.Mutex
	// Commitments is used to store the commitment for the current round. The
	// commitment are for committed columns (and not for FRI commitments). The
	// precomputed columns commitment is stored in the [System].
	Commitments map[int]field.Octuplet
	// PCSOpeningProof carries the polynomial-commitment opening proof produced by
	// the PCS compiler's opening action (a *fri.OpeningProof, stored as an opaque
	// value so the core wiop package need not depend on the FRI package). It is
	// nil until the PCS opening action runs; [System.Prove] copies it into the
	// [Proof] and [System.Verify] restores it here before running verifier
	// actions. Mirrors the transport role of [Runtime.Commitments].
	PCSOpeningProof *fri.OpeningProof
}

// NewRuntime creates a fresh Runtime for sys. currentRound is initialised to
// the first interactive round. Precomputed column assignments from
// [System.PrecomputedRound] are pre-loaded.
//
// Panics if sys has no interactive rounds (len(sys.Rounds) == 0).
func NewRuntime(sys *System) *Runtime {

	run := &Runtime{
		System:       sys,
		fs:           fiatshamir.NewFiatShamir(),
		columns:      make(map[ObjectID]*ConcreteVector),
		cells:        make(map[ObjectID]field.Gen),
		coins:        make(map[ObjectID]field.Gen),
		state:        make(map[string]any),
		dynamicSizes: make(map[int]int),
		lock:         &sync.Mutex{},
		Commitments:  make(map[int]field.Octuplet),
		deviceCopies: &deviceCopies{},
	}
	// A runtime dropped without [Runtime.ReleaseDeviceCopies] frees them when
	// it is collected.
	runtime.AddCleanup(run, func(d *deviceCopies) { d.release() }, run.deviceCopies)
	if len(sys.Rounds) == 0 {
		panic("wiop: NewRuntime: system has no interactive rounds")
	}
	run.currentRound = sys.Rounds[0]
	pr := sys.PrecomputedRound
	for i, col := range pr.Columns {
		run.columns[col.Context.ID] = pr.PrecomputedValues[i]
	}
	return run
}

// dynamicModuleSize returns the domain size registered for m in this Runtime.
// Called by [Module.RuntimeSize] for dynamic modules.
func (run *Runtime) dynamicModuleSize(m *Module) int {
	run.lock.Lock()
	defer run.lock.Unlock()
	size, ok := run.dynamicSizes[m.index]
	if !ok {
		panic(fmt.Sprintf(
			"wiop: dynamic module %q has no size yet in this runtime; assign a column first",
			m.Context.Path(),
		))
	}
	return size
}

// CurrentRound returns the round whose actions are currently running.
func (run *Runtime) CurrentRound() *Round { return run.currentRound }

// AdvanceRound closes the current round and opens the next one:
//  1. Every cell value assigned in the current round is fed into the
//     Fiat-Shamir state.
//  2. The runtime advances to the next round.
//  3. A fresh extension-field coin is derived via [fiatshamir.FiatShamir.RandomFext]
//     for each [CoinField] declared in the new round.
//
// Panics if there is no next round, or if any cell in the current round has
// not been assigned.
func (run *Runtime) AdvanceRound() {
	if run.currentRound == nil {
		panic("wiop: AdvanceRound: system has no interactive rounds")
	}
	next, ok := run.currentRound.Next()
	if !ok {
		panic(fmt.Sprintf(
			"wiop: AdvanceRound: already at the last round (id=%d)",
			run.currentRound.ID,
		))
	}

	// Feed the dynamic-sizes for each dynamic module, once they are all known.
	for k, mod := range run.System.Modules {
		if !mod.isDynamic || run.currentRound.ID < run.System.DynamicSizeRound {
			continue
		}
		size, ok := run.dynamicSizes[k]
		if !ok {
			panic(fmt.Sprintf(
				"wiop: AdvanceRound: dynamic module %q has no assigned size",
				mod.Context.Path(),
			))
		}
		run.fs.Update(field.NewElement(uint64(size)))
	}

	if run.currentRound.HasCommitment {
		// Feed the commitment
		commitment, ok := run.Commitments[run.currentRound.ID]
		if !ok {
			panic(fmt.Sprintf(
				"wiop: AdvanceRound: commitment for round %d not found",
				run.currentRound.ID,
			))
		}
		run.fs.Update(commitment[:]...)
	}

	// Feed all cell values into the Fiat-Shamir state. Lazily-assigned cells
	// are resolved here if they have not been read yet.
	for _, cell := range run.currentRound.Cells {
		v, ok := run.resolveLazyCell(cell)
		if !ok {
			panic(fmt.Sprintf(
				"wiop: AdvanceRound: cell %q not assigned before advancing round",
				cell.Context.Path(),
			))
		}
		run.fs.UpdateGeneric(v)
	}

	run.currentRound = next

	// Derive a coin for every CoinField declared in the new round.
	for _, coin := range run.currentRound.Coins {
		run.coins[coin.Context.ID] = field.ElemFromExt(run.fs.RandomFext())
	}
}

// AssignColumn stores a concrete vector assignment for col.
//
// Size semantics:
//   - Static module: the data length must not exceed the module's declared size.
//   - Dynamic module: each time we add a column we potentially grow the
//     module's size. There is no upper bound.
func (run *Runtime) AssignColumn(col *Column, v *ConcreteVector) {
	run.lock.Lock()
	defer run.lock.Unlock()
	if col.round != run.currentRound {
		panic(fmt.Sprintf(
			"wiop: AssignColumn: column %q belongs to round %d but current round is %v",
			col.Context.Path(), col.round.ID, run.currentRound,
		))
	}

	id := col.Context.ID
	if _, exists := run.columns[id]; exists {
		panic(fmt.Sprintf(
			"wiop: AssignColumn: column %q already assigned",
			col.Context.Path(),
		))
	}

	m := col.Module
	dataLen := v.Plain.Len()
	// The column's declared field is binding, as a cell's is (see
	// [Cell.canonical]): cells derived from the column's data (a LagrangeEval
	// claim, an opened position) take their tag from it, and must hold their
	// declared one. Fail here, at the cause, rather than at the derived cell.
	if !col.IsExtension && dataLen > 0 && !v.Plain.IsBase() {
		panic(fmt.Sprintf(
			"wiop: AssignColumn: column %q is declared base-field but is assigned extension-field data",
			col.Context.Path(),
		))
	}
	if dataLen > ColumnSizeMaxSupported {
		utils.Panic("wiop: AssignColumn: data length too large for column: %v, size=%v", dataLen, ColumnSizeMaxSupported)
	}

	if m.IsDynamic() && run.currentRound.ID <= run.System.DynamicSizeRound {
		currSize := run.dynamicSizes[m.index]
		run.dynamicSizes[m.index] = utils.NextPowerOfTwo(max(currSize, dataLen))
	} else if m.IsDynamic() && dataLen > run.dynamicSizes[m.index] {
		// This is needed because we need to include the module sizes in the
		// fiat-shamir transcript of round [System.DynamicSizeRound].
		panic(fmt.Sprintf(
			"wiop: AssignColumn: data length of a dynamic module may not be updated anymore after round %d: %v -> %v",
			run.System.DynamicSizeRound, dataLen, run.dynamicSizes[m.index],
		))
	} else if m.IsSized() && dataLen > m.Size() {
		panic(fmt.Sprintf(
			"wiop: AssignColumn: column %q has data length %d which overflows module %q size %d",
			col.Context.Path(), dataLen, m.Context.Path(), m.Size(),
		))
	}

	run.columns[id] = v
	if v.lazy != nil {
		run.deviceCopies.add(v.lazy)
	}
}

// deviceCopies is the device-backed vectors of a runtime.
type deviceCopies struct {
	mu   sync.Mutex
	list []*lazyFill
}

func (d *deviceCopies) add(l *lazyFill) {
	d.mu.Lock()
	d.list = append(d.list, l)
	d.mu.Unlock()
}

func (d *deviceCopies) release() {
	d.mu.Lock()
	list := d.list
	d.list = nil
	d.mu.Unlock()
	for _, l := range list {
		l.drop()
	}
}

// ReleaseDeviceCopies frees the device copies of the device-backed columns
// that were never read on the host (see [NewDeviceBackedVector]). Reading one
// of them afterwards panics. [System.Prove] calls it once the proof is built.
func (run *Runtime) ReleaseDeviceCopies() { run.deviceCopies.release() }

// OverrideColumn replaces an existing assignment for col with v. Unlike
// [Runtime.AssignColumn] it requires col to be already assigned and does not
// enforce the current round, so soundness tests can corrupt a value the prover
// has already committed to. When v carries no promise back-reference, the prior
// assignment's promise is copied over so size and padding semantics survive.
//
// Panics if col has not been assigned yet.
func (run *Runtime) OverrideColumn(col *Column, v *ConcreteVector) {
	run.lock.Lock()
	defer run.lock.Unlock()
	id := col.Context.ID
	old, ok := run.columns[id]
	if !ok {
		panic(fmt.Sprintf(
			"wiop: OverrideColumn: column %q is not assigned",
			col.Context.Path(),
		))
	}
	if v.promise == nil {
		v.promise = old.promise
	}
	run.columns[id] = v
}

// GetColumnAssignment returns the concrete assignment of col, its values
// filled in when it is device-backed (see [NewDeviceBackedVector]). Panics if
// col has not been assigned yet.
func (run *Runtime) GetColumnAssignment(col *Column) *ConcreteVector {
	v := run.PeekColumnAssignment(col)
	v.Materialize()
	return v
}

// PeekColumnAssignment is [Runtime.GetColumnAssignment] without filling a
// device-backed vector: its Plain has the right length and address, but holds
// its values only when [ConcreteVector.HostReady]. For the readers that need
// no values, or read them from the device copy; any other reader must call
// [ConcreteVector.Materialize] first.
func (run *Runtime) PeekColumnAssignment(col *Column) *ConcreteVector {
	run.lock.Lock()
	defer run.lock.Unlock()
	v, ok := run.columns[col.Context.ID]
	if !ok {
		panic(fmt.Sprintf(
			"wiop: GetColumnAssignment: column %q is not assigned",
			col.Context.Path(),
		))
	}
	return v
}

// HasColumnAssignment reports whether col has been assigned in this runtime.
func (run *Runtime) HasColumnAssignment(col *Column) bool {
	run.lock.Lock()
	defer run.lock.Unlock()
	_, ok := run.columns[col.Context.ID]
	return ok
}

// HasCellValue reports whether cell has been assigned in this runtime.
func (run *Runtime) HasCellValue(cell *Cell) bool {
	run.lock.Lock()
	defer run.lock.Unlock()
	_, ok := run.cells[cell.Context.ID]
	return ok
}

// AssignCell stores a concrete scalar value for cell. Panics if cell does not
// belong to the current round or has already been assigned.
func (run *Runtime) AssignCell(cell *Cell, v field.Gen) {
	run.lock.Lock()
	defer run.lock.Unlock()
	if cell.round != run.currentRound {
		panic(fmt.Sprintf(
			"wiop: AssignCell: cell %q belongs to round %d but current round is %v",
			cell.Context.Path(), cell.round.ID, run.currentRound,
		))
	}
	id := cell.Context.ID
	if _, exists := run.cells[id]; exists {
		panic(fmt.Sprintf(
			"wiop: AssignCell: cell %q already assigned",
			cell.Context.Path(),
		))
	}
	v, err := cell.canonical(v)
	if err != nil {
		panic(fmt.Sprintf("wiop: AssignCell: %v", err))
	}
	run.cells[id] = v
}

// OverrideCell replaces an existing value for cell with v. Unlike
// [Runtime.AssignCell] it requires cell to be already assigned and does not
// enforce the current round, so soundness tests can corrupt a value the prover
// has already opened.
//
// Panics if cell has not been assigned yet.
func (run *Runtime) OverrideCell(cell *Cell, v field.Gen) {
	run.lock.Lock()
	defer run.lock.Unlock()
	id := cell.Context.ID
	if _, ok := run.cells[id]; !ok {
		panic(fmt.Sprintf(
			"wiop: OverrideCell: cell %q is not assigned",
			cell.Context.Path(),
		))
	}
	run.cells[id] = v
}

// GetCellValue returns the concrete scalar value of cell, resolving a lazily-
// assigned cell on demand. Panics if cell is neither assigned nor lazy.
func (run *Runtime) GetCellValue(cell *Cell) field.Gen {
	if v, ok := run.resolveLazyCell(cell); ok {
		return v
	}
	panic(fmt.Sprintf(
		"wiop: GetCellValue: cell %q is not assigned",
		cell.Context.Path(),
	))
}

// resolveLazyCell returns cell's value and whether it has one. An already-
// assigned cell is returned directly. An unassigned cell with a non-nil
// [Cell.Assigner] is resolved by invoking the assigner, caching the result,
// and returning it. An unassigned cell with no assigner yields (_, false).
//
// The assigner is invoked without holding the runtime lock because it typically
// reads a column assignment (which takes the lock itself). If a concurrent path
// assigns the cell first, that value wins and the freshly-computed one is
// discarded.
func (run *Runtime) resolveLazyCell(cell *Cell) (field.Gen, bool) {
	run.lock.Lock()
	v, ok := run.cells[cell.Context.ID]
	run.lock.Unlock()
	if ok {
		return v, true
	}
	if cell.Assigner == nil {
		return field.Gen{}, false
	}

	v, err := cell.canonical(cell.Assigner(run))
	if err != nil {
		panic(fmt.Sprintf("wiop: resolveLazyCell: %v", err))
	}

	run.lock.Lock()
	if existing, exists := run.cells[cell.Context.ID]; exists {
		v = existing
	} else {
		run.cells[cell.Context.ID] = v
	}
	run.lock.Unlock()
	return v, true
}

// HasCellAssignment reports whether cell has been assigned in this runtime.
func (run *Runtime) HasCellAssignment(cell *Cell) bool {
	run.lock.Lock()
	defer run.lock.Unlock()
	_, ok := run.cells[cell.Context.ID]
	return ok
}

// GetCoinValue returns the value sampled for coin by [Runtime.AdvanceRound].
// Panics if the round containing coin has not been entered yet.
func (run *Runtime) GetCoinValue(coin *CoinField) field.Gen {
	run.lock.Lock()
	defer run.lock.Unlock()
	v, ok := run.coins[coin.Context.ID]
	if !ok {
		panic(fmt.Sprintf(
			"wiop: GetCoinValue: coin %q has not been sampled yet; call AdvanceRound first",
			coin.Context.Path(),
		))
	}
	return v
}

// GetFS returns the Fiat-Shamir transcript of the runtime. This is useful for
// the FRI compilation which does a bit of uneven things with the FS transcript.
// Either way, do not use it
func (run *Runtime) GetFS() *fiatshamir.FiatShamir {
	return run.fs
}

// GetState returns the value stored under key and whether it was present.
func (run *Runtime) GetState(key string) (any, bool) {
	run.lock.Lock()
	defer run.lock.Unlock()
	v, ok := run.state[key]
	return v, ok
}

// SetState stores value under key in the runtime's state bag.
func (run *Runtime) SetState(key string, value any) {
	run.lock.Lock()
	defer run.lock.Unlock()
	run.state[key] = value
}
