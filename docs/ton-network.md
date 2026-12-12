# Real TON network

This document describes telesrv's real TON blockchain integration: how a wallet
balance becomes a live on-chain balance, how a Gram transfer is signed and
submitted from a server-custodied wallet, and how to point the server at the
public network or a self-hosted node.

The integration is **off by default**. With `TELESRV_TON_ENABLE` unset, the
wallet keeps reading its local nanoton ledger and internal transfers stay local,
exactly as before. Enabling it switches the balance source and the transfer path
to the chain; the wallet identity, custody and RPC surface are unchanged.

## Pieces

| Piece | Location | Responsibility |
| --- | --- | --- |
| Chain client | `internal/ton` | Connect to a network, read account/balance/seqno, submit a signed external message, gas policy. Knows nothing about wallet or gifts. |
| Chain signing | `internal/app/wallet/chain.go` | Build and sign the wallet-engine transfer from a sealed custody key, and the on-chain balance source. |
| Config | `internal/config` | Parse and validate `TELESRV_TON_*`. |
| Wiring | `cmd/telesrv/main.go` | Build the client, probe it, and attach balance + chain service to the wallet. |
| RPC route | `internal/rpc/wallet_gram_transfer.go` | When the chain is enabled, `wallet.sendTransfer` executes on-chain instead of the ledger. |

## Custody model

Transfers are **custodial**: `inputWalletNew` already generates a per-account
Ed25519 wallet whose private key is sealed with the wallet master key
(`TELESRV_WALLET_KEY_FILE`) and stored in `TELESRV_WALLET_STATE_DIR`. The server
opens that key for the duration of one transfer, signs, and discards the
plaintext. Imported wallets have no server-held key, so they cannot send through
this path; the RPC answers `WALLET_TRANSFER_DISABLED`.

The wallet contract is the revision-00 "wallet engine" the address derivation in
`internal/app/wallet/proof.go` already pins. A transfer body is:

```
op:0x63896e75 | wallet_id:32 | expiry:32 | seqno:32 | send_mode:8 | ref(internal_message)
```

and the external message carries `signature:512 | ref(body)`. A wallet that has
never sent is not deployed yet, so its first outgoing message also carries the
account's `StateInit`.

## Connecting

### Public network (online by default)

Enabled with the public pool selects the official lite-server config for the
network and opens a live connection on first use:

```dotenv
TELESRV_TON_ENABLE=true
TELESRV_TON_NETWORK=mainnet            # or testnet
TELESRV_TON_USE_PUBLIC_POOL=true
```

### Self-hosted node

List one or more lite servers as `host:port=base64publickey`. They are used
alongside the public pool, or alone when it is disabled:

```dotenv
TELESRV_TON_ENABLE=true
TELESRV_TON_USE_PUBLIC_POOL=false
TELESRV_TON_LITESERVERS=127.0.0.1:4443=AbCd...=,[::1]:4443=AbCd...=
```

Disabling the public pool without listing a server is a startup error rather
than a silent fall back to the public network.

### Startup probe

When enabled, startup performs one masterchain read and logs
`ton network online` or a warning. A probe failure is not fatal: the server runs
and chain calls fail closed until the node recovers. Set
`TELESRV_TEST_TON_ONLINE=1` to run the same probe from the test suite:

```powershell
$env:TELESRV_TEST_TON_ONLINE="1"; go test ./internal/ton -run TestOnlineProbe -count=1
```

## Gas

The fee itself is set by validators; the policy controls what telesrv can spend
and how the message behaves:

| Setting | Default | Meaning |
| --- | --- | --- |
| `TELESRV_TON_GAS_FORWARD_NANOTON` | `0` | Extra TON attached to the message and delivered with the transfer (not a separate processing fee). Zero sends exactly the amount. |
| `TELESRV_TON_GAS_SEND_MODE` | `3` | Pay fees separately and ignore action-phase errors. Bit `128` (carry all balance) is refused. |
| `TELESRV_TON_GAS_BOUNCE` | `true` | Return an undeliverable transfer. |
| `TELESRV_TON_GAS_EXPIRY` | `60s` | Validity of the signed external message (5s..10m). |
| `TELESRV_TON_GAS_MAX_FEE_NANOTON` | `50000000` | Fee ceiling reserved from the sender's balance on top of the amount (max 1 TON). A per-transfer override can only lower it. |

