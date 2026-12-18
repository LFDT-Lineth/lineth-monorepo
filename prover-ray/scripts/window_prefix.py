"""Write the first K blocks of an extended (0x0002) l2-execution input.

usage: window_prefix.py IN.ssz OUT_DIR K [K ...]
Writes OUT_DIR/window_<K>.ssz for each K. The chain config and parent ftx
fields are copied unchanged; the payload list keeps its first K payloads.
"""
import struct, sys
from pathlib import Path

PRIVATE_INPUT_FIXED = 32 + 8 + (20 + 20 + 8 + 7 * 20) + 4  # 232

def split(data):
    assert data[:2] == b"\x00\x02", "not a 0x0002 extended input"
    body = data[2:]
    head = body[:PRIVATE_INPUT_FIXED]
    (list_off,) = struct.unpack_from("<I", head, PRIVATE_INPUT_FIXED - 4)
    assert list_off == PRIVATE_INPUT_FIXED
    lst = body[PRIVATE_INPUT_FIXED:]
    (first,) = struct.unpack_from("<I", lst, 0)
    n = first // 4
    offs = [struct.unpack_from("<I", lst, 4 * i)[0] for i in range(n)] + [len(lst)]
    return head, [lst[offs[i]:offs[i + 1]] for i in range(n)]

def join(head, payloads):
    table = 4 * len(payloads)
    out, off = bytearray(), table
    for p in payloads:
        out += struct.pack("<I", off)
        off += len(p)
    for p in payloads:
        out += p
    return b"\x00\x02" + head + bytes(out)

def main():
    src, out_dir, ks = Path(sys.argv[1]), Path(sys.argv[2]), [int(k) for k in sys.argv[3:]]
    data = src.read_bytes()
    head, payloads = split(data)
    assert join(head, payloads) == data, "re-encoding does not round-trip"
    print(f"{src}: {len(payloads)} payloads")
    out_dir.mkdir(parents=True, exist_ok=True)
    for k in ks:
        assert 1 <= k <= len(payloads)
        p = out_dir / f"window_{k}.ssz"
        p.write_bytes(join(head, payloads[:k]))
        print(f"{p}: {k} blocks, {p.stat().st_size} bytes")

if __name__ == "__main__":
    main()
