# contracts

gramsrv's own smart contracts, Apache-2.0 (see [`../LICENSE`](../LICENSE)).
Provenance and the clean-room rule are recorded in
[`../docs/ton-contracts-provenance.md`](../docs/ton-contracts-provenance.md);
the ABIs they implement are specified in
[`../docs/ton-abi-v2.md`](../docs/ton-abi-v2.md).

Layout:

- `gift-market/` — the marketplace escrow contract ABI v2 (`SaleCreate`,
  `OfferCreate`, …).
- `mint/` — the collectible-gift collection and item contracts (mint ABI v2).
- `auction/` — the name-auction escrow contract (auction ABI v2).
- `nft-v1.1/` — (planned) the vendored MIT `ton-blockchain/acton-contracts`
  reference package, kept as-is under its own license.

Every contract file carries an `SPDX-License-Identifier: Apache-2.0` header, and
is written against the behavior specification — not translated from any GPL-3.0
source.