## Transfers

`wallet.sendTransfer` keeps the existing wire format: a one-use
`account.getTmpPassword` authorization plus the recipient, amount and comment.
Authorization is verified with `CheckTmpPassword`. When the chain is enabled,
the server then:

1. requires the recipient to have a wallet binding,
2. loads and opens the sender's sealed key,
3. reads the account state and sequence number,
4. refuses if the balance cannot cover amount + forward,
5. builds the signed external message and submits it,
6. returns a sent-transaction receipt and a fresh balance.

On-chain transfers are not written to the local ledger and no chat service
message is fabricated: the money movement is real and its history is the chain.
Clients recover the balance from `wallet.getState` after reconnect.

## TON Connect

telesrv is the wallet backend for the client's built-in TON Connect wallet.
When the in-app wallet is enabled, the nine `wallet.tonConnect*` methods drive a
real session (`internal/app/tonconnect`):

| Method | Behaviour |
| --- | --- |
| `createSession` | Opens a session from a dapp client id + manifest URL (the manifest is fetched over HTTPS). |
| `getSessions` | Lists the account's sessions. |
| `registerKey` | Binds the wallet client id and returns a registration challenge. |
| `submitConnectResult` | Verifies the wallet's Ed25519 signature over the challenge against the `ton_addr` public key and records the wallet address. |
| `getPending` | Returns the session and its pending requests. |
| `claimRequest` | Marks a request claimed or declined. |
| `submitResponse` | Stores the wallet's serialized answer for the dapp. |
| `nextEventId` | Monotonic per-session event counter. |
| `closeSession` | Closes the session. |

Without the backend the two read-only methods answer honestly (no sessions, no
events) and the rest refuse `WALLET_UNAVAILABLE`, so an unconfigured deployment
is unchanged.

Dapps talk to a session through the minimal HTTP relay mounted on the public
web listener. The capability is the session's **random 53-bit id** (assigned by
the server, never a sequence) plus the session's dapp client id; the relay is
also per-IP rate-limited. A closed or aged-out (24h) session is refused:

- `POST /tonconnect/bridge/message` `{session_id, dapp_client_id, app_request_id, body(base64), topic?, ttl_seconds?}` → `{msg_id}`
- `GET /tonconnect/bridge/message` with query parameters `session_id`, `dapp_client_id` and `from` → `{messages:[{msg_id, state, body, response, trace_id}], next}`

This is a simplified relay (JSON polling, no client-scoped topic or string
encryption); it is for deployments that do not run the public TON Connect
bridge. The session id is the capability, so it must be treated as a secret.

The bridge's per-IP rate limit keys on the socket address (`RemoteAddr`). Behind a
reverse proxy every dapp shares one bucket, so a deployment behind one should
enforce its own limit at the proxy.

## NFT gifts, usernames and +888 numbers

On-chain assets share two chain contracts:

- `ton.NFTChain` — `NFT`, `NFTsByOwner`, `MintNFT`, `TransferNFT`, with the
  standard TEP-62 opcodes (`0x5fcc3d14`, `0x05138d91`, mint `0x1`).
- `ton.AuctionChain` — `CreateAuction`, `BidAuction`, `SettleAuction`,
  `Auction`, `Bids`.

The offline chain implements both fully: an in-memory NFT registry (mint,
transfer with an owner check, owner paging) and a name auction engine (create,
bid above the minimum and current leader, settle after the deadline). The real
client reads live NFT ownership through the collection/item contracts and
refuses the deployment-specific writes (mint/transfer need a collection signer
and the item contract).

