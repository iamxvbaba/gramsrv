package paymentproviders

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/crypto/blake2b"
)

// Nano accepts XNO paid straight to the operator's own account, with no
// gateway in between. There is no hosted page and no signed callback: the
// checkout page renders a nano: QR payload, and the paid state is read from a
// Nano node the operator runs or trusts (StatusChecker), never from a request.
//
// Binding: every intent is invoiced a distinct raw amount (the converted price,
// rounded up to 10^-6 XNO, plus a random tag below 10^-11 XNO). That raw amount
// is the intent's provider payment id, so the existing unique index on
// (provider, provider_payment_id) ties one on-chain amount to one intent, and a
// block that already paid an intent can only ever resolve to that same,
// already-paid row. The provider holds no key or seed; it only reads the node.
type Nano struct {
	account  string
	pubKey   [32]byte
	nodeURL  string
	currency string
	price    *big.Rat // price of 1 XNO in currency units
	history  int
	client   *http.Client
	tag      func() (uint64, error)
	// pages and budget bound the receivable walk in Check (see receivableHas).
	pages  int
	budget time.Duration
}

// NanoConfig configures the Nano provider. Price is the price of one XNO in
// Currency (default USD), a fixed operator rate in the same way as the
// USD->RUB/EUR/CNY rates; the provider never fetches a price.
type NanoConfig struct {
	Account    string
	NodeURL    string
	Price      string
	Currency   string
	History    int
	HTTPClient *http.Client
}

const (
	nanoRawPerXNO = "1000000000000000000000000000000" // 10^30 raw = 1 XNO
	nanoRawStep   = "1000000000000000000000000"       // 10^24 raw = 10^-6 XNO
	nanoMaxRawLen = 39                                // 2^128-1 has 39 digits
)

var errNanoAddress = errors.New("nano: invalid account")

// NewNano validates the account checksum, the node URL and the price.
func NewNano(cfg NanoConfig) (*Nano, error) {
	pub, err := nanoDecodeAccount(strings.TrimSpace(cfg.Account))
	if err != nil {
		return nil, err
	}
	node := strings.TrimRight(strings.TrimSpace(cfg.NodeURL), "/")
	parsed, err := url.Parse(node)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("nano: node URL must be http(s)://host")
	}
	price, ok := new(big.Rat).SetString(strings.TrimSpace(cfg.Price))
	if !ok || price.Sign() <= 0 {
		return nil, fmt.Errorf("nano: price must be a positive decimal")
	}
	currency := strings.ToUpper(strings.TrimSpace(cfg.Currency))
	if currency == "" {
		currency = "USD"
	}
	history := cfg.History
	if history <= 0 {
		history = 200
	}
	client := cfg.HTTPClient
	if client == nil {
		client = newNanoHTTPClient()
	}
	return &Nano{
		account: nanoEncodeAccount(pub), pubKey: pub, nodeURL: node, currency: currency,
		price: price, history: history, client: client, tag: nanoRandomTag,
		pages: nanoReceivableMaxPages, budget: nanoReceivableBudget,
	}, nil
}

// nanoFromSettings is the factory for TELESRV_PAYMENT_NANO_*. It reports
// ok=false unless the account, the node URL and the price are all set and valid.
func nanoFromSettings(s Settings) (Provider, bool) {
	account, node, price := s.get("account"), s.get("node_url"), s.get("price")
	if account == "" || node == "" || price == "" {
		return nil, false
	}
	provider, err := NewNano(NanoConfig{
		Account: account, NodeURL: node, Price: price,
		Currency: s.get("currency"), History: s.int("history", 200),
	})
	if err != nil {
		return nil, false
	}
	return provider, true
}

// newNanoHTTPClient never follows a redirect, so the node URL the operator set
// is the only host the provider talks to.
func newNanoHTTPClient() *http.Client {
	return &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func nanoRandomTag() (uint64, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0, err
	}
	// 1 .. 2^63-1: below 10^19 raw, i.e. under 10^-11 XNO, and never zero.
	tag := binary.BigEndian.Uint64(b[:]) >> 1
	if tag == 0 {
		tag = 1
	}
	return tag, nil
}

