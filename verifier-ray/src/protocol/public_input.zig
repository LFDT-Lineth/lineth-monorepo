const types = @import("types.zig");

pub const Scalar = types.Scalar;
pub const Commitment = types.Commitment;
pub const RoundMessage = types.RoundMessage;

pub const Error = error{
    InvalidRoundCount,
    InvalidPublicInputCount,
    InvalidRoundCellCount,
    /// A cell's wire tag (base or extension) differs from its declared field.
    CellFieldMismatch,
};

/// One registered public input, referenced by both its position in the flat
/// statement vector (`statement_index`) and the transcript cell slot it occupies
/// after binding (`round`, `index`). Codegen emits these in transcript order so
/// the verifier can merge `public_inputs` into the proof's round cells in one
/// pass while still reading the statement in prover-ray registration order.
pub const CellRef = struct {
    statement_index: usize,
    round: usize,
    index: usize,
};

/// Compile-time layout for rebuilding the verifier-visible transcript cell
/// stream from prover-ray's split `(Proof, PublicInput)` wire format.
pub const Spec = struct {
    /// Total verifier-visible cell count of each replayed round, INCLUDING the
    /// cells that live in the separate public-input statement.
    round_cell_counts: []const usize = &.{},
    /// One bit per verifier-visible cell of the replayed rounds, in transcript
    /// order (round, then position): bit `i` of the flat cell index is
    /// `cell_ext_bits[i / 64] >> (i % 64) & 1`, set when prover-ray declares the
    /// cell an extension-field value. The declaration is binding in prover-ray
    /// and the tag fixes how many elements the cell absorbs into the transcript
    /// (1 or 6), so `bindRoundMessagesInto` rejects a cell whose wire tag
    /// differs: re-sending a base value in extension form would otherwise give
    /// the prover a choice of transcripts. `validateSpec` rejects at comptime a
    /// spec whose bit count does not match its cell count.
    ///
    /// CRUCIAL: the `&.{}` default is safe only because every reader of these
    /// bits runs `validateSpec` first. A reader that skips it, such as a new
    /// helper that calls `cellIsExt` directly, could accept a spec whose bits
    /// do not cover its cells and let a wrong field tag through unchecked.
    cell_ext_bits: []const u64 = &.{},
    /// Registered public inputs, emitted in transcript order (round/index) so
    /// `bindRoundMessages` can merge them into the proof's round cells in one
    /// pass. `statement_index` still points into the prover-ray registration
    /// order of the flat public-input vector.
    refs: []const CellRef = &.{},
};

/// Returns a stack-only container holding the replayed rounds after the flat
/// public-input statement has been merged back into their transcript cell slots.
/// Each `rounds[i].cells` slice points into `cell_storage[i]`.
pub fn BoundRoundMessages(comptime spec: Spec) type {
    const round_count = spec.round_cell_counts.len;
    const total_cells = comptime totalRoundCellCount(spec);
    return struct {
        const Self = @This();
        // One flat buffer sized to the TOTAL number of cells, not
        // round_count * max_cells. The rectangular form charged every round the
        // largest round's capacity: on large systems (e.g. 5 x 15,236 = 76,180
        // cells / 2.03 MiB to hold 17,842 / 0.48 MiB on the retired RISC-V
        // system), most of it was padding. Each round takes a window at its own
        // offset instead.
        const cell_cap = @max(total_cells, 1);

        round_commitments: [round_count]?Commitment = undefined,
        cell_counts: [round_count]usize = undefined,
        cell_offsets: [round_count]usize = undefined,
        rounds_buf: [round_count]RoundMessage = undefined,
        cell_storage: [cell_cap]Scalar = undefined,

        pub fn rounds(self: *Self) []const RoundMessage {
            inline for (0..round_count) |round_index| {
                const start = self.cell_offsets[round_index];
                self.rounds_buf[round_index] = .{
                    .commitment = self.round_commitments[round_index],
                    .cells = self.cell_storage[start..][0..self.cell_counts[round_index]],
                };
            }
            return self.rounds_buf[0..];
        }
    };
}

fn totalRoundCellCount(comptime spec: Spec) usize {
    comptime {
        var total: usize = 0;
        for (spec.round_cell_counts) |count| total += count;
        return total;
    }
}

/// Merges prover-ray-style public inputs into the proof's round messages so the
/// transcript replay and sub-verifiers see the same `(round, index)` cell
/// coordinates the compiled metadata was generated from. The proof round cells
/// omit any registered public-input cells; `public_inputs` supplies them in
/// registration order, matching prover-ray's `PublicInput`.
pub fn bindRoundMessages(
    comptime spec: Spec,
    rounds: []const RoundMessage,
    public_inputs: []const Scalar,
) Error!BoundRoundMessages(spec) {
    var bound: BoundRoundMessages(spec) = undefined;
    try bindRoundMessagesInto(spec, &bound, rounds, public_inputs);
    return bound;
}