`internal/app/nameauction` runs collectible username and +888 number auctions.
Bids and settlement are persisted through `store.NameAuctionStore` (Postgres in
production, in-memory in tests); a live name is unique, overbids and ties are
refused, and settlement hands the name to the winner through the `Assigner` so
the ownership registry is updated exactly once. When
`TELESRV_TON_AUCTION_ADDRESS` is set the auction is additionally escrowed on
chain: `internal/ton/auction_v2.go` builds the ABI v2 bodies and a reconciler
opens, mirrors and settles them (see [Name-auction escrow](#name-auction-escrow)).

On the gift side, `CompleteStarGiftWithdrawalOnChain` writes the mainnet
owner/gift addresses that CustomFragment verified, completing the
mint-on-chain → confirm → bind flow with real addresses.

`wallet.getNfts` is served from `NFTsByOwner` when an NFT chain is wired. The
offline simulator enumerates an account's inventory; the live lite-server client
has no owner index and reports an **empty collection** (not a provider error) for
`wallet.getNfts`.

`ChainService.TransferNFT` sends a TEP-62 transfer (`0x5fcc3d14`) from the
sender's custodial wallet to the new owner's address; the offline chain applies
it to the registry, so "send this NFT gift to a user" is exercised end to end
without a network. The same path serves collectible gifts, usernames and +888
numbers.

Name auctions are **admin bookkeeping first**: the admin API drives open/bid/settle
and stores them in `name_auctions` / `name_auction_bids`. Bids are validated TON
addresses; `owner_address` is optional and validated too. Settlement marks the
auction settled and hands the name to the winner through the `Assigner`: the
production `RegistryAssigner` resolves the winning wallet address back to its
account and moves the collectible username or +888 number, keyed by the auction
id so a retry is a no-op. The optional on-chain escrow is described next.

## Name-auction escrow

`TELESRV_TON_AUCTION_ADDRESS` (with `TELESRV_TON_AUCTION_OWNER_USER_ID`, the
custody wallet that owns the contract) turns the auction into an escrowed one.
The ABI is `docs/ton-abi-v2.md`'s name-auction v2 (`contracts/auction`), keyed by
`sha256(name)` (`ton.AuctionNameHash`).

- **Open** attaches an `AuctionOpen` body from the custody wallet
  (`wallet.ChainService.TransferBody`) so the auction and its floor exist on
  chain. **Settle** attaches `AuctionSettle`, releasing the winning bid to the
  contract owner before the name is handed over. The custody send only submits
  the external message; it does not observe the contract's exit code, so the
  convergence signal is the `auctionData` read below: `Settle` skips the release
  when the contract already reports the auction settled, and reconciliation
  retries until it does. Only the offline simulator surfaces
  `ton.ErrAuctionClosed` directly.
- **Bid mirroring** runs in `nameauction.Reconciler`: it reads the escrow auction
  through the contract's `auctionData` get-method (`ton.AuctionV2ByHash`) and
  imports on-chain bids that beat the stored leader. The offline simulator
  returns the full bid ladder (`AuctionV2Bids`); the live lite-client has no event
  index, so it falls back to the highest-bid projection.
- **Reconciliation** is idempotent: a locally created auction absent from the
  chain is opened, a locally settled one whose escrow is still open is settled,
  and mirrored bids are deduplicated by amount.

`TELESRV_TON_AUCTION_OPEN_VALUE_NANOTON` (default `50000000`) is the value
attached to an open call. With no contract configured the whole feature is
inert, exactly as before.

A contract keeps a settled auction in its map forever, so a given name can be
auctioned on chain only once. A second auction for the same name cannot be
opened; `Reconcile` sees the already-settled on-chain entry and leaves the new
row as server-side bookkeeping instead of re-opening it (which the contract
rejects).

Gasless is **not available**: telesrv runs no fee relayer, and an on-chain
transfer's fee is paid from the sender's own custodial wallet. `wallet.getGaslessInfo`
reports it unavailable rather than showing the client "free transfers" while the
balance drops by amount plus fee. `wallet.sendTransfer` still accepts a
`dataGasless` payload as the same ordinary transfer.

## Layer 234 on-chain gift marketplace

`internal/ton/giftmarket.go` declares telesrv's own marketplace contract — a
self-hosted server needs its own contract, and gramsrv's ABIs are its own work
([ton-contracts-provenance.md](ton-contracts-provenance.md)). The contract is
versioned: `internal/ton/giftmarket.go` is the frozen v1 ABI (opcodes
`GMLS`/`GMUP`/`GMCN`/`GMBY`/`GMOF`/`GMOA`/`GMOD`/`GMOC`), and
`internal/ton/giftmarket_v2.go` is ABI v2 (specified in
[ton-abi-v2.md](ton-abi-v2.md)). The two opcode sets are disjoint, so a body is
classified by its opcode. `TELESRV_TON_GIFT_MARKET_ABI` (`v1` default, `v2`)
selects the message set `TELESRV_TON_GIFT_MARKET_ADDRESS` speaks; it must match
the deployed contract — an already-deployed contract cannot change version.

With `TELESRV_TON_GIFT_MARKET_ADDRESS` set, the
`payments.*StarGiftOnchain*` methods build the signed payloads the calling wallet
submits:

| Method | Result |
| --- | --- |
| `updateStarGiftOnchainPrice` / `cancelStarGiftOnchainSale` | `payments.starGiftOnchainSalePayload` (`nft_address`, `amount`, `payload`) |
| `buyStarGiftOnchain` | `payments.starGiftOnchainFixedSalePayload` (`sale_address`, messages to the marketplace) |
| `sendStarGiftOnchainOffer` | `payments.starGiftOnchainOfferTx` (`offer_id` = the request `random_id`) and a `messageActionStarGiftOnchainOffer` service message |
| `acceptStarGiftOnchainOffer` / `cancelStarGiftOnchainOffer` | `payments.starGiftOnchainOfferTx` (offer resolved by its service-message id) |
| `declineStarGiftOnchainOffer` | `Updates` |

The offline simulator applies both versions' bodies end to end (it dispatches on
the opcode). `starGiftUnique` projects `onchain_sale` / `fixed_sale` / `my_sale` /
`offer_min_amount` / `fee_bps` from the live listing. Without a configured
marketplace the methods fail closed with `STARGIFT_ONCHAIN_UNAVAILABLE`, and the
generic client refuses marketplace reads (a deployment layers its own reader,
like `NFTChain`).

`payments.withdrawStarsRevenueToWallet` debits the channel's Stars (or TON)
revenue and credits the creator in one transaction, authenticated by a one-use
`account.getTmpPassword` proof — the wallet-direct counterpart of
`payments.getStarsRevenueWithdrawalUrl`.

## Layer 236 wallet staking

`internal/ton/staking.go` declares telesrv's own staking-pool contract (Telegram's
staking ABI is closed): a single pool contract that escrows a stake per staker,
with opcodes `STKD` (deposit) / `STKW` (withdraw) and the body layout
`op:32 | query_id:64 | owner:address | amount:coins`. With
`TELESRV_TON_STAKING_POOL` set, the three Layer 236 methods are served:

| Method | Result |
| --- | --- |
| `wallet.getStakingInfo` | `walletStakingInfo` (`halted`, `deposits_closed`, `apr`, `staked`, `available`, `pending_ton`, `round_closes_at`) for the caller's wallet |
| `wallet.stake` | `walletStakingPrepared` (`destination` = pool, `value`, `body`) for the client to sign; `stake_all` resolves to the wallet's spendable balance |
| `wallet.unstake` | `walletStakingPrepared` for the client to sign; `withdraw_all` resolves to the caller's current stake |

The wallet must be **server-custodied** (an imported wallet has no server-held
key). Each prepared action is recorded in `wallet_chain_transactions` with a
staking action, so `wallet.getTransactionsByMsgHash` renders it as
`walletTransactionPeerStaking` (`deposit` / `withdraw` / `withdraw_pending`).
The offline simulator (`internal/ton/offline/staking.go`) applies the bodies end
to end — a pool state (total/per-staker stake, APR, round length, pending
withdrawals) with stake/unstake mutating it — so staking is fully exercisable
with `TELESRV_TON_NETWORK=offline`. Without a configured pool (or with TON
disabled) the family fails closed with `STAKING_UNAVAILABLE`. The online client
reads the owner's pool state through the pool's `get_staking_info` get-method
(`internal/ton/staking_client.go`), which returns the tuple `(halted,
deposits_closed, apr_basis_points, staked, available, pending_ton,
round_closes_at)`; a pool that does not implement that read (or returns a
different shape) reports the provider unavailable rather than inventing a figure.