func (p *Nano) ID() string          { return "nano" }
func (p *Nano) DisplayName() string { return "Nano (XNO)" }
func (p *Nano) Kind() Kind          { return KindCrypto }
func (p *Nano) Currency() string    { return p.currency }

// Create converts the charge to raw, adds the intent's tag and returns the
// raw amount as the provider payment id with a nano: QR payload.
func (p *Nano) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	_ = ctx
	base, err := p.rawFor(req.Amount)
	if err != nil {
		return Charge{}, err
	}
	tag, err := p.tag()
	if err != nil {
		return Charge{}, fmt.Errorf("nano: tag: %w", err)
	}
	// Check accepts only a raw amount a Nano block can carry, so an amount it
	// would refuse is never stored: a tiny PRICE or a huge basket fails here.
	raw, ok := nanoRaw(new(big.Int).Add(base, new(big.Int).SetUint64(tag)).String())
	if !ok {
		return Charge{}, fmt.Errorf("nano: amount %q is more raw than one Nano block can carry", req.Amount)
	}
	return Charge{
		ProviderPaymentID: raw,
		QRPayload:         "nano:" + p.account + "?amount=" + raw,
	}, nil
}

// rawFor converts a decimal amount in the provider currency to raw, rounded up
// to whole 10^-6 XNO so the payer is never asked for less than the price.
func (p *Nano) rawFor(amount string) (*big.Int, error) {
	value, ok := new(big.Rat).SetString(strings.TrimSpace(amount))
	if !ok || value.Sign() <= 0 {
		return nil, fmt.Errorf("nano: invalid amount %q", amount)
	}
	perXNO, _ := new(big.Int).SetString(nanoRawPerXNO, 10)
	step, _ := new(big.Int).SetString(nanoRawStep, 10)
	xno := new(big.Rat).Quo(value, p.price)
	scaled := new(big.Rat).Mul(xno, new(big.Rat).SetInt(perXNO))
	// ceil(scaled / step) * step
	num := new(big.Int).Mul(scaled.Denom(), step)
	q, r := new(big.Int).QuoRem(scaled.Num(), num, new(big.Int))
	if r.Sign() > 0 {
		q.Add(q, big.NewInt(1))
	}
	return q.Mul(q, step), nil
}

// VerifyCallback accepts a Nano node HTTP callback (or any notifier posting
// the same JSON). It carries no signature and proves nothing by itself: a send
// to this account names the raw amount, and the service then re-reads the node
// through Check before any intent is marked paid. It is still the only thing
// that starts that check, so the node's callback must be configured (see
// docs/payment-providers.md). The destination is read from the block's
// link_as_account, or from its 64-hex link when a notifier sends only that.
// Blocks that are not a send to this account are no-ops.
func (p *Nano) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	_ = header
	var msg struct {
		Amount  string          `json:"amount"`
		IsSend  string          `json:"is_send"`
		Subtype string          `json:"subtype"`
		Block   json.RawMessage `json:"block"`
	}
	if err := json.Unmarshal(body, &msg); err != nil {
		return Callback{}, fmt.Errorf("nano: decode callback: %w", err)
	}
	block := struct {
		Subtype       string `json:"subtype"`
		LinkAsAccount string `json:"link_as_account"`
		Link          string `json:"link"`
	}{}
	if raw := bytes.TrimSpace(msg.Block); len(raw) > 0 {
		// The node sends the block as a JSON string unless json_block is on.
		if raw[0] == '"' {
			var inner string
			if err := json.Unmarshal(raw, &inner); err != nil {
				return Callback{}, fmt.Errorf("nano: decode callback block: %w", err)
			}
			raw = []byte(inner)
		}
		if err := json.Unmarshal(raw, &block); err != nil {
			return Callback{}, fmt.Errorf("nano: decode callback block: %w", err)
		}
	}
	isSend := msg.IsSend == "true" || msg.Subtype == "send" || block.Subtype == "send"
	if !isSend {
		return Callback{}, nil
	}
	if !p.isOwnLink(block.LinkAsAccount, block.Link) {
		return Callback{}, nil
	}
	amount, ok := nanoRaw(msg.Amount)
	if !ok {
		return Callback{}, fmt.Errorf("nano: invalid callback amount")
	}
	return Callback{ProviderPaymentID: amount, Status: "trigger", Paid: true}, nil
}

