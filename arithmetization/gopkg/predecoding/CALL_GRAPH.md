# Predecoding call graph

Overview of how the production code of this package fits together.

It is a simplified map, not a complete call graph (small helpers are  
left out so that the main flow stays readable), to help see the entry points

of the predecoding script. Edges point from caller to  
callee. Calls to the standard library and to `zkc` are not drawn.

The package has one file per step, plus `utils.go` for what they share (the
options, `bitWriter` and `BitArrayFromBytes`):

| File                | Step                                                         |
| ------------------- | ------------------------------------------------------------ |
| `prepare_inputs.go` | Runs the whole pipeline in one call, and traces interpreter inputs |
| `blobs.go`          | Turns the ELF and the guest input data into memory blobs     |
| `predecode.go`      | Turns the executable blobs into the decoded instruction rows |
| `encode_inputs.go`  | Turns the blobs and the rows into the interpreter inputs     |

## prepare_inputs.go

`PrepareInputs` is the one-call entry point: it loads the ELF, predecodes it,
maps the input data and encodes all the inputs. It holds no logic of its own.
The numbers give the order of its calls, and the boxes the file each call lands
in. The calls made by those functions are in the diagrams below.

```mermaid
flowchart TD
  classDef done fill:#c8f7c5,stroke:#2e7d32,color:#000

  subgraph utils.go
    applyOptions
  end

  subgraph blobs.go
    Load
    NewData
  end

  subgraph predecode.go
    predecode
  end

  subgraph encode_inputs.go
    encodeInputs
    DPEncode["DecodedProgram.EncodeInputs"]
  end

  PrepareInputs --> prepareInputs
  prepareInputs -->|1| applyOptions
  prepareInputs -->|2| Load
  prepareInputs -->|3| predecode
  prepareInputs -->|4| NewData
  prepareInputs -->|5| encodeInputs
  prepareInputs -->|6| DPEncode

  class PrepareInputs,prepareInputs done
  class applyOptions,Load,NewData,predecode,encodeInputs,DPEncode done
```

`TraceVerificationKey` is the KoalaBear, `vm.Uint32` wrapper.
`TraceVerificationKeyFor` loads the ELF, predecodes it, and traces only the
`decoded` input. `TraceR5InterpreterInputs` traces whichever input memories
the caller put in the map. Calls into `embedded` and `zkc` are not drawn.

```mermaid
flowchart TD
  classDef done fill:#c8f7c5,stroke:#2e7d32,color:#000

  subgraph blobs.go
    Load
  end

  subgraph predecode.go
    Predecode
  end

  TraceVerificationKey --> TraceVerificationKeyFor
  TraceVerificationKeyFor --> Load
  TraceVerificationKeyFor --> Predecode
  TraceVerificationKeyFor --> TraceR5InterpreterInputs

  class TraceVerificationKey,TraceVerificationKeyFor,TraceR5InterpreterInputs done
  class Load,Predecode done
```

## blobs.go

Turns an ELF and the guest input data into memory blobs.

- `Load` reads the loadable sections of the ELF into blobs.
- `NewData` maps the input data as blobs. The dotted edges are its options.

Not drawn: the helpers called by `extractBlobs` and `lengthPrefixedBlobs`.

```mermaid
flowchart TD
  classDef done fill:#c8f7c5,stroke:#2e7d32,color:#000

  Load --> extractBlobs

  NewData --> applyDataOptions
  NewData --> rawBlobs
  NewData --> lengthPrefixedBlobs
  applyDataOptions -.-> WithName
  applyDataOptions -.-> WithLengthPrefix

  class Load,extractBlobs done
  class NewData,applyDataOptions,rawBlobs,lengthPrefixedBlobs,WithName,WithLengthPrefix done
```

## predecode.go

Turns a loaded program into the decoded instruction rows.

- `Predecode` is the predecoding step alone. `executableImage` lays the
executable blobs out as one byte image, and `decodeImage` emits one record
per four-byte word of that image.
- `decodeInstruction` builds one record: `classifyInstruction` gives the compute
op, `unifiedOperands` the immediate and the registers, and `writeBits` packs
them.

The box holds the `utils.go` functions called from here. Not drawn: the options
(`WithMaxDecodedRecords`, `WithIncludeExecutable`, `WithSectionsWriter`) and
the helpers called by `executableImage`, `decodeITypeSemantic` and the
`assemble...` functions.

```mermaid
flowchart TD
  classDef done fill:#c8f7c5,stroke:#2e7d32,color:#000

  subgraph utils.go
    applyOptions
    writeBits
  end

  Predecode --> applyOptions
  Predecode --> predecode

  predecode --> executableImage
  predecode --> decodeImage

  decodeImage --> decodeInstruction
  decodeInstruction --> extractFields
  decodeInstruction --> instructionTypeFromOpcode
  decodeInstruction --> classifyInstruction
  decodeInstruction --> unifiedOperands
  decodeInstruction --> writeBits

  classifyInstruction --> decodeITypeSemantic
  classifyInstruction --> decodeRTypeSemantic
  classifyInstruction --> decodeSTypeSemantic
  classifyInstruction --> decodeBTypeSemantic
  classifyInstruction --> decodeJTypeSemantic
  classifyInstruction --> decodeUTypeSemantic
  classifyInstruction --> checkNoOp

  unifiedOperands --> decodeITypeSemantic
  unifiedOperands --> assembleITypeImm
  unifiedOperands --> assembleSTypeImm
  unifiedOperands --> assembleBTypeImm
  unifiedOperands --> assembleJTypeImm
  unifiedOperands --> assembleUTypeImm

  class applyOptions,writeBits done
  class Predecode,predecode,executableImage,decodeImage done
  class decodeInstruction,extractFields,instructionTypeFromOpcode,classifyInstruction,unifiedOperands done
  class decodeITypeSemantic,decodeRTypeSemantic,decodeSTypeSemantic,decodeBTypeSemantic,decodeJTypeSemantic,decodeUTypeSemantic,checkNoOp done
  class assembleITypeImm,assembleSTypeImm,assembleBTypeImm,assembleJTypeImm,assembleUTypeImm done
```

## encode_inputs.go

Turns the blobs and the decoded rows into the interpreter inputs. The names of
the six inputs are defined here.

- `EncodeInputs` encodes a program and additional blobs into the mapping
inputs.
- `DecodedProgram.EncodeInputs` encodes the result of `Predecode` into the
`instruction_base` and `decoded` inputs.

The box holds the `utils.go` function called from here. Not drawn: the helpers
called by `encodeInputs`.

```mermaid
flowchart TD
  classDef done fill:#c8f7c5,stroke:#2e7d32,color:#000

  subgraph utils.go
    BitArrayFromBytes
  end

  EncodeInputs --> applyInputOptions
  EncodeInputs --> encodeInputs
  encodeInputs --> BitArrayFromBytes

  DPEncode["DecodedProgram.EncodeInputs"] --> encodeInstructionBase
  DPEncode --> encodeDecodedRows
  encodeInstructionBase --> BitArrayFromBytes

  class BitArrayFromBytes done
  class EncodeInputs,applyInputOptions,encodeInputs done
  class DPEncode,encodeInstructionBase,encodeDecodedRows done
```
