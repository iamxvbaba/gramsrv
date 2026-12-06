# gramsrv auction (ABI v2)

gramsrv's own name-auction escrow contract, implementing the auction ABI in
[`../../docs/ton-abi-v2.md`](../../docs/ton-abi-v2.md). One contract hosts
auctions keyed by the name's 256-bit hash and escrows bids until settlement.

Apache-2.0. Provenance and the clean-room rule are in
[`../../docs/ton-contracts-provenance.md`](../../docs/ton-contracts-provenance.md).

## Build and test

```sh
acton build
acton test
```

`Acton.toml` pins Acton 1.2.1.

## Status

The contract builds cleanly with Acton 1.2.1, passes `acton check` with zero
warnings, and has a `tests/auction.test.tolk` suite covering the open/bid/settle
lifecycle, a below-minimum bid, settling early and reopening an existing
auction. v1 auctions are method-only server bookkeeping
(`internal/app/nameauction`), which remains the production path; this is the
on-chain escrow the ABI describes. The Go builders and parser in
`internal/ton/auction_v2.go` are the source of truth for the wire layout and are
pinned by tests.