// isOwnLink reports whether a send block's destination is this account, read
// from link_as_account when present, else from the 64-hex link.
func (p *Nano) isOwnLink(linkAsAccount, link string) bool {
	if linkAsAccount = strings.TrimSpace(linkAsAccount); linkAsAccount != "" {
		dest, err := nanoDecodeAccount(linkAsAccount)
		return err == nil && dest == p.pubKey
	}
	link = strings.TrimSpace(link)
	if len(link) != 64 {
		return false
	}
	b, err := hex.DecodeString(link)
	return err == nil && bytes.Equal(b, p.pubKey[:])
}

// Check reports the intent paid only when the node shows a confirmed send of
// exactly this raw amount to the account: still receivable, or already
// received in the latest history entries.
func (p *Nano) Check(ctx context.Context, providerPaymentID string) (Callback, error) {
	want, ok := nanoRaw(providerPaymentID)
	if !ok {
		return Callback{}, fmt.Errorf("nano: invalid payment id")
	}
	found, complete, err := p.receivableHas(ctx, want)
	if err != nil {
		return Callback{}, err
	}
	if found {
		return p.paid(want), nil
	}
	// The latest HISTORY entries are read in pages of nanoHistoryPage: a raw
	// entry carries the whole block, so one call for a large HISTORY would
	// outgrow the reply limit in rpc. Each page starts at the block the node
	// named as previous, and the walk ends after HISTORY entries or at the
	// account's first block.
	head := ""
	for remaining := p.history; remaining > 0; {
		count := min(remaining, nanoHistoryPage)
		remaining -= count
		params := map[string]string{
			"action": "account_history", "account": p.account, "count": fmt.Sprint(count), "raw": "true",
		}
		if head != "" {
			params["head"] = head
		}
		var history struct {
			History  json.RawMessage `json:"history"`
			Previous string          `json:"previous"`
		}
		if err := p.rpc(ctx, params, &history); err != nil {
			return Callback{}, err
		}
		var entries []struct {
			Type    string `json:"type"`
			Subtype string `json:"subtype"`
			Amount  string `json:"amount"`
			Hash    string `json:"hash"`
			Link    string `json:"link"`   // state block: the send it receives
			Source  string `json:"source"` // legacy receive/open block
		}
		if b := bytes.TrimSpace(history.History); len(b) > 0 && b[0] == '[' {
			if err := json.Unmarshal(b, &entries); err != nil {
				return Callback{}, fmt.Errorf("nano: decode history: %w", err)
			}
		}
		for _, entry := range entries {
			kind := entry.Subtype
			if kind == "" {
				kind = entry.Type
			}
			// With raw=true the account's first block is reported as "open"
			// (subtype of a state block, or type of a legacy one); it receives
			// funds exactly like a later "receive".
			if (kind != "receive" && kind != "open") || entry.Amount != want {
				continue
			}
			confirmed, err := p.confirmed(ctx, entry.Hash)
			if err != nil {
				return Callback{}, err
			}
			if !confirmed {
				// A wallet that receives as soon as the send is confirmed takes
				// it out of the receivable list before this receive is itself
				// confirmed. The send is what pays (receivableHas reads only
				// confirmed sends too), so a receive still awaiting confirmation
				// counts once the send it receives is confirmed.
				source := strings.TrimSpace(entry.Link)
				if source == "" {
					source = strings.TrimSpace(entry.Source)
				}
				if len(source) == 64 {
					if confirmed, err = p.confirmed(ctx, source); err != nil {
						return Callback{}, err
					}
				}
			}
			if confirmed {
				return p.paid(want), nil
			}
		}
		head = strings.TrimSpace(history.Previous)
		if head == "" || len(entries) == 0 {
			break
		}
	}
	if !complete {
		// Part of the receivable list was never read, so "unpaid" would be a
		// guess. The error leaves the intent pending and makes the webhook
		// fail visibly instead of answering as if the account had been read.
		return Callback{}, errNanoReceivableIncomplete
	}
	return Callback{ProviderPaymentID: want, Status: "unpaid"}, nil
}

// nanoHistoryPage is how many history entries Check asks for per node call.
// A raw=true entry is about 0.7 KB, so a page stays far below the 4 MiB rpc
// reads, and the default HISTORY of 200 is still a single call.
const nanoHistoryPage = 500

