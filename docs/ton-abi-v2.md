# gramsrv TON ABI v2

This document specifies gramsrv's own TON contract ABIs. It is the authority for
the on-chain message layouts that `internal/ton` builds and parses and that the
contracts under `contracts/` implement. It contains no third-party source; see
[ton-contracts-provenance.md](ton-contracts-provenance.md) for why that matters.

## Versioning and negotiation

- An ABI **version** is a small integer. `v1` is the 2025 legacy ABI; `v2` is
  the ABI specified here.
- A version is bound to a *configured contract address*. On TON a contract's
  address and storage layout are immutable, so an address always speaks exactly
  one version. The deployment selects the active version through configuration
  (`TELESRV_TON_GIFT_MARKET_ABI` and friends); the address tells the runtime
  which message set belongs to it.
- **Opcode sets are disjoint across versions.** A parser can therefore identify
  the version of a body from its opcode alone, and a runtime can keep reading a
  legacy contract while writing to a new one.
- Legacy builders and parsers are kept, marked deprecated (`v1`), and never
  change byte layout. New deployments use `v2`.

## Opcode namespaces

| Version | Prefix | Example |
| --- | --- | --- |
| v1 (legacy) | `0x474d????` ("GM…") | `GMLS` = `0x474d4c53` |
| v2 | `0x4756????` ("GV…") | `SaleCreate` = `0x47560001` |

The high 16 bits differ, so the two sets cannot collide.

## Gift marketplace v2

One escrow contract, at the configured marketplace address. It holds listings
(escrowed NFTs) and offers (escrowed TON), and is the only contract the Layer 234
`payments.*StarGiftOnchain*` methods address.

Single contract versus per-listing addresses is a deliberate choice: a
per-listing address derived from `StateInit` couples the Go layer to a specific
compiled code cell. A single configured contract keeps the ABI
deployment-agnostic. (A future v3 may add `StateInit`-derived per-listing
addresses without changing the v2 message semantics.)

Every body is `op:uint32 | query_id:uint64 | …`.

### Sale messages

| Message | Opcode | Fields after `query_id` |
| --- | --- | --- |
| `SaleCreate` | `0x47560001` | `item:address`, `seller:address`, `price:coins`, `offer_min:coins`, `expires_at:uint32`, `mode:uint8`, `royalty:ref(recipient:address, bps:uint16)` |
| `SaleChangePrice` | `0x47560002` | `item:address`, `price:coins` |
| `SaleCancel` | `0x47560003` | `item:address`, `fee_recipient:address` |
| `SaleBuy` | `0x47560004` | `item:address`, `expected_price:coins`, `recipient:address` |

`mode` bit 0 set means fixed price; clear means open to offers only.

`SaleCreate` is the *forward payload* of the TEP-62 NFT transfer that moves the
item into escrow, so the wallet sends the NFT to the marketplace with this body
attached. Because the immediate sender is then the NFT contract, the body names
the `seller`, and the contract authenticates the ownership notification's
`previousOwner` against it. The other sale messages are sent directly to the
marketplace. The royalty pair is nested in a ref because three addresses plus two
coins would exceed the 1023-bit cell limit (Acton rejects an oversized body).
The body is also delivered as a TEP-62 `Either` ref (`^Cell`) rather than inline
— it is far larger than 1023 bits, so a wallet must ref it, and the contract
accepts either form.

Sale phases: `waiting` (0) → `active` (1) → `sold` (3) / `cancelled` (5).

`mode` bit 0 gates immediate purchase: a listing with the fixed-price bit set
can be bought outright, an offers-only listing cannot.

Purchase rule:

```text
total(price) = price + floor(price × royalty_bps / 10000)
```

`SaleBuy` requires `expected_price ≥ current price` and attached value
`≥ total`; the seller receives `price`, the royalty recipient receives the
royalty, the item moves to `recipient`, and any excess returns to the payer (so
nothing is stranded in the contract). A non-owner may not change the price or
cancel; only an `active` sale can be bought.

### Offer messages

| Message | Opcode | Fields after `query_id` |
| --- | --- | --- |
| `OfferCreate` | `0x47560005` | `item:address`, `amount:coins`, `expires_at:uint32`, `fine_bps:uint16`, `recipient:address`, `offer_id:uint64` |
| `OfferAccept` | `0x47560006` | `item:address`, `seller:address`, `offer_id:uint64` |
| `OfferDecline` | `0x47560007` | `item:address`, `offer_id:uint64` |
| `OfferCancel` | `0x47560008` | `item:address`, `offer_id:uint64` |
| `OfferExpire` | `0x47560009` | `item:address`, `offer_id:uint64` (permissionless, at/after expiry) |

`OfferCreate` must be funded: the attached value must be `≥ amount`, and any
excess is refunded, so exactly `amount` is escrowed per offer. Against a live
listing the owner's `offer_min` is enforced (an offer below it is refused).
`offer_id` is the caller's Layer 234 `random_id`, so the client and the contract
agree on the id before the message is sent.