/// Fills a caller-owned workspace rather than returning one by value.
///
/// The workspace holds every round cell (hundreds of KiB on large systems) and
/// the R5 linker stack is 8 MiB, so returning it by value put the
/// whole thing — plus a copy at the return — in `verify`'s frame. The R5 entry
/// point owns it in `.bss` instead and passes a pointer.
pub fn bindRoundMessagesInto(
    comptime spec: Spec,
    bound: *BoundRoundMessages(spec),
    rounds: []const RoundMessage,
    public_inputs: []const Scalar,
) Error!void {
    comptime validateSpec(spec);

    if (rounds.len != spec.round_cell_counts.len) return error.InvalidRoundCount;
    if (public_inputs.len != spec.refs.len) return error.InvalidPublicInputCount;

    var public_input_cursor: usize = 0;
    var cell_cursor: usize = 0;

    inline for (0..spec.round_cell_counts.len) |round_index| {
        const proof_round = rounds[round_index];
        const total_cells = spec.round_cell_counts[round_index];

        bound.*.round_commitments[round_index] = proof_round.commitment;
        bound.*.cell_counts[round_index] = total_cells;
        bound.*.cell_offsets[round_index] = cell_cursor;

        var proof_cell_index: usize = 0;
        for (0..total_cells) |cell_index| {
            const flat_index = cell_cursor + cell_index;
            var value: Scalar = undefined;
            if (public_input_cursor < spec.refs.len and
                spec.refs[public_input_cursor].round == round_index and
                spec.refs[public_input_cursor].index == cell_index)
            {
                const ref = spec.refs[public_input_cursor];
                value = public_inputs[ref.statement_index];
                public_input_cursor += 1;
            } else {
                if (proof_cell_index >= proof_round.cells.len) return error.InvalidRoundCellCount;
                value = proof_round.cells[proof_cell_index];
                proof_cell_index += 1;
            }

            // Soundness-critical: the wire tag decides how the cell is absorbed
            // into the transcript (1 or 6 elements), so it must match the
            // declared field. Without this check a prover could re-send a base
            // value in extension form and choose between transcripts.
            if ((value == .ext) != cellIsExt(spec, flat_index)) return error.CellFieldMismatch;
            bound.*.cell_storage[flat_index] = value;
        }

        if (proof_cell_index != proof_round.cells.len) return error.InvalidRoundCellCount;
        cell_cursor += total_cells;
    }
}

/// Reports whether the cell at `flat_index` (see `Spec.cell_ext_bits`) is
/// declared an extension-field value.
///
/// CRUCIAL: callers must have run `comptime validateSpec(spec)` first. Only
/// that check ties `cell_ext_bits` to the spec's cell count.
fn cellIsExt(comptime spec: Spec, flat_index: usize) bool {
    return (spec.cell_ext_bits[flat_index / 64] >> @intCast(flat_index % 64)) & 1 == 1;
}

fn maxRoundCellCount(comptime spec: Spec) usize {
    var max_cells: usize = 0;
    for (spec.round_cell_counts) |count| {
        if (count > max_cells) max_cells = count;
    }
    return max_cells;
}

fn validateSpec(comptime spec: Spec) void {
    // The statement_index uniqueness scan below is O(refs.len^2); the
    // shared-randomness contribution alone contributes 328 refs, which pushes
    // some cases past the compiler's default 1000-backwards-branch quota.
    @setEvalBranchQuota(1_000_000);

    const total_cells = totalRoundCellCount(spec);
    if (spec.cell_ext_bits.len != (total_cells + 63) / 64)
        @compileError("public_input spec: cell_ext_bits must hold one bit per round cell");
    if (total_cells % 64 != 0 and spec.cell_ext_bits[spec.cell_ext_bits.len - 1] >> (total_cells % 64) != 0)
        @compileError("public_input spec: cell_ext_bits has bits set past the last round cell");

    for (spec.refs, 0..) |ref, i| {
        if (ref.statement_index >= spec.refs.len)
            @compileError("public_input spec: refs statement_index out of range");
        if (ref.round >= spec.round_cell_counts.len)
            @compileError("public_input spec: refs round out of range");
        if (ref.index >= spec.round_cell_counts[ref.round])
            @compileError("public_input spec: refs index out of range for round");

        if (i > 0) {
            const prev = spec.refs[i - 1];
            if (ref.round < prev.round or (ref.round == prev.round and ref.index <= prev.index))
                @compileError("public_input spec: refs must be strictly sorted by (round, index)");
        }

        for (spec.refs[i + 1 ..]) |other| {
            if (other.statement_index == ref.statement_index)
                @compileError("public_input spec: refs statement_index values must be unique");
        }
    }
}
