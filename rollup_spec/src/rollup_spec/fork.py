"""
The fork binding for the spec. An l2-execution guest binary executes one EVM
fork, Osaka or Amsterdam, chosen when it is built: `SUPPORTED_FORKS` lists them
and `DEFAULT_GUEST_FORK` is the fork of the default build.

`fork.py` is the only module that names forks — it re-exports the
execution-specs Amsterdam package for the types the spec reads, and defines the
fork identity carried on the wire. Amsterdam's transaction types, sender
recovery and blob-gas total are Osaka's, so they also serve Osaka blocks.
Supporting another fork is a deliberate edit here.

The SSZ stateless input encodes the fork as `PROTOCOL_FORKS.index(fork)`
(execution-specs `stateless_ssz.py`). That value is *derived* from the
`ProtocolFork` order — pinned by the execution-specs version in requirements.txt
— not hardcoded; Osaka is 17 and Amsterdam 20 at the pinned commit.

`ProtocolFork` is copied verbatim below because the pinned branch doesn't package
`execution_engine` (so `ethereum.forks.amsterdam.stateless` can't be imported);
the canonical import is attempted first, this copy is the fallback. Re-sync when
bumping the pin. Source: ethereum/execution-specs@a456712e04
(`forks/amsterdam/stateless.py`, `stateless_ssz.py`), pruned by PR #2926.

Downstream gap: a consumer pinned to a pre-prune index reads Amsterdam as 24, not
20. For example, Zesu is still on tests-zkevm@v0.4.1 (pre-prune), so the spec and
that build disagree on the wire until it re-syncs. The spec follows
execution-specs (which such engines mirror), so 20 is intended.

Fork identity and ProgramVK anchoring: the EVM fork is hardcoded into the exec
guest binary, so fork identity is carried by the **exec program VK**, not by a
separate fork-schedule public input. One conflation = one fork = one exec guest
binary = one approved exec VK; a new fork means a new exec guest and a new entry
on L1's approved-VK list, not a runtime branch here. Different conflations within
one aggregation may therefore use different forks (aggregation-grained), each
identified by its own exec VK. This keeps the spec single-fork-per-binary as
designed above.
"""

from enum import StrEnum

# Single place that names the active fork: other spec modules import these
# fork-specific types from here (re-exported via __all__) instead of importing
# `ethereum.forks.amsterdam` directly.
from ethereum.forks.amsterdam import vm
from ethereum.forks.amsterdam.blocks import Block, Header, Log, Withdrawal
from ethereum.forks.amsterdam.transactions import (
    AccessListTransaction,
    BlobTransaction,
    FeeMarketTransaction,
    LegacyTransaction,
    SetCodeTransaction,
    Transaction,
    decode_transaction,
    encode_transaction,
    recover_sender,
)
from ethereum.forks.amsterdam.fork import (
    BEACON_ROOTS_ADDRESS,
    HISTORY_STORAGE_ADDRESS,
    BlockChain,
    apply_body,
    get_last_256_block_hashes,
)
from ethereum.forks.amsterdam.bloom import logs_bloom
# The rollup's block truncation also reads Osaka blocks.
from ethereum.forks.osaka.blocks import Block as OsakaBlock, Header as OsakaHeader
from ethereum.forks.amsterdam.block_access_lists import (
    BlockAccessListBuilder,
    hash_block_access_list,
)
from ethereum.forks.amsterdam.vm.gas import calculate_total_blob_gas


try:
    # Preferred: the canonical enum straight from execution-specs.
    from ethereum.forks.amsterdam.stateless import ProtocolFork  # type: ignore
except ImportError:
    # Fallback: verbatim copy (see "SOURCE / RE-SYNC" above). Active because the
    # pinned branch does not package `execution_engine`, which `stateless.py`
    # imports at module load.
    class ProtocolFork(StrEnum):
        """
        Semantic execution-layer fork names understood by stateless inputs.

        Order is significant: it defines the SSZ `active_fork` index via
        `PROTOCOL_FORKS.index(...)`.
        """

        Frontier = "Frontier"
        Homestead = "Homestead"
        DAOFork = "DAOFork"
        TangerineWhistle = "TangerineWhistle"
        SpuriousDragon = "SpuriousDragon"
        Byzantium = "Byzantium"
        StPetersburg = "StPetersburg"
        Istanbul = "Istanbul"
        MuirGlacier = "MuirGlacier"
        Berlin = "Berlin"
        London = "London"
        ArrowGlacier = "ArrowGlacier"
        GrayGlacier = "GrayGlacier"
        Paris = "Paris"
        Shanghai = "Shanghai"
        Cancun = "Cancun"
        Prague = "Prague"
        Osaka = "Osaka"
        BPO1 = "BPO1"
        BPO2 = "BPO2"
        Amsterdam = "Amsterdam"


# Mirrors execution-specs `stateless_ssz.py`: PROTOCOL_FORKS = tuple(ProtocolFork);
# the SSZ enum value is the index into this tuple.
PROTOCOL_FORKS = tuple(ProtocolFork)

# The forks an l2-execution guest can be built for; a binary executes one of them.
SUPPORTED_FORKS = (ProtocolFork.Osaka, ProtocolFork.Amsterdam)

# The fork of the default l2-execution guest build.
DEFAULT_GUEST_FORK = ProtocolFork.Osaka


# Public surface: the fork identity plus the active-fork types re-exported for
# other spec modules to import from here.
__all__ = [
    "ProtocolFork",
    "PROTOCOL_FORKS",
    "SUPPORTED_FORKS",
    "DEFAULT_GUEST_FORK",
    "UnsupportedForkError",
    "require_supported_fork",
    "vm",
    "Block",
    "Header",
    "OsakaBlock",
    "OsakaHeader",
    "Log",
    "Withdrawal",
    "AccessListTransaction",
    "BlobTransaction",
    "FeeMarketTransaction",
    "LegacyTransaction",
    "SetCodeTransaction",
    "Transaction",
    "decode_transaction",
    "encode_transaction",
    "recover_sender",
    "BEACON_ROOTS_ADDRESS",
    "HISTORY_STORAGE_ADDRESS",
    "BlockChain",
    "apply_body",
    "get_last_256_block_hashes",
    "logs_bloom",
    "BlockAccessListBuilder",
    "hash_block_access_list",
    "calculate_total_blob_gas",
]


class UnsupportedForkError(ValueError):
    """A stateless input declared a fork no l2-execution guest is built for."""


def require_supported_fork(index: int) -> ProtocolFork:
    """
    Resolve a decoded SSZ `active_fork` index to its fork, which must be one an
    l2-execution guest can be built for (`SUPPORTED_FORKS`).
    """
    declared = PROTOCOL_FORKS[index] if 0 <= index < len(PROTOCOL_FORKS) else None
    if declared not in SUPPORTED_FORKS:
        seen = declared.value if declared is not None else f"<out-of-range:{index}>"
        supported = ", ".join(f"{f.value} (index {PROTOCOL_FORKS.index(f)})" for f in SUPPORTED_FORKS)
        raise UnsupportedForkError(
            f"stateless input declares fork index {index} ({seen}); this spec supports {supported}"
        )
    return declared
