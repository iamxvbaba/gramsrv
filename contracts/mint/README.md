# gramsrv mint (ABI v2)

gramsrv's own collectible-gift collection and item contracts, implementing the
mint ABI specified in [`../../docs/ton-abi-v2.md`](../../docs/ton-abi-v2.md).
The collection mints items on a signed authorization from the mint authority;
the item is a standard TEP-62 NFT.

Apache-2.0. Provenance and the clean-room rule are in
[`../../docs/ton-contracts-provenance.md`](../../docs/ton-contracts-provenance.md).

## Build and test

```sh
acton build
acton test
```

`Acton.toml` pins Acton 1.2.1.

## Item addressing

An item's address depends only on `{ index, collection }`, so the withdrawal
verifier (`internal/customfragment/verifier.go`) can resolve it from the index
with `get_nft_address_by_index`. Owner and content are delivered to the item in
an `ItemInit` message after deployment, so they do not affect the address.

## Deployment note

A TON contract's code and storage layout are immutable, so the ABI version is
frozen once an address is live. New deployments use this v2 collection and set
`TELESRV_CUSTOM_FRAGMENT_ABI=v2` alongside the deployed collection address. The
already-deployed v1 collection keeps its legacy mint ABI so existing withdrawal
URLs keep resolving.

## Status

Both contracts build cleanly with Acton 1.2.1, pass `acton check` with zero
warnings, and have a `tests/mint.test.tolk` suite covering a signed mint that
deploys and initializes the item, and the refusal of an authorization for
another collection. The Go builder in `internal/customfragment/mintabi.go` is the
source of truth for the wire layout and is pinned by tests.