Offer phases: `pending` (0) → `accepted` (1) / `declined` (2) / `cancelled` (3) / `expired` (4).

Settlement rules:

- **Accept** (item owner only): the seller transfers the item to the marketplace
  with this body as the transfer's forward payload (so, like `SaleCreate`, the
  body names the `seller` because the sender is the item contract). The item
  transfers to the offer's `recipient` and the seller receives the full escrowed
  `amount`. An expired offer is refused, so the outcome cannot race
  `OfferExpire`. v2 does not model a per-offer royalty; a royalty-bearing
  collection can be handled by a later ABI version.
- **Decline** (item owner only): terminal; refunds the buyer in full, so a
  declined offer's funds cannot linger in the shared escrow.
- **Cancel** (buyer only): refunds the buyer. Before `expires_at` a fine
  `floor(amount × fine_bps / 10000)`, capped at `amount`, is paid to the
  **marketplace owner** (bound in the contract, not carried in the body, so the
  canceller cannot direct or reclaim it); at or after expiry there is no fine.
- **Expire** (anyone): at or after `expires_at` anyone may send `OfferExpire`
  (an ordinary permissionless internal message — there is no external-message
  entry point) to refund the buyer without a fine, so funds cannot get stuck.

### Getters

Read methods used by the runtime to project on-chain state:

| Getter | Opcode | Argument |
| --- | --- | --- |
| `GetSale` | `0x47560100` | `item:address` |
| `GetOffer` | `0x47560101` | `offer_id:uint64` |

## Mint v2 (collectible-gift withdrawal)

The mint flow is gramsrv's own. v2 keeps the existing externally visible
behaviour (a server-signed mint into a collection, then a TON Connect claim) but
changes the signed authorization and the mint message:

- `MintV2` opcode `0x47580101`.
- Body: `op:32 | ref(authorization) | signature:512`.
- Authorization:

  ```text
  scheme:8 | subwalletId:32 | validSince:32 | validUntil:32 |
  collection:address | itemIndex:256 | owner:address | ref(content)
  ```

- The signature is the Ed25519 signature over the authorization cell hash, made
  with the mint-authority key. `scheme` is `2`; `collection` binds the signature
  to the deployed collection so it cannot be replayed against another
  deployment.

The v1 collection already deployed stays readable through the legacy mint ABI
(opcode `0x4637289b`, authorization without the scheme tag or collection
address), so existing withdrawal URLs keep resolving. The Go builders are
`internal/customfragment/mintabi.go`; the contracts are `contracts/mint`.

## Name-auction v2

v1 (`ton.AuctionChain`) is method-only server bookkeeping; nothing is on chain.
v2 defines the escrow auction contract `contracts/auction` implements. An
auction is identified on chain by the name's 256-bit hash `sha256(name)`
(`ton.AuctionNameHash`), used as the map key.

Every body is `op:uint32 | query_id:uint64 | name_hash:uint256 | …`.

| Message | Opcode | Fields after `name_hash` |
| --- | --- | --- |
| `AuctionOpen` | `0x47570101` | `min_bid:coins`, `ends_at:uint32`, `owner:address` |
| `AuctionBid` | `0x47570102` | `amount:coins` (funds escrowed at the contract) |
| `AuctionSettle` | `0x47570103` | — |

Rules: only the configured contract **owner** may open an auction (opening names
the payout `owner`, so an unauthenticated open would let anyone claim every
bid), and `ends_at` must be in the future; a bid must attach `≥ amount`, be
`≥ min_bid` and strictly above the current leader, refund the previous leader and
return any excess; settle is only valid at or after `ends_at` and pays the
escrowed winning bid to the auction `owner`. The name itself is a server-side
usernames/+888 asset, so the contract only releases the funds. Go
builders/parser: `internal/ton/auction_v2.go`; the offline simulator applies the
bodies via `Chain.ApplyAuctionV2`.

telesrv reads an auction's escrow state through the contract's `auctionData`
get-method (`ton.AuctionV2GetMethod`, nullable `AuctionState` with fields
`(owner, min_bid, highest_bid, highest_bidder, ends_at, settled)`).
`internal/app/nameauction` wires the open/settle bodies and a reconciler that
mirrors on-chain bids and converges drift when `TELESRV_TON_AUCTION_ADDRESS` is
configured; without it the auction stays server-side bookkeeping.

## Staking

`internal/ton/staking.go` is already gramsrv's own ABI and is unchanged; it is
listed in the provenance note as owned work.

## NFT

NFT messages follow TEP-62 (`0x5fcc3d14` transfer, `0x05138d91`
ownership-assigned, `0xd53276db` excesses) — a public standard, not owned by any
of the GPL repositories.