## Method surface

Every `wallet.*` method the client knows about is registered, so polling never
produces an "Unhandled RPC (compatibility trace)" warning. Implemented ones
answer; the rest answer honestly rather than pretending:

- `wallet.getTransactionsByIDs` / `getTransactionsByMsgHash` — resolved from a
  durable `wallet_chain_transactions` receipt store (recorded on each on-chain
  send); movements telesrv did not record are simply absent. An exact answer,
  never a guessed chain match. The ids `wallet.getTransactions` derives for a
  chain movement are opaque handles, not the `random_id` this method keys on, so
  only a movement the submitting client already holds an id for resolves here.
- `wallet.enableBackup` / `disableBackup` / `exportSecretPhrase` /
  `fetchEncryptedSecretPhrasePart` / `getBackupHolderDcs` — **implemented** as an
  opaque encrypted-shard relay: the client encrypts and shards its own mnemonic
  and telesrv stores and returns the bytes (sealed at rest, bound to the wallet).
  It needs no key derivation, so it works for imported wallets whose owner holds
  the phrase; `wallet.getState` reports the backup capability flags. A deployment
  is a single DC, so the returned holder DC is the server's own; refused only when
  the wallet is unbound or no backup exists. `enableBackup` and `disableBackup`
  are destructive to the recovery material, so both require proof of key
  possession: the client first calls `wallet.getProofChallenge` and signs the
  returned challenge with the wallet key (`disableBackup` also accepts the account
  2FA password). The shards themselves stay opaque to telesrv.
- `wallet.setCardStickers` stores the card layout and background for a configured
  wallet with TON disabled. Only gifts bound to that user’s wallet in the local
  ledger are eligible. Their address-shaped identifiers are deterministic and
  are used by clients to match card items.
  `users.getFullUser` includes the wallet card only for the signed-in owner.
  This keeps the card layout, address and balance private on profile requests.
- `payments.getOnramp*` / `payments.createOnrampSession` — providers/base
  currencies empty, availability disallowed, limits/quote/session refused (no
  fiat provider configured).
- `toncenter.performApiRequest` — the account reads (`getAddressBalance`,
  `getAddressInformation`, `getExtendedAddressInformation`, `getWalletInformation`
  and JSON-RPC `runGetMethod` for `seqno`) are served from the wired chain, so a
  TON-enabled deployment does not answer `WALLET_PROVIDER_UNAVAILABLE` for the
  probe the client makes on the Money screen. Any other endpoint falls through to
  `TELESRV_WALLET_TONCENTER_API_KEY`; with neither source it still reports the
  provider as unavailable rather than fabricating a result.
- `wallet.getGaslessInfo` — **unavailable**: telesrv runs no fee relayer, so it
  reports the capability off rather than advertising free transfers the user
  pays for. `wallet.sendTransfer` still accepts a `dataGasless` payload as the
  same ordinary transfer.
- `messages.acceptUrlAuth` TON Connect OAuth — **accepted** when the session is
  owned by the user, connected, its proof re-verifies over the session challenge
  within a freshness window, and its dapp-origin matches the login request;
  otherwise refused.

TON Connect **OAuth** (`messages.acceptUrlAuth` with an
`inputTonConnectOauthSession`) is a separate web-login flow. It is accepted only
under the conditions above and refused outright when the TON Connect backend is
absent (`METHOD_INVALID`); the refusal path is pinned by tests. The proof is the
wallet's Ed25519 signature over the session challenge with a freshness window —
not the domain-separated `ton_proof` digest (see *Not yet implemented*).

