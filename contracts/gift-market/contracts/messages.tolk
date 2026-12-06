// SPDX-License-Identifier: Apache-2.0
// gramsrv gift-marketplace ABI v2 messages (docs/ton-abi-v2.md).

// TEP-62 ownership notification. The item is escrowed by transferring it to
// this contract with a SaleCreate (or OfferAccept) body as the forward payload,
// so the immediate sender is the item contract and the payload names the seller.
struct (0x05138d91) OwnershipAssigned {
    queryId: uint64
    previousOwner: address
    forwardPayload: RemainingBitsAndRefs
}

// TEP-62 forward payload is `Either Cell ^Cell`. An escrow body is far larger
// than 1023 bits, so a wallet can only deliver it as a ref; accept both forms.
fun unpackForwardPayload(payload: RemainingBitsAndRefs): slice {
    var p = payload;
    if (p.loadUint(1) == 1) {
        return p.loadRef().beginParse();
    }
    return p;
}

// TEP-62 transfer, used by the contract to move an escrowed item out.
struct (0x5fcc3d14) NftTransfer {
    queryId: uint64
    newOwner: address
    responseDestination: address?
    customPayload: cell?
    forwardAmount: coins
    forwardPayload: RemainingBitsAndRefs
}

struct (0xd53276db) Excesses {
    queryId: uint64
}

struct SaleRoyalty {
    recipient: address
    bps: uint16
}

struct (0x47560001) SaleCreate {
    queryId: uint64
    item: address
    seller: address
    price: coins
    offerMin: coins
    expiresAt: uint32
    mode: uint8
    // Royalty is nested in a ref so the body stays under the 1023-bit cell
    // limit (three addresses plus two coins would otherwise overflow).
    royalty: Cell<SaleRoyalty>
}

struct (0x47560002) SaleChangePrice {
    queryId: uint64
    item: address
    price: coins
}

struct (0x47560003) SaleCancel {
    queryId: uint64
    item: address
    feeRecipient: address
}

struct (0x47560004) SaleBuy {
    queryId: uint64
    item: address
    expectedPrice: coins
    recipient: address
}

struct (0x47560005) OfferCreate {
    queryId: uint64
    item: address
    amount: coins
    expiresAt: uint32
    fineBps: uint16
    recipient: address
    offerId: uint64
}

struct (0x47560006) OfferAccept {
    queryId: uint64
    item: address
    seller: address
    offerId: uint64
}

struct (0x47560007) OfferDecline {
    queryId: uint64
    item: address
    offerId: uint64
}

struct (0x47560008) OfferCancel {
    queryId: uint64
    item: address
    offerId: uint64
    feeRecipient: address
}

struct (0x47560009) OfferExpire {
    queryId: uint64
    item: address
    offerId: uint64
}

// An empty inline TEP-62 forward payload (Either = inline, zero bits).
fun emptyForwardPayload(): RemainingBitsAndRefs {
    return beginCell().storeBool(false).toSlice();
}

// Raw opcode values for peeking inside an OwnershipAssigned forward payload.
const OP_OWNERSHIP_ASSIGNED = 0x05138d91
const OP_SALE_CREATE = 0x47560001
const OP_OFFER_ACCEPT = 0x47560006
