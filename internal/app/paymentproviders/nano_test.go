package paymentproviders

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func mustRat(t *testing.T, s string) *big.Rat {
	t.Helper()
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		t.Fatalf("bad rat %q", s)
	}
	return r
}

func nanoTestAccount(seed byte) string {
	var pub [32]byte
	for i := range pub {
		pub[i] = seed + byte(i)
	}
	return nanoEncodeAccount(pub)
}

// The genesis account (public key E89208DD...A65093BA) is a fixed, published
// address: a checksum vector independent of nanoEncodeAccount.
const nanoGenesis = "nano_3t6k35gi95xu6tergt6p69ck76ogmitsa8mnijtpxm9fkcm736xtoncuohr3"

type fakeNanoNode struct {
	mu         sync.Mutex
	receivable map[string]string // hash -> amount
	history    []map[string]string
	confirmed  map[string]bool
	actions    []string
	fail       string
	// noOffset makes receivable ignore offset, as a node without it would.
	noOffset bool
	// requireNoThreshold fails the test if receivable is sent a threshold.
	requireNoThreshold bool
	// receivableDelay makes each receivable reply wait, as a slow node would.
	receivableDelay time.Duration
}

func (n *fakeNanoNode) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req map[string]string
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("node got non-JSON body %q", body)
		}
		n.mu.Lock()
		defer n.mu.Unlock()
		n.actions = append(n.actions, req["action"])
		if n.fail != "" {
			_ = json.NewEncoder(w).Encode(map[string]string{"error": n.fail})
			return
		}
		switch req["action"] {
		case "receivable":
			if n.requireNoThreshold && req["threshold"] != "" {
				t.Errorf("receivable sent a threshold: %v", req)
			}
			if n.receivableDelay > 0 {
				select {
				case <-time.After(n.receivableDelay):
				case <-r.Context().Done():
					return
				}
			}
			if req["include_only_confirmed"] != "true" || req["source"] != "true" {
				t.Errorf("receivable without confirmed/source: %v", req)
			}
			// Like a released node (V2x): send-hash order; every confirmed
			// receivable consumes offset BEFORE the threshold filter is applied,
			// and only blocks that pass the filter count towards count.
			all := make([]string, 0, len(n.receivable))
			for hash := range n.receivable {
				all = append(all, hash)
			}
			sort.Strings(all)
			offset, _ := strconv.Atoi(req["offset"])
			if n.noOffset || offset < 0 {
				offset = 0
			}
			count, err := strconv.Atoi(req["count"])
			if err != nil || count <= 0 {
				count = len(all)
			}
			var threshold *big.Int
			if v := req["threshold"]; v != "" {
				threshold, _ = new(big.Int).SetString(v, 10)
			}
			hashes := make([]string, 0, count)
			for _, hash := range all {
				if len(hashes) >= count {
					break
				}
				if offset > 0 {
					offset--
					continue
				}
				if threshold != nil {
					amount, _ := new(big.Int).SetString(n.receivable[hash], 10)
					if amount == nil || amount.Cmp(threshold) < 0 {
						continue
					}
				}
				hashes = append(hashes, hash)
			}
			blocks := map[string]any{}
			for _, hash := range hashes {
				blocks[hash] = map[string]string{"amount": n.receivable[hash], "source": nanoTestAccount(9)}
			}
			if len(blocks) == 0 {
				_ = json.NewEncoder(w).Encode(map[string]string{"blocks": ""})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"blocks": blocks})
		case "account_history":
			if req["raw"] != "true" {
				t.Errorf("account_history without raw: %v", req)
			}
			// Like a node: start at head (default: the account's head, here
			// the first entry), return at most count entries, and name the
			// next block to read as previous when the account has more.
			start := 0
			if head := req["head"]; head != "" {
				start = len(n.history)
				for i, entry := range n.history {
					if entry["hash"] == head {
						start = i
						break
					}
				}
			}
			end := len(n.history)
			if count, err := strconv.Atoi(req["count"]); err == nil && count > 0 && start+count < end {
				end = start + count
			}
			reply := map[string]any{"history": n.history[start:end]}
			if end < len(n.history) {
				reply["previous"] = n.history[end]["hash"]
			}
			_ = json.NewEncoder(w).Encode(reply)
		case "block_info":
			c := "false"
			if n.confirmed[req["hash"]] {
				c = "true"
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"confirmed": c})
		default:
			t.Errorf("unexpected action %q", req["action"])
		}
	})
}

