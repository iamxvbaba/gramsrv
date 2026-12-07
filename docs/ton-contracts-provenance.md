# TON contract ABI provenance and licensing

gramsrv ships under **Apache-2.0** (see [`../LICENSE`](../LICENSE)). Its TON-side
contract ABIs are gramsrv's own and must remain distributable under that license.
This note records where each ABI comes from and the rule that keeps the tree
free of a GPL-3.0 tail.

## Why this rule exists

Apache-2.0 and GPL-3.0 are only one-way compatible: GPLv3 code may absorb
Apache-2.0 code, not the reverse. Copying GPL-3.0 contract source into the
repository, or translating it closely enough to be a derivative work, would
force the distributed whole under GPLv3. That is the "tail" we refuse.

Copyright protects the **expression** of a contract, not the **interface** it
exposes. Opcodes, message field layouts, storage layouts, getters, phase
machines and fee formulas are functional facts: re-implementing them for
interoperability is not a derivative work.

## Sources and their licenses

| Source | License | Use here |
| --- | --- | --- |
| `ton-blockchain/acton-contracts` (`contracts/nft-v1.1`) | MIT | May be vendored as-is. |
| `TelegramMessenger/telemint` (username auctions) | GPL-3.0 | **Functional reference only.** |
| `TelegramMessenger/gift-market` (`FixedSale` / `NftOffer`) | GPL-3.0 | **Functional reference only.** |
| TON TEP-62 / TEP-64 and the OP standard documents | public standard | May be implemented freely. |

## Clean-room rule

Any ABI that we do **not** own outright is produced as follows:

1. A behavior specification is written first (`docs/ton-abi-v2.md`), from
   observed on-chain behavior and the public standards, in our own words.
2. The implementation (Go builders/parsers and the Tolk contracts) is written
   against that specification, not against the GPL source.
3. No GPL-3.0 source file is copied, mechanically translated, or paraphrased
   into the repository.

Functional facts are recorded, expression is not. Where a fact is genuinely
ambiguous (a specific opcode value, a serialization detail), the value is
treated as an interface constant and re-derived from the specification, never
lifted from GPL source text.

## Owned ABIs (no external lineage)

These are gramsrv's designs and carry no third-party copyleft:

- `internal/ton/giftmarket.go` / `giftmarket_v2.go` — the collectible-gift
  marketplace ABI.
- `internal/ton/staking.go` — the staking-pool ABI.
- `internal/ton/auction.go` — the name-auction ABI.
- `internal/customfragment` + the mint ABI — the collectible-gift mint flow.

Anything under `contracts/` is gramsrv's own work and is Apache-2.0 (`SPDX-License-Identifier: Apache-2.0`), unless a vendored MIT package states otherwise.

## History note

An earlier draft of `docs/custom-fragment.md` described the mint contract as a
"Tolk rewrite of Telegram's GPL-3.0 TeleMint contracts". That description is
removed: the mint ABI is gramsrv's own, and it is implemented against the
behavior specification, not as a translation of GPL source.