const (
	// nanoReceivablePage is how many receivable blocks Check advances per node
	// call. Each call asks for one more (count = page+1) so that a page of
	// page+1 blocks or fewer is known to be the last one without another call.
	nanoReceivablePage = 1000
	// nanoReceivableMaxPages caps the walk at 20,000 receivable blocks.
	nanoReceivableMaxPages = 20
	// nanoReceivableBudget caps the time the walk may take, leaving room under
	// the 15 s webhook write timeout for the history read that follows it.
	nanoReceivableBudget = 8 * time.Second
)

// errNanoReceivableIncomplete is returned by Check when the payment was not
// found and the receivable list could not be read to its end (page cap,
// deadline, or a node that ignores offset). It never reports a payment.
var errNanoReceivableIncomplete = errors.New("nano: receivable list not read to the end; payment state unknown")

// receivableHas reports whether a confirmed, not yet received send of exactly
// want raw is waiting on the account, and whether the whole receivable list
// was read (complete). It returns found=true only on an exact amount match.
//
// The request carries no threshold: released nodes consume offset for every
// confirmed receivable before they apply threshold, so thresholded pages
// overlap and an offset walk over them can stop before the payment. Without a
// threshold, offset and count count the same blocks on every node version, and
// the amount is matched here instead.
//
// The node returns blocks in send-hash order. Each call asks for page+1 blocks
// at offset k*page, so consecutive pages share one block: a reply of at most
// page blocks is the last page, and a reply with no block outside the previous
// page means the node ignored offset. Only the previous page's hashes are kept,
// so memory stays bounded by one page whatever the account holds. The walk
// stops, incomplete, after nanoReceivableMaxPages pages, after
// nanoReceivableBudget, or on a node that ignores offset.
func (p *Nano) receivableHas(ctx context.Context, want string) (found, complete bool, err error) {
	walkCtx, cancel := context.WithTimeout(ctx, p.budget)
	defer cancel()
	var prev map[string]struct{}
	for i := 0; i < p.pages; i++ {
		if walkCtx.Err() != nil {
			break
		}
		var receivable struct {
			Blocks json.RawMessage `json:"blocks"`
		}
		if err := p.rpc(walkCtx, map[string]string{
			"action": "receivable", "account": p.account,
			"count": fmt.Sprint(nanoReceivablePage + 1), "offset": fmt.Sprint(i * nanoReceivablePage),
			"source": "true", "include_only_confirmed": "true",
		}, &receivable); err != nil {
			if ctx.Err() == nil && walkCtx.Err() != nil {
				break // the walk's own deadline, not the caller's
			}
			return false, false, err
		}
		page := map[string]struct {
			Amount string `json:"amount"`
		}{}
		// An empty result is "" rather than {} on some node versions.
		if b := bytes.TrimSpace(receivable.Blocks); len(b) > 0 && b[0] == '{' {
			if err := json.Unmarshal(b, &page); err != nil {
				return false, false, fmt.Errorf("nano: decode receivable: %w", err)
			}
		}
		fresh := 0
		hashes := make(map[string]struct{}, len(page))
		for hash, entry := range page {
			if entry.Amount == want {
				return true, true, nil
			}
			hashes[hash] = struct{}{}
			if _, ok := prev[hash]; !ok {
				fresh++
			}
		}
		if len(page) <= nanoReceivablePage {
			return false, true, nil
		}
		if fresh == 0 {
			break // the same page again: the node ignores offset
		}
		prev = hashes
	}
	return false, false, nil
}

// confirmed reports whether the node shows the block as confirmed.
func (p *Nano) confirmed(ctx context.Context, hash string) (bool, error) {
	var info struct {
		Confirmed string `json:"confirmed"`
	}
	if err := p.rpc(ctx, map[string]string{"action": "block_info", "hash": hash}, &info); err != nil {
		return false, err
	}
	return info.Confirmed == "true", nil
}

