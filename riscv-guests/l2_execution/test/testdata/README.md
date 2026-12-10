# l2-execution test data

Inputs for the l2-execution guest. Each `.ssz` file is one extended guest input (schema `0x0002`).

## `stateless_input.ssz`

A small mock Amsterdam block used as the default input for `make -C riscv-guests/l2_execution` exec, debug, and trace. It is block 1 on chain id 1, with an empty transaction list, gas used 0, and a gas limit of 120,000,000. The witness covers the system contracts touched by an empty block.

## `devnet7/` - legacy blocks

Repurposed blocks from Glamsterdam devnet 7 with gas used ranging from 200k to 17M. The name ends with the approximate gas used.

| File | Gas used | Nb txs |
|---|---:|---:|
| `block_amsterdam_200k.ssz` | 198,237 | 5 |
| `block_amsterdam_51584_280k.ssz` | 279,568 | 19 |
| `block_amsterdam_330k.ssz` | 328,192 | 10 |
| `block_amsterdam_52861_2M.ssz` | 2,241,055 | 30 |
| `block_amsterdam_52866_17M.ssz` | 16,713,541 | 140 |

## `Linea mainnet` - blocks with gas up to 5M

This directory does not contain the Linea mainnet blocks. You can find them in [Release `testdata/linea-mainnet-osaka-27434569-27434718`](https://github.com/LFDT-Lineth/lineth-monorepo/releases/tag/testdata%2Flinea-mainnet-osaka-27434569-27434718) : it holds 150 consecutive Linea mainnet Osaka blocks, 27,434,569–27,434,718, with 2,576 transactions. `linea_mainnet_osaka_27434569_27434718.ssz` is one l2-execution input for that whole range. Gas used runs from 21,000 to 4,520,789. Here are the blocks gas usage spread in 20 buckets, with the transactions number range included in these blocks.

| Bucket | Gas used | Nb of Blocks | Txs (min–max) |
|---:|---|---:|---|
| 1 | 21,000 – 245,989 | 53 | 1–5 |
| 2 | 245,989 – 470,979 | 18 | 1–13 |
| 3 | 470,979 – 695,968 | 14 | 3–20 |
| 4 | 695,968 – 920,958 | 13 | 3–27 |
| 5 | 920,958 – 1,145,947 | 13 | 4–33 |
| 6 | 1,145,947 – 1,370,937 | 6 | 36–38 |
| 7 | 1,370,937 – 1,595,926 | 10 | 22–44 |
| 8 | 1,595,926 – 1,820,916 | 10 | 29–53 |
| 9 | 1,820,916 – 2,045,905 | 5 | 35–53 |
| 10 | 2,045,905 – 2,270,894 | 0 | — |
| 11 | 2,270,894 – 2,495,884 | 0 | — |
| 12 | 2,495,884 – 2,720,873 | 3 | 10–74 |
| 13 | 2,720,873 – 2,945,863 | 1 | 40 |
| 14 | 2,945,863 – 3,170,852 | 1 | 90 |
| 15 | 3,170,852 – 3,395,842 | 0 | — |
| 16 | 3,395,842 – 3,620,831 | 0 | — |
| 17 | 3,620,831 – 3,845,821 | 0 | — |
| 18 | 3,845,821 – 4,070,810 | 0 | — |
| 19 | 4,070,810 – 4,295,800 | 1 | 61 |
| 20 | 4,295,800 – 4,520,789 | 2 | 65–66 |

## `ethereum_sepolia/` - large blocks

Repurposed blocks from Ethereum Sepolia to source larger blocks, split by approximate gas used.

- `17M/` holds five blocks around 17M gas

  | Block # | Gas used | Nb Txs |
  |---:|---:|---:|
  | 12,248,092 | 16,998,300 | 64 |
  | 12,248,481 | 17,001,360 | 61 |
  | 12,249,406 | 16,427,610 | 105 |
  | 12,250,037 | 16,807,739 | 104 |
  | 12,259,148 | 16,176,410 | 97 |

- `30M/` holds two blocks around 30M gas

  | Block | Gas used | Transactions left |
  |---:|---:|---:|
  | 12,251,858 | 29,998,710 | 135 |
  | 12,259,064 | 29,731,146 | 84 |