The manifest fetcher used to resolve a dapp's identity is HTTPS-only, rejects
private/loopback/link-local addresses (including via a dial-time control hook, so
a redirect or DNS rebind cannot reach them) and refuses a manifest whose declared
`url` host differs from the host it was fetched from.

## Testing

The chain layer is covered without a network: config/endpoint/gas validation,
address parsing, and the exact signed-message layout (signature verification,
opcode, wallet id, seqno, send mode, internal message). Only `TestOnlineProbe`
touches the real network and it is opt-in.

## On-ramp (fiat → crypto into the wallet)

The `payments.getOnramp*` / `payments.createOnrampSession` family is wired to
`internal/app/onramp` through `rpc.Deps.Onramp`. That service holds only provider
metadata (crypto/base currencies, limits, methods) plus the server-side TON price
`nanoton_per_unit`; it never opens an invoice or credits a wallet itself.

With no `Onramp` wired the methods keep their historical fail-closed answers
(`getOnrampAvailability` not allowed, empty lists, `WALLET_UNAVAILABLE` for
limits/quote/session). Providers are declared through `TELESRV_ONRAMP_PROVIDERS`
(a JSON array). `getOnrampQuote` always answers `METHOD_INVALID` because the
generic seam has no rate source yet, so no quote capability is advertised.

`payments.createOnrampSession` requires `crypto_currency == "TON"` (and the
provider to list TON), ignores the client's `crypto_amount`, and prices the credit
server-side from `base_amount` and the provider's `nanoton_per_unit` for the
provider's **own** currency (a `base_currency` the rate was not priced for is
rejected, and `min_amount`/`max_amount` are enforced). The required `address` must
be the caller's own bound wallet: the credit is an internal ledger write, not an
on-chain delivery, so the destination cannot be somebody else's address.

`createOnrampSession` opens a `wallet_topup` payment intent through the
payment-provider layer; `paymentIntentSettler` credits the buyer's internal TON
wallet (`app/stargifts.CreditWalletTon`) once the gateway confirms, so the
credited amount is always derived from what the gateway charged. The credit is
idempotent on the intent token (a command-key dedupe on `ton_transactions`), so a
reconciler retry after a lost settled mark cannot double-credit. Without a
configured price or the payment-provider layer the method fails closed, rather
than opening an invoice the wallet can never be credited for.

Because the credit is a ledger write, the surface is only enabled while the wallet
reads its balance from that ledger. With `TELESRV_TON_ENABLED` (chain balance
source) the wiring logs a warning and leaves the on-ramp disabled, since a ledger
top-up would be invisible.


## Not yet implemented

- **Real-chain NFT writes**: the network client reads live ownership through the
  collection/item contracts, but `MintNFT` and `TransferNFT` need a collection
  signer and the item contract, so the real client returns `ErrUnavailable`; the
  offline chain implements both.
- **NFT owner indexer**: the lite-server API cannot list NFTs by owner, so the
  live client's `wallet.getNfts` reports an empty collection. With TON disabled,
  a configured wallet lists gifts bound to its address and original owner in
  the local ledger.
- **Auction escrow bid index**: the live lite-client cannot enumerate an
  auction's bid ladder, so the reconciler mirrors only the highest bid there; a
  full ladder needs an indexer layered on top (the offline chain has it).
- **TON Connect `ton_proof`**: `wallet.tonconnect*` OAuth verifies the wallet's
  Ed25519 signature over the session challenge, not the domain-separated
  `ton-proof-item-v2` digest a stock TON wallet emits.

Capability metadata must not advertise any of these until they exist.

## Ops note: enabling the chain changes the balance source

`TELESRV_TON_ENABLE` swaps `wallet.getState`'s balance to the on-chain account.
Any local-ledger balance (starting grants, internal-ledger transfers) stops being
visible in the wallet while remaining in the database; reconcile before enabling
it on an existing deployment.