func newTestNano(t *testing.T, node *fakeNanoNode, tags ...uint64) *Nano {
	t.Helper()
	srv := httptest.NewServer(node.handler(t))
	t.Cleanup(srv.Close)
	p, err := NewNano(NanoConfig{Account: nanoTestAccount(1), NodeURL: srv.URL, Price: "1.234"})
	if err != nil {
		t.Fatalf("NewNano: %v", err)
	}
	i := 0
	p.tag = func() (uint64, error) {
		tag := tags[i%len(tags)]
		i++
		return tag, nil
	}
	return p
}

func TestNanoAccountChecksum(t *testing.T) {
	if _, err := nanoDecodeAccount(nanoGenesis); err != nil {
		t.Fatalf("genesis account rejected: %v", err)
	}
	pub, _ := nanoDecodeAccount(nanoGenesis)
	if got := nanoEncodeAccount(pub); got != nanoGenesis {
		t.Fatalf("round trip = %s", got)
	}
	legacy := "xrb_" + strings.TrimPrefix(nanoGenesis, "nano_")
	if _, err := nanoDecodeAccount(legacy); err != nil {
		t.Fatalf("xrb_ form rejected: %v", err)
	}
	for _, bad := range []string{
		nanoGenesis[:len(nanoGenesis)-1] + "j", // checksum digit changed
		strings.Replace(nanoGenesis, "3t6k", "3t6m", 1),
		nanoGenesis[:len(nanoGenesis)-1],
		"nano_" + strings.Repeat("0", 60), // '0' is not in the alphabet
		"ban_" + strings.TrimPrefix(nanoGenesis, "nano_"),
		"",
	} {
		if _, err := nanoDecodeAccount(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestNanoConfigRefusesBadSettings(t *testing.T) {
	good := NanoConfig{Account: nanoGenesis, NodeURL: "http://127.0.0.1:7076", Price: "1.5"}
	if _, err := NewNano(good); err != nil {
		t.Fatalf("good config: %v", err)
	}
	cases := map[string]NanoConfig{
		"bad checksum": {Account: nanoGenesis[:len(nanoGenesis)-1] + "j", NodeURL: good.NodeURL, Price: "1.5"},
		"no scheme":    {Account: nanoGenesis, NodeURL: "127.0.0.1:7076", Price: "1.5"},
		"ftp":          {Account: nanoGenesis, NodeURL: "ftp://node", Price: "1.5"},
		"zero price":   {Account: nanoGenesis, NodeURL: good.NodeURL, Price: "0"},
		"neg price":    {Account: nanoGenesis, NodeURL: good.NodeURL, Price: "-2"},
		"text price":   {Account: nanoGenesis, NodeURL: good.NodeURL, Price: "abc"},
	}
	for name, cfg := range cases {
		if _, err := NewNano(cfg); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, ok := nanoFromSettings(Settings{"account": nanoGenesis, "node_url": "http://127.0.0.1:7076"}); ok {
		t.Error("factory built without a price")
	}
	if _, ok := nanoFromSettings(Settings{"account": "nano_x", "node_url": "http://n", "price": "1"}); ok {
		t.Error("factory built with an invalid account")
	}
	p, ok := nanoFromSettings(Settings{"account": nanoGenesis, "node_url": "http://127.0.0.1:7076", "price": "92.5", "currency": "rub"})
	if !ok || p.ID() != "nano" || p.Currency() != "RUB" || p.Kind() != KindCrypto {
		t.Fatalf("factory = %v %v", p, ok)
	}
}

func TestNanoCreateDerivesRawAndTagsIt(t *testing.T) {
	p := newTestNano(t, &fakeNanoNode{}, 7, 8)
	// 12.34 USD at 1.234 USD/XNO is exactly 10 XNO = 10 * 10^30 raw.
	charge, err := p.Create(context.Background(), ChargeRequest{Token: "t1", Amount: "12.34", Currency: "USD"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if want := "10000000000000000000000000000007"; charge.ProviderPaymentID != want {
		t.Fatalf("id = %s, want %s", charge.ProviderPaymentID, want)
	}
	if want := "nano:" + nanoTestAccount(1) + "?amount=10000000000000000000000000000007"; charge.QRPayload != want {
		t.Fatalf("qr = %s", charge.QRPayload)
	}
	if charge.PayURL != "" {
		t.Fatalf("pay url = %q, want QR-only", charge.PayURL)
	}
	// The same price for a second intent gets a different id.
	second, err := p.Create(context.Background(), ChargeRequest{Token: "t2", Amount: "12.34", Currency: "USD"})
	if err != nil || second.ProviderPaymentID == charge.ProviderPaymentID {
		t.Fatalf("second id = %s (%v)", second.ProviderPaymentID, err)
	}
}

func TestNanoCreateRoundsUpToMicroXNO(t *testing.T) {
	p := newTestNano(t, &fakeNanoNode{}, 1)
	p.price = mustRat(t, "3")
	// 1.00 / 3 = 0.333... XNO -> 0.333334 XNO, never less than the price.
	charge, err := p.Create(context.Background(), ChargeRequest{Amount: "1.00"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if want := "333334000000000000000000000001"; charge.ProviderPaymentID != want {
		t.Fatalf("id = %s, want %s", charge.ProviderPaymentID, want)
	}
	for _, bad := range []string{"", "0", "-1", "1,00", "abc"} {
		if _, err := p.Create(context.Background(), ChargeRequest{Amount: bad}); err == nil {
			t.Errorf("amount %q accepted", bad)
		}
	}
}

func TestNanoRandomTagIsNonZeroAndSmall(t *testing.T) {
	for i := 0; i < 1000; i++ {
		tag, err := nanoRandomTag()
		if err != nil {
			t.Fatal(err)
		}
		if tag == 0 || tag >= 1<<63 {
			t.Fatalf("tag %d out of range", tag)
		}
	}
}

func nodeCallback(t *testing.T, dest, amount string, asString bool) []byte {
	t.Helper()
	block := map[string]string{"type": "state", "subtype": "send", "link_as_account": dest}
	var blockField any = block
	if asString {
		raw, _ := json.Marshal(block)
		blockField = string(raw)
	}
	body, _ := json.Marshal(map[string]any{
		"account": nanoTestAccount(9), "hash": strings.Repeat("A", 64),
		"amount": amount, "is_send": "true", "block": blockField,
	})
	return body
}

func TestNanoCallbackIsATriggerForSendsToTheAccount(t *testing.T) {
	p := newTestNano(t, &fakeNanoNode{}, 1)
	for _, asString := range []bool{true, false} {
		cb, err := p.VerifyCallback(nil, nodeCallback(t, nanoTestAccount(1), "10000000000000000000000000000007", asString))
		if err != nil || !cb.Paid || cb.ProviderPaymentID != "10000000000000000000000000000007" {
			t.Fatalf("string=%v: cb=%+v err=%v", asString, cb, err)
		}
	}
	// A send to another account, or a non-send block, is a no-op.
	cb, err := p.VerifyCallback(nil, nodeCallback(t, nanoTestAccount(2), "5", false))
	if err != nil || cb.Paid || cb.ProviderPaymentID != "" {
		t.Fatalf("other account: cb=%+v err=%v", cb, err)
	}
	receive, _ := json.Marshal(map[string]any{"amount": "5", "is_send": "false",
		"block": map[string]string{"subtype": "receive", "link_as_account": nanoTestAccount(1)}})
	if cb, err := p.VerifyCallback(nil, receive); err != nil || cb.Paid {
		t.Fatalf("receive: cb=%+v err=%v", cb, err)
	}
	for _, bad := range []string{"", "0", "01", "1.5", "-1", strings.Repeat("9", 40)} {
		if _, err := p.VerifyCallback(nil, nodeCallback(t, nanoTestAccount(1), bad, false)); err == nil {
			t.Errorf("amount %q accepted", bad)
		}
	}
	if _, err := p.VerifyCallback(nil, []byte("not json")); err == nil {
		t.Error("non-JSON accepted")
	}
}

func TestNanoCheckReadsConfirmedReceivable(t *testing.T) {
	node := &fakeNanoNode{receivable: map[string]string{"H1": "10000000000000000000000000000007"}}
	p := newTestNano(t, node, 1)
	cb, err := p.Check(context.Background(), "10000000000000000000000000000007")
	if err != nil || !cb.Paid || cb.Currency != "USD" || cb.Amount == "" {
		t.Fatalf("cb=%+v err=%v", cb, err)
	}
	// One raw less (an underpayment) or more (an overpayment) is not this intent.
	for _, other := range []string{"10000000000000000000000000000006", "10000000000000000000000000000008"} {
		if cb, err := p.Check(context.Background(), other); err != nil || cb.Paid {
			t.Fatalf("%s: cb=%+v err=%v", other, cb, err)
		}
	}
}

// An account the operator does not receive from collects sends; once more
// than one node page of them is at or above the invoiced amount, a payment
// that sorts past the first page must still be found.
func TestNanoCheckReadsEveryReceivablePage(t *testing.T) {
	const want = "5000000000000000000000000000007"
	node := &fakeNanoNode{receivable: map[string]string{}}
	for i := 0; i < 2500; i++ {
		node.receivable[fmt.Sprintf("A%05d", i)] = "9000000000000000000000000000000"
	}
	node.receivable["Z"] = want // sorts after every A hash: third page
	p := newTestNano(t, node, 1)
	cb, err := p.Check(context.Background(), want)
	if err != nil || !cb.Paid {
		t.Fatalf("payment on the third receivable page: cb=%+v err=%v", cb, err)
	}
	node.actions = nil
	if cb, err := p.Check(context.Background(), "5000000000000000000000000000008"); err != nil || cb.Paid {
		t.Fatalf("absent amount: cb=%+v err=%v", cb, err)
	}
	if got := strings.Join(node.actions, ","); got != "receivable,receivable,receivable,account_history" {
		t.Fatalf("node calls = %s", got)
	}
	// A node that ignores offset returns the first page again; the walk stops
	// there instead of looping, and an unread list is an error, not "unpaid".
	node.noOffset = true
	node.actions = nil
	if cb, err := p.Check(context.Background(), want); !errors.Is(err, errNanoReceivableIncomplete) || cb.Paid {
		t.Fatalf("no-offset node: cb=%+v err=%v", cb, err)
	}
	if got := strings.Join(node.actions, ","); got != "receivable,receivable,account_history" {
		t.Fatalf("no-offset node calls = %s", got)
	}
}

// The request never carries a threshold, and a list that is an exact multiple
// of the page size ends without an extra, empty call.
func TestNanoCheckReceivableExactPageMultiple(t *testing.T) {
	node := &fakeNanoNode{receivable: map[string]string{}}
	for i := 0; i < 2*nanoReceivablePage; i++ {
		node.receivable[fmt.Sprintf("A%05d", i)] = "9000000000000000000000000000000"
	}
	node.requireNoThreshold = true
	p := newTestNano(t, node, 1)
	if cb, err := p.Check(context.Background(), "5000000000000000000000000000008"); err != nil || cb.Paid {
		t.Fatalf("absent amount: cb=%+v err=%v", cb, err)
	}
	if got := strings.Join(node.actions, ","); got != "receivable,receivable,account_history" {
		t.Fatalf("node calls = %s", got)
	}
}

// The walk stops at the page cap; a payment not found by then is an error, a
// payment already in history is still found, and nothing reads as paid falsely.
func TestNanoCheckReceivablePageCap(t *testing.T) {
	const want = "5000000000000000000000000000007"
	node := &fakeNanoNode{receivable: map[string]string{}}
	for i := 0; i < 3*nanoReceivablePage; i++ {
		node.receivable[fmt.Sprintf("A%05d", i)] = "9000000000000000000000000000000"
	}
	node.receivable["Z"] = want // fourth page: past the cap
	p := newTestNano(t, node, 1)
	p.pages = 2
	if cb, err := p.Check(context.Background(), want); !errors.Is(err, errNanoReceivableIncomplete) || cb.Paid {
		t.Fatalf("past the page cap: cb=%+v err=%v", cb, err)
	}
	if got := strings.Join(node.actions, ","); got != "receivable,receivable,account_history" {
		t.Fatalf("node calls = %s", got)
	}
	node.history = []map[string]string{{"type": "receive", "amount": "5000000000000000000000000000009", "hash": "R1"}}
	node.confirmed = map[string]bool{"R1": true}
	if cb, err := p.Check(context.Background(), "5000000000000000000000000000009"); err != nil || !cb.Paid {
		t.Fatalf("received payment past the cap: cb=%+v err=%v", cb, err)
	}
}

// The walk has its own deadline; a slow node ends it as incomplete (an error)
// rather than holding the webhook past its timeout or reporting "unpaid".
func TestNanoCheckReceivableDeadline(t *testing.T) {
	node := &fakeNanoNode{receivable: map[string]string{}, receivableDelay: 200 * time.Millisecond}
	for i := 0; i < 3*nanoReceivablePage; i++ {
		node.receivable[fmt.Sprintf("A%05d", i)] = "9000000000000000000000000000000"
	}
	p := newTestNano(t, node, 1)
	p.budget = 300 * time.Millisecond
	start := time.Now()
	if cb, err := p.Check(context.Background(), "5000000000000000000000000000008"); !errors.Is(err, errNanoReceivableIncomplete) || cb.Paid {
		t.Fatalf("slow node: cb=%+v err=%v", cb, err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("walk took %v past its budget", took)
	}
}

// On a released node, offset is consumed by every confirmed receivable before
// the threshold filter runs. With a page of sub-threshold dust ahead of a full
// page of larger sends, a thresholded second page repeats the first one, and a
// walk that stops on "nothing new" never reaches the payment behind them.
func TestNanoCheckReleasedNodeDustDoesNotHidePayment(t *testing.T) {
	const want = "5000000000000000000000000000007"
	node := &fakeNanoNode{receivable: map[string]string{}}
	for i := 0; i < nanoReceivablePage; i++ {
		node.receivable[fmt.Sprintf("A%05d", i)] = "1" // dust, below want
	}
	for i := 0; i < nanoReceivablePage; i++ {
		node.receivable[fmt.Sprintf("B%05d", i)] = "9000000000000000000000000000000"
	}
	node.receivable["C"] = want // after every dust and every larger send
	p := newTestNano(t, node, 1)
	cb, err := p.Check(context.Background(), want)
	if err != nil || !cb.Paid {
		t.Fatalf("payment behind dust and a full page: cb=%+v err=%v", cb, err)
	}
}

func TestNanoCheckReadsConfirmedHistory(t *testing.T) {
	node := &fakeNanoNode{
		history: []map[string]string{
			{"type": "state", "subtype": "send", "amount": "42", "hash": "S1"},
			{"type": "state", "subtype": "receive", "amount": "42", "hash": "R1"},
			{"type": "state", "subtype": "receive", "amount": "77", "hash": "R2"},
		},
		confirmed: map[string]bool{"R1": true},
	}
	p := newTestNano(t, node, 1)
	if cb, err := p.Check(context.Background(), "42"); err != nil || !cb.Paid {
		t.Fatalf("confirmed receive: cb=%+v err=%v", cb, err)
	}
	// R2 is in history but not confirmed.
	if cb, err := p.Check(context.Background(), "77"); err != nil || cb.Paid {
		t.Fatalf("unconfirmed receive: cb=%+v err=%v", cb, err)
	}
	// A send of the amount out of the account is not a payment in.
	node.history = node.history[:1]
	if cb, err := p.Check(context.Background(), "42"); err != nil || cb.Paid {
		t.Fatalf("send only: cb=%+v err=%v", cb, err)
	}
}

// With raw=true the node reports the first block of an account as subtype
// "open" (a legacy open block as type "open"), even though it receives the
// funds like any receive. A payment that opened the operator's account and
// has already been received is no longer receivable, so history is the only
// place it shows.
func TestNanoCheckReadsConfirmedOpenBlock(t *testing.T) {
	node := &fakeNanoNode{
		history: []map[string]string{
			{"type": "state", "subtype": "send", "amount": "5", "hash": "S1"},
			{"type": "state", "subtype": "open", "amount": "42", "hash": "O1"},
		},
		confirmed: map[string]bool{"O1": true},
	}
	p := newTestNano(t, node, 1)
	if cb, err := p.Check(context.Background(), "42"); err != nil || !cb.Paid {
		t.Fatalf("confirmed open block: cb=%+v err=%v", cb, err)
	}
	// A confirmed open block of a different amount is not this intent.
	if cb, err := p.Check(context.Background(), "41"); err != nil || cb.Paid {
		t.Fatalf("confirmed open block of another amount: cb=%+v err=%v", cb, err)
	}
	node.history = []map[string]string{{"type": "open", "amount": "43", "hash": "O2"}}
	node.confirmed = map[string]bool{"O2": true}
	if cb, err := p.Check(context.Background(), "43"); err != nil || !cb.Paid {
		t.Fatalf("confirmed legacy open block: cb=%+v err=%v", cb, err)
	}
	// An open block that is not confirmed is not a payment yet.
	node.confirmed = map[string]bool{}
	if cb, err := p.Check(context.Background(), "43"); err != nil || cb.Paid {
		t.Fatalf("unconfirmed open block: cb=%+v err=%v", cb, err)
	}
}

// A wallet that receives as soon as a send is confirmed (the node wallet does,
// with work cached for the next block) takes the send out of the receivable
// list before its own receive block is confirmed. The send is what pays: once
// it is confirmed the funds can only go to this account. So a received but not
// yet confirmed exact-amount receive pays the intent when the send it receives
// (its link, or source on a legacy block) is confirmed, and not otherwise.
func TestNanoCheckReceiveAwaitingConfirmationOfConfirmedSend(t *testing.T) {
	send := strings.Repeat("5", 64)
	legacySend := strings.Repeat("6", 64)
	node := &fakeNanoNode{
		history: []map[string]string{
			{"type": "state", "subtype": "receive", "amount": "42", "hash": "R1", "link": send},
			{"type": "receive", "amount": "43", "hash": "R2", "source": legacySend},
		},
		confirmed: map[string]bool{send: true, legacySend: true},
	}
	p := newTestNano(t, node, 1)
	if cb, err := p.Check(context.Background(), "42"); err != nil || !cb.Paid {
		t.Fatalf("receive of a confirmed send, receive not yet confirmed: cb=%+v err=%v", cb, err)
	}
	if cb, err := p.Check(context.Background(), "43"); err != nil || !cb.Paid {
		t.Fatalf("legacy receive of a confirmed send, receive not yet confirmed: cb=%+v err=%v", cb, err)
	}
	// Neither the receive nor the send it receives is confirmed: not paid.
	node.confirmed = map[string]bool{}
	if cb, err := p.Check(context.Background(), "42"); err != nil || cb.Paid {
		t.Fatalf("unconfirmed receive of an unconfirmed send: cb=%+v err=%v", cb, err)
	}
}

// A raw=true history entry carries the whole block (signature, work,
// representative, link, ...), so a large HISTORY read in one account_history
// call can exceed the 4 MiB the provider reads from the node. Check must still
// find a payment that is within HISTORY entries.
func TestNanoCheckReadsLargeHistory(t *testing.T) {
	const entries = 8000
	filler := func(i int) map[string]string {
		hash := fmt.Sprintf("%064X", i)
		return map[string]string{
			"type": "state", "subtype": "receive", "account": nanoTestAccount(9),
			"amount": "1000000000000000000000000", "balance": "123456789012345678901234567890123",
			"representative": nanoTestAccount(8), "link": strings.Repeat("A", 64),
			"previous": fmt.Sprintf("%064X", i+1), "signature": strings.Repeat("B", 128),
			"work": strings.Repeat("C", 16), "local_timestamp": "1765700000",
			"height": strconv.Itoa(entries - i), "confirmed": "true", "hash": hash,
		}
	}
	history := make([]map[string]string, entries)
	for i := range history {
		history[i] = filler(i)
	}
	history[entries-10]["amount"] = "5000000000000000000000000000009"
	paid := history[entries-10]["hash"]
	node := &fakeNanoNode{history: history, confirmed: map[string]bool{paid: true}}
	p := newTestNano(t, node, 1)
	p.history = entries
	cb, err := p.Check(context.Background(), "5000000000000000000000000000009")
	if err != nil || !cb.Paid {
		t.Fatalf("payment %d entries back with HISTORY=%d: cb=%+v err=%v", entries-10, entries, cb, err)
	}
	// HISTORY still bounds the read: a payment past it is not found.
	p.history = entries - 20
	cb, err = p.Check(context.Background(), "5000000000000000000000000000009")
	if err != nil || cb.Paid {
		t.Fatalf("payment beyond HISTORY: cb=%+v err=%v", cb, err)
	}
}

func TestNanoCheckSurfacesNodeErrorsAndBadIDs(t *testing.T) {
	node := &fakeNanoNode{fail: "Account not found"}
	p := newTestNano(t, node, 1)
	if _, err := p.Check(context.Background(), "42"); err == nil || !strings.Contains(err.Error(), "Account not found") {
		t.Fatalf("err = %v", err)
	}
	if _, err := p.Check(context.Background(), "0x2a"); err == nil {
		t.Fatal("non-decimal id accepted")
	}
	if len(node.actions) != 1 {
		t.Fatalf("node calls = %v, want one (no call for a bad id)", node.actions)
	}
}

func TestNanoNodeRedirectIsNotFollowed(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("redirect target was called")
	}))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	p, err := NewNano(NanoConfig{Account: nanoGenesis, NodeURL: redirect.URL, Price: "1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Check(context.Background(), "42"); err == nil {
		t.Fatal("redirected node answer accepted")
	}
}

// One block resolves to one intent: the raw amount a block carries is the
// provider payment id of exactly one intent, so presenting a block that paid
// intent A while checking intent B finds nothing for B.
func TestNanoOneBlockPaysOneIntent(t *testing.T) {
	node := &fakeNanoNode{}
	p := newTestNano(t, node, 11, 12)
	a, _ := p.Create(context.Background(), ChargeRequest{Amount: "12.34"})
	b, _ := p.Create(context.Background(), ChargeRequest{Amount: "12.34"})
	node.receivable = map[string]string{"HA": a.ProviderPaymentID}
	if cb, _ := p.Check(context.Background(), a.ProviderPaymentID); !cb.Paid {
		t.Fatal("intent A not paid by its block")
	}
	if cb, _ := p.Check(context.Background(), b.ProviderPaymentID); cb.Paid {
		t.Fatal("intent B paid by intent A's block")
	}
	cbA, _ := p.VerifyCallback(nil, nodeCallback(t, nanoTestAccount(1), a.ProviderPaymentID, false))
	if cbA.ProviderPaymentID != a.ProviderPaymentID {
		t.Fatalf("A's callback resolved to %s", cbA.ProviderPaymentID)
	}
}