func (p *Nano) paid(raw string) Callback {
	cb := Callback{ProviderPaymentID: raw, Status: "paid", Paid: true}
	// Convert the exact raw amount back into the configured fiat currency so
	// the service's fail-closed amount/currency check can compare it with the
	// intent. The raw id itself was already matched exactly by Check.
	rawValue, ok := new(big.Int).SetString(raw, 10)
	perXNO, perOK := new(big.Int).SetString(nanoRawPerXNO, 10)
	if ok && perOK && p.price != nil {
		fiat := new(big.Rat).Mul(new(big.Rat).SetFrac(rawValue, perXNO), p.price)
		cb.Amount = fiat.FloatString(8)
		cb.Currency = p.currency
	}
	return cb
}

// rpc posts one node RPC action and decodes the reply; a node "error" field
// is returned as an error.
func (p *Nano) rpc(ctx context.Context, payload map[string]string, out any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.nodeURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("nano: %s: %w", payload["action"], err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("nano: %s: %w", payload["action"], err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("nano: %s: HTTP %d", payload["action"], resp.StatusCode)
	}
	var nodeErr struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &nodeErr) == nil && nodeErr.Error != "" {
		return fmt.Errorf("nano: %s: %s", payload["action"], nodeErr.Error)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("nano: %s: decode: %w", payload["action"], err)
	}
	return nil
}

// nanoRawLimit is 2^128, the first amount a Nano block cannot carry.
var nanoRawLimit = new(big.Int).Lsh(big.NewInt(1), 128)

// nanoRaw accepts a canonical positive raw amount: digits only, no leading
// zero, and below 2^128. Create and Check share it, so every id Create stores
// is one Check accepts.
func nanoRaw(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > nanoMaxRawLen || s[0] == '0' {
		return "", false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return "", false
		}
	}
	n, ok := new(big.Int).SetString(s, 10)
	if !ok || n.Cmp(nanoRawLimit) >= 0 {
		return "", false
	}
	return s, true
}

const nanoAlphabet = "13456789abcdefghijkmnopqrstuwxyz"

// nanoDecodeAccount checks a nano_ (or legacy xrb_) account: 60 base32
// characters holding a 256-bit public key and its byte-reversed BLAKE2b-40
// checksum.
func nanoDecodeAccount(addr string) ([32]byte, error) {
	var pub [32]byte
	var body string
	switch {
	case strings.HasPrefix(addr, "nano_"):
		body = addr[5:]
	case strings.HasPrefix(addr, "xrb_"):
		body = addr[4:]
	default:
		return pub, errNanoAddress
	}
	if len(body) != 60 {
		return pub, errNanoAddress
	}
	key, ok := nanoDecodeBits(body[:52])
	if !ok || key.BitLen() > 256 {
		return pub, errNanoAddress
	}
	key.FillBytes(pub[:])
	sum, ok := nanoDecodeBits(body[52:])
	if !ok {
		return pub, errNanoAddress
	}
	var got [5]byte
	sum.FillBytes(got[:])
	if !bytes.Equal(got[:], nanoChecksum(pub[:])) {
		return pub, errNanoAddress
	}
	return pub, nil
}

// nanoEncodeAccount renders a public key as its nano_ account.
func nanoEncodeAccount(pub [32]byte) string {
	return "nano_" + nanoEncodeBits(pub[:], 52) + nanoEncodeBits(nanoChecksum(pub[:]), 8)
}

func nanoChecksum(pub []byte) []byte {
	h, _ := blake2b.New(5, nil) // a 5-byte unkeyed hash never errors
	h.Write(pub)
	sum := h.Sum(nil)
	for i, j := 0, len(sum)-1; i < j; i, j = i+1, j-1 {
		sum[i], sum[j] = sum[j], sum[i]
	}
	return sum
}

func nanoEncodeBits(data []byte, chars int) string {
	n := new(big.Int).SetBytes(data)
	out := make([]byte, chars)
	mask := big.NewInt(31)
	digit := new(big.Int)
	for i := chars - 1; i >= 0; i-- {
		digit.And(n, mask)
		out[i] = nanoAlphabet[digit.Int64()]
		n.Rsh(n, 5)
	}
	return string(out)
}

func nanoDecodeBits(s string) (*big.Int, bool) {
	n := new(big.Int)
	for i := 0; i < len(s); i++ {
		v := strings.IndexByte(nanoAlphabet, s[i])
		if v < 0 {
			return nil, false
		}
		n.Lsh(n, 5)
		n.Or(n, big.NewInt(int64(v)))
	}
	return n, true
}
