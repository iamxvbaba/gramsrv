// SPDX-License-Identifier: Apache-2.0
// gramsrv gift-marketplace ABI v2 storage (docs/ton-abi-v2.md).

// Sale phases. The numeric values are part of the wire/storage contract.
const SALE_WAITING: uint8 = 0
const SALE_ACTIVE: uint8 = 1
const SALE_SOLD: uint8 = 3
const SALE_CANCELLED: uint8 = 5

// Offer phases.
const OFFER_PENDING: uint8 = 0
const OFFER_ACCEPTED: uint8 = 1
const OFFER_DECLINED: uint8 = 2
const OFFER_CANCELLED: uint8 = 3
const OFFER_EXPIRED: uint8 = 4

// SaleCreate mode bit 0: fixed price (otherwise offers-only).
const SALE_CREATE_MODE_FIXED: uint8 = 1

struct SaleState {
    seller: address
    price: coins
    royaltyBps: uint16
    royaltyRecipient: address
    offerMin: coins
    expiresAt: uint32
    mode: uint8
    phase: uint8
}

struct OfferState {
    item: address
    buyer: address
    recipient: address
    amount: coins
    expiresAt: uint32
    fineBps: uint16
    phase: uint8
}

type SalesMap = map<address, SaleState>
type OffersMap = map<uint64, OfferState>

struct GiftMarketStorage {
    owner: address
    sales: Cell<SalesMap>
    offers: Cell<OffersMap>
}

fun GiftMarketStorage.load(): GiftMarketStorage {
    return GiftMarketStorage.fromCell(contract.getData());
}

fun GiftMarketStorage.save(self) {
    contract.setData(self.toCell());
}

fun GiftMarketStorage.empty(owner: address): GiftMarketStorage {
    val sales: SalesMap = [];
    val offers: OffersMap = [];
    return {
        owner,
        sales: sales.toCell(),
        offers: offers.toCell(),
    };
}
