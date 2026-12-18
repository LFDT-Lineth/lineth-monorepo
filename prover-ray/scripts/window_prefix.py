"""Write block ranges of an extended (0x0002) l2-execution input.

usage: window_prefix.py IN.ssz OUT_DIR RANGE [RANGE ...]
RANGE is K (the first K blocks, written to window_<K>.ssz) or A-B (blocks A
to B of the input, 1-based and inclusive, written to window_<A>-<B>.ssz). The
chain config and parent ftx fields are copied unchanged.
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
    src, out_dir, ranges = Path(sys.argv[1]), Path(sys.argv[2]), sys.argv[3:]
    data = src.read_bytes()
    head, payloads = split(data)
    assert join(head, payloads) == data, "re-encoding does not round-trip"
    print(f"{src}: {len(payloads)} payloads")
    out_dir.mkdir(parents=True, exist_ok=True)
    for r in ranges:
        if "-" in r:
            a, b = (int(x) for x in r.split("-"))
            name = f"window_{a}-{b}.ssz"
        else:
            a, b = 1, int(r)
            name = f"window_{b}.ssz"
        assert 1 <= a <= b <= len(payloads), r
        p = out_dir / name
        p.write_bytes(join(head, payloads[a - 1:b]))
        print(f"{p}: blocks {a}-{b} ({b - a + 1} blocks), {p.stat().st_size} bytes")

if __name__ == "__main__":
    main()
