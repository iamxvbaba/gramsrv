# gramsrv gift market (ABI v2)

gramsrv's own collectible-gift marketplace escrow contract, implementing the ABI
specified in [`../../docs/ton-abi-v2.md`](../../docs/ton-abi-v2.md). One
configured contract holds listings (escrowed NFTs, keyed by item address) and
offers (escrowed TON, keyed by the caller's random id).

Apache-2.0. Provenance and the clean-room rule are in
[`../../docs/ton-contracts-provenance.md`](../../docs/ton-contracts-provenance.md).

## Build and test

```sh
acton build
acton test
```

`Acton.toml` pins Acton 1.2.1. Everything here is gramsrv's own code, written to
the spec, not translated from any GPL-3.0 source.

## Deployment note

A TON contract's code and storage layout are immutable, so the ABI version is
frozen once an address is live. New deployments use this v2 contract and set
`TELESRV_TON_GIFT_MARKET_ABI=v2` alongside the deployed address; an
already-deployed v1 contract keeps its legacy ABI.

## Status

The contract builds cleanly with Acton 1.2.1, passes `acton check` with zero
warnings, and has a `tests/giftmarket.test.tolk` suite covering listing,
repricing, buy, offers and the permissionless expiry refund. The Go builders and
parsers in `internal/ton/giftmarket_v2.go` remain the source of truth for the
wire layout and are covered by round-trip tests.
