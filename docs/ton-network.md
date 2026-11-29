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
| `TELESRV_TON_GAS_FORWARD_NANOTON` | `0` | Extra TON attached so an undeployed recipient can process the message. |
| `TELESRV_TON_GAS_SEND_MODE` | `3` | Pay fees separately and ignore action-phase errors. Bit `128` (carry all balance) is refused. |
| `TELESRV_TON_GAS_BOUNCE` | `true` | Return an undeliverable transfer. |
| `TELESRV_TON_GAS_EXPIRY` | `60s` | Validity of the signed external message (5s..10m). |
| `TELESRV_TON_GAS_MAX_FEE_NANOTON` | `50000000` | Ceiling for the estimated network fee (max 1 TON). A per-transfer override can only lower it. |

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
web listener:

- `POST /tonconnect/bridge/message` `{session_id, app_request_id, body(base64), topic?, ttl_seconds?}` → `{msg_id}`
- `GET /tonconnect/bridge/message?session_id=&from=` → `{messages:[{msg_id, state, body, response, trace_id}], next}`

The session id is the capability. This is a simplified relay (JSON polling, no
client-scoped topic or string encryption); it is for deployments that do not run
the public TON Connect bridge.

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
refused, and settlement hands the name to the winner through an `Assigner` so
the ownership registry is updated exactly once. The `ton.AuctionChain` contract
remains for a future on-chain escrow.

On the gift side, `CompleteStarGiftWithdrawalOnChain` writes the mainnet
owner/gift addresses that CustomFragment verified, completing the
mint-on-chain → confirm → bind flow with real addresses.

`wallet.getNfts` is served from `NFTsByOwner` when an NFT chain is wired, so a
deployment on the offline simulator sees its inventory end to end.

`ChainService.TransferNFT` sends a TEP-62 transfer (`0x5fcc3d14`) from the
sender's custodial wallet to the new owner's address; the offline chain applies
it to the registry, so "send this NFT gift to a user" is exercised end to end
without a network. The same path serves collectible gifts, usernames and +888
numbers.

Name auctions are driven through the admin API (`/v1/name-auctions`: open, bid,
settle, plus list/detail/bids) and the admin panel's Name auctions page, not
MTProto — the client uses Fragment. Settlement binds the winner to the
username/phone registry rows through the `Assigner`, once.

Gasless is not a relay. The custodial server wallet already sponsors the
transfer fee, so `wallet.getGaslessInfo` reports the account's own address as
the relayer and `wallet.sendTransfer` accepts a `dataGasless` payload as the
same transfer. Both require a wired chain; without one they answer
`NOT_IMPLEMENTED` rather than guessing a relayer.

## Method surface

Every `wallet.*` method the client knows about is registered, so polling never
produces an "Unhandled RPC (compatibility trace)" warning. Implemented ones
answer; the rest answer honestly rather than pretending:

- `wallet.getTransactionsByIDs` / `getTransactionsByMsgHash` — resolved from a
  durable `wallet_chain_transactions` receipt store (recorded on each on-chain
  send); movements telesrv did not record are simply absent. An exact answer,
  never a guessed chain match.
- `wallet.enableBackup` / `disableBackup` / `exportSecretPhrase` /
  `fetchEncryptedSecretPhrasePart` / `getBackupHolderDcs` — **implemented** as an
  opaque encrypted-shard relay: the client encrypts and shards its own mnemonic
  and telesrv stores and returns the bytes (sealed at rest, bound to the wallet).
  It needs no key derivation, so it works for imported wallets whose owner holds
  the phrase; `wallet.getState` reports the backup capability flags. A deployment
  is a single DC, so the returned holder DC is the server's own; refused only when
  the wallet is unbound or no backup exists.
- `wallet.setCardStickers` — acknowledges and returns the current card
  (address/balance); no sticker store.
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
- `wallet.getGaslessInfo` — **available** when a chain is wired: the custodial
  server wallet sponsors the fee and the account's own address is the relayer.
  `wallet.sendTransfer` accepts a `dataGasless` payload as the same transfer.
- `messages.acceptUrlAuth` TON Connect OAuth — **accepted** when the session is
  owned by the user, connected, its proof re-verifies over the session challenge
  within a freshness window, and its dapp-origin matches the login request;
  otherwise refused.

TON Connect **OAuth** (`messages.acceptUrlAuth` with an
`inputTonConnectOauthSession`) is a separate web-login flow. It is accepted only
under the conditions above and refused outright when the TON Connect backend is
absent (`METHOD_INVALID`); the refusal path is pinned by tests, so a wallet
session can never be treated as a plain login.

## Testing

The chain layer is covered without a network: config/endpoint/gas validation,
address parsing, and the exact signed-message layout (signature verification,
opcode, wallet id, seqno, send mode, internal message). Only `TestOnlineProbe`
touches the real network and it is opt-in.

## Not yet implemented

Real-chain NFT writes: the network client reads live ownership through the
collection/item contracts, but `MintNFT` and `TransferNFT` need a collection
signer and the item contract, so the real client returns `ErrUnavailable`; the
offline chain implements both. On-chain auction escrow: name auctions run
server-side through `store.NameAuctionStore`, and `ton.AuctionChain` is kept for
a future on-chain escrow contract. Onramp: `payments.getOnramp*` /
`payments.createOnrampSession` refuse because no fiat provider is configured.
Capability metadata must not advertise any of these until they exist.
