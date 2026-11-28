package ton

import "context"

// Transaction is a normalised on-chain movement, independent of whether it came
// from the real network or the offline simulator. AmountNanoton is always
// positive; the queried account's perspective is decided by the consumer by
// comparing Address with From/To.
type Transaction struct {
	// Hash is a stable identifier (the transaction or message hash, hex).
	Hash string
	// From and To are canonical addresses.
	From string
	To   string
	// AmountNanoton is the moved value, positive.
	AmountNanoton int64
	// Comment is the text note carried by the transfer, if any.
	Comment string
	// Date is the Unix time of the movement.
	Date int
	// Seqno is the sender wallet's sequence number, when known.
	Seqno uint32
}

// HistoryChain is implemented by chains that can page an account's transfers.
// cursor is opaque; an empty cursor starts from the newest movement and the
// returned cursor resumes after the page (empty means no more).
type HistoryChain interface {
	Transactions(ctx context.Context, address string, limit int, cursor string) (page []Transaction, next string, err error)
}
