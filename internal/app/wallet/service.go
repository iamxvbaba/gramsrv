package wallet

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/url"
	"strconv"
	"sync"
	"time"

	"telesrv/internal/domain"
	"telesrv/internal/ton"
)

type Store interface {
	PutWalletChallenge(context.Context, domain.WalletChallenge) error
	WalletChallenge(context.Context, int64, [8]byte) (domain.WalletChallenge, bool, error)
	// ConsumeWalletChallenge atomically marks one ownership challenge used by
	// VerifyOwnership so the same proof cannot be replayed.
	ConsumeWalletChallenge(context.Context, domain.WalletChallenge, time.Time) error
	// CommitWalletLink atomically consumes the exact challenge, compares the
	// existing wallet, and commits a link. Only an identical request may replay.
	CommitWalletLink(context.Context, domain.WalletChallenge, domain.WalletLink, [32]byte, bool, time.Time, func(domain.WalletLink) error) error
	// CommitWalletCreated atomically binds a telesrv-generated wallet and its
	// sealed private key. When the challenge was already consumed it returns
	// the stored link with reused=true so a retry cannot mint a second wallet.
	CommitWalletCreated(context.Context, domain.WalletChallenge, domain.WalletLink, *StoredWalletKey, bool, time.Time, func(domain.WalletLink) error) (domain.WalletLink, bool, error)
	WalletLinks(context.Context, []int64) ([]domain.WalletLink, error)
	// WalletUserByAddress is the reverse of WalletLinks: it maps a verified TON
	// address back to the account bound to it, so the server can address an
	// on-chain counterparty (for example a collectible gift's seller).
	WalletUserByAddress(context.Context, string) (int64, bool, error)
	// WalletKey returns the sealed custody key of a server-generated wallet. It
	// is absent for imported wallets, which never have key material here, so
	// only server-custodied wallets can sign an on-chain transfer.
	WalletKey(context.Context, int64) (*StoredWalletKey, bool, error)
	// WalletBackup returns the client's stored encrypted phrase backup.
	WalletBackup(context.Context, int64) (domain.WalletBackup, bool, error)
	// CommitWalletBackup stores the client's encrypted phrase backup.
	CommitWalletBackup(context.Context, int64, domain.WalletBackup) error
	// ClearWalletBackup removes a stored phrase backup.
	ClearWalletBackup(context.Context, int64) error
}

type Provider interface {
	Perform(context.Context, string, *string, *string) (string, error)
}

// BalanceSource resolves one account's TON balance in nanoton. telesrv's own
// TON ledger implements it today (the same one that backs star-gift proceeds);
// a real chain client replaces it later without touching proof, storage or RPC
// code.
type BalanceSource interface {
	AccountBalance(ctx context.Context, userID int64) (int64, error)
}

// TransactionSource supplies the account's ledger history. It is injected the
// same way BalanceSource is, because the ledger lives in telesrv's own database
// rather than in the wallet state directory: the file store holds keys and
// bindings, not money movement.
type TransactionSource interface {
	AccountTransactions(ctx context.Context, userID int64, query domain.StarsTransactionQuery) (domain.TonTransactionPage, error)
}

// TONLedgerTransactionSource reads history straight out of telesrv's internal
// nanoton ledger.
func TONLedgerTransactionSource(transactions func(context.Context, int64, domain.StarsTransactionQuery) (domain.TonTransactionPage, error)) TransactionSource {
	return transactionSourceFunc(transactions)
}

type transactionSourceFunc func(context.Context, int64, domain.StarsTransactionQuery) (domain.TonTransactionPage, error)

func (f transactionSourceFunc) AccountTransactions(ctx context.Context, userID int64, query domain.StarsTransactionQuery) (domain.TonTransactionPage, error) {
	if f == nil {
		return domain.TonTransactionPage{}, ErrProviderUnavailable
	}
	return f(ctx, userID, query)
}

// WithTransactionSource makes the ledger's history readable through the wallet.
func WithTransactionSource(source TransactionSource) ServiceOption {
	return func(s *Service) {
		s.transactions = source
	}
}

// balanceSourceFunc adapts a plain balance lookup to BalanceSource.
type balanceSourceFunc func(context.Context, int64) (int64, error)

func (f balanceSourceFunc) AccountBalance(ctx context.Context, userID int64) (int64, error) {
	if f == nil {
		return 0, ErrProviderUnavailable
	}
	return f(ctx, userID)
}

// TONLedgerBalanceSource binds wallet balances to telesrv's internal TON
// ledger (nanoton, the same one that credits star-gift proceeds). Passing a nil
// lookup yields a source that always reports the ledger as unavailable.
func TONLedgerBalanceSource(balance func(context.Context, int64) (int64, error)) BalanceSource {
	return balanceSourceFunc(balance)
}

// ServiceOption configures optional capabilities.
type ServiceOption func(*Service)

func WithLinkCommit(commit func(context.Context, int64, func(func(domain.WalletLink) error) (domain.WalletLink, error)) (domain.WalletLink, error)) ServiceOption {
	return func(s *Service) {
		s.linkCommit = commit
	}
}

// WithBalanceSource makes wallet balances resolve from telesrv's internal TON
// ledger instead of a provider. Without it a wallet has no balance source at
// all, and every binding attempt fails closed rather than storing a fake zero.
func WithBalanceSource(source BalanceSource) ServiceOption {
	return func(s *Service) {
		s.balances = source
	}
}

// WithKeyCipher enables server-held wallets: telesrv generates the key pair,
// seals the private key under the master key and keeps the ciphertext in its
// own state directory. Without it inputWalletNew is refused, because telesrv
// must never hold a key it cannot seal.
func WithKeyCipher(keys *KeyCipher) ServiceOption {
	return func(s *Service) {
		s.keys = keys
	}
}

// WithChain attaches the real TON network. It is independent of the internal
// ledger: an operator can run the chain read-only (balance) or with transfers.
func WithChain(chain *ChainService) ServiceOption {
	return func(s *Service) {
		s.chain = chain
	}
}

// WithBackupDC sets the DC id reported as holding the encrypted phrase backup.
func WithBackupDC(dc int) ServiceOption {
	return func(s *Service) {
		s.backupDC = dc
	}
}

// EnableBackup stores the client's encrypted secret-phrase backup for a bound
// wallet. The parts are opaque; telesrv never sees the phrase or its derivation.
func (s *Service) EnableBackup(ctx context.Context, userID int64, parts [][]byte, newPublicKey []byte) (domain.WalletLink, int64, error) {
	if s == nil || s.store == nil || userID <= 0 || len(parts) == 0 || len(parts) > 8 {
		return domain.WalletLink{}, 0, domain.ErrWalletProofInvalid
	}
	total := 0
	for _, part := range parts {
		if len(part) == 0 || len(part) > 4096 {
			return domain.WalletLink{}, 0, domain.ErrWalletProofInvalid
		}
		total += len(part)
	}
	if total > 16384 {
		return domain.WalletLink{}, 0, domain.ErrWalletProofInvalid
	}
	links, err := s.store.WalletLinks(ctx, []int64{userID})
	if err != nil {
		return domain.WalletLink{}, 0, err
	}
	if len(links) == 0 {
		return domain.WalletLink{}, 0, domain.ErrWalletProofInvalid
	}
	token := make([]byte, 24)
	if _, err := rand.Read(token); err != nil {
		return domain.WalletLink{}, 0, err
	}
	backup := domain.WalletBackup{
		Enabled: true, Token: base64.RawURLEncoding.EncodeToString(token),
		PublicKey: bytes.Clone(newPublicKey), Parts: parts, CreatedAt: s.now().UTC(),
	}
	if err := s.store.CommitWalletBackup(ctx, userID, backup); err != nil {
		return domain.WalletLink{}, 0, err
	}
	balance, err := s.accountBalance(ctx, userID, links[0].Address)
	if err != nil {
		return links[0], 0, err
	}
	return links[0], balance, nil
}

// DisableBackup removes the stored phrase backup.
func (s *Service) DisableBackup(ctx context.Context, userID int64) (domain.WalletLink, int64, error) {
	if s == nil || s.store == nil || userID <= 0 {
		return domain.WalletLink{}, 0, domain.ErrWalletProofInvalid
	}
	if err := s.store.ClearWalletBackup(ctx, userID); err != nil {
		return domain.WalletLink{}, 0, err
	}
	links, err := s.store.WalletLinks(ctx, []int64{userID})
	if err != nil || len(links) == 0 {
		return domain.WalletLink{}, 0, domain.ErrWalletProofInvalid
	}
	balance, err := s.accountBalance(ctx, userID, links[0].Address)
	if err != nil {
		return links[0], 0, err
	}
	return links[0], balance, nil
}

// Backup returns the stored phrase backup.
func (s *Service) Backup(ctx context.Context, userID int64) (domain.WalletBackup, bool, error) {
	if s == nil || s.store == nil || userID <= 0 {
		return domain.WalletBackup{}, false, domain.ErrWalletProofInvalid
	}
	return s.store.WalletBackup(ctx, userID)
}

// VerifyOwnership re-verifies an ownership proof against the challenge this
// authorization most recently requested and consumes that challenge so the same
// signed proof cannot be replayed. It gates wallet management actions (backup
// enable/disable) on possession of the wallet key, the same proof
// wallet.replaceWallet uses to import a wallet. Each management action needs a
// fresh challenge from GetProofChallenge.
func (s *Service) VerifyOwnership(ctx context.Context, userID int64, key [8]byte, timestamp int, signature []byte) error {
	if s == nil || s.store == nil || userID <= 0 || key == ([8]byte{}) || timestamp <= 0 {
		return domain.ErrWalletProofInvalid
	}
	c, found, err := s.store.WalletChallenge(ctx, userID, key)
	if err != nil {
		return err
	}
	now := s.now().UTC()
	if !found || !now.Before(c.ExpiresAt) || int64(timestamp) < c.IssuedAt.Unix()-30 || int64(timestamp) > now.Unix()+30 {
		return domain.ErrWalletProofInvalid
	}
	links, err := s.store.WalletLinks(ctx, []int64{userID})
	if err != nil || len(links) == 0 {
		return domain.ErrWalletProofInvalid
	}
	publicKey := links[0].PublicKey
	addr, err := InitialAddress(publicKey, false)
	if err != nil {
		return domain.ErrWalletProofInvalid
	}
	if err := VerifyProof(0, addr.Data(), publicKey, c.Domain, uint64(timestamp), c.Payload, signature); err != nil {
		return domain.ErrWalletProofInvalid
	}
	if err := s.store.ConsumeWalletChallenge(ctx, c, now); err != nil {
		return err
	}
	return nil
}

// BackupDC is the DC id reported as holding the backup.
func (s *Service) BackupDC() int {
	if s == nil {
		return 0
	}
	if s.backupDC <= 0 {
		return DefaultBackupDC
	}
	return s.backupDC
}

// DefaultBackupDC is used when the deployment does not set one.
const DefaultBackupDC = 2

// WithNFTChain attaches the NFT inventory source (wallet.getNfts).
func WithNFTChain(chain ton.NFTChain) ServiceOption {
	return func(s *Service) {
		s.nfts = chain
	}
}

// NFTs lists the account's on-chain NFT items. It fails closed without an NFT
// chain, so an unconfigured deployment keeps reporting an empty inventory.
func (s *Service) NFTs(ctx context.Context, userID int64, limit int, cursor string) ([]ton.NFTItem, string, error) {
	if s == nil || s.nfts == nil {
		return nil, "", ErrChainDisabled
	}
	links, err := s.store.WalletLinks(ctx, []int64{userID})
	if err != nil {
		return nil, "", err
	}
	if len(links) == 0 {
		return []ton.NFTItem{}, "", nil
	}
	return s.nfts.NFTsByOwner(ctx, links[0].Address, limit, cursor)
}

// Chain returns the wired real-chain service, or nil when TON is disabled.
func (s *Service) Chain() *ChainService {
	if s == nil {
		return nil
	}
	return s.chain
}

// OnChainEnabled reports whether transfers can be signed on the real network.
func (s *Service) OnChainEnabled() bool {
	return s != nil && s.chain != nil
}

// TransferOnChain signs and submits one custodial transfer. It fails closed
// when no chain is configured.
func (s *Service) TransferOnChain(ctx context.Context, req ChainTransferRequest) (ChainTransferResult, error) {
	if s == nil || s.chain == nil {
		return ChainTransferResult{}, ErrChainDisabled
	}
	return s.chain.Transfer(ctx, req)
}

type Service struct {
	store         Store
	linkCommit    func(context.Context, int64, func(func(domain.WalletLink) error) (domain.WalletLink, error)) (domain.WalletLink, error)
	provider      Provider
	balances      BalanceSource
	transactions  TransactionSource
	transfers     TransferStore
	keys          *KeyCipher
	chain         *ChainService
	nfts          ton.NFTChain
	staking       ton.StakingBackend
	stakingLedger StakingLedger
	backupDC      int
	domain        string
	now           func() time.Time

	streamMu     sync.Mutex
	streamTokens map[string]streamToken
}

// NewService wires the wallet identity store. provider may be nil: telesrv does
// not contact any TON node by default, and every provider-backed method then
// answers ErrProviderUnavailable instead of pretending a chain exists.
func NewService(store Store, provider Provider, proofDomain string, opts ...ServiceOption) *Service {
	if store == nil || proofDomain == "" {
		panic("wallet: missing service dependency")
	}
	s := &Service{store: store, provider: provider, domain: proofDomain, now: time.Now}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// accountBalance resolves the account balance from the local TON ledger when
// one is wired, otherwise from the configured provider. It never invents a
// zero: an absent source is an error so a failed lookup cannot persist a
// misleading balance alongside a verified ownership proof.
func (s *Service) accountBalance(ctx context.Context, userID int64, address string) (int64, error) {
	if s.balances != nil {
		return s.balances.AccountBalance(ctx, userID)
	}
	return s.Balance(ctx, address)
}

func (s *Service) GetProofChallenge(ctx context.Context, userID int64, key [8]byte) (domain.WalletChallenge, error) {
	if userID <= 0 || key == ([8]byte{}) {
		return domain.WalletChallenge{}, domain.ErrWalletProofInvalid
	}
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return domain.WalletChallenge{}, err
	}
	now := s.now().UTC().Truncate(time.Second)
	c := domain.WalletChallenge{UserID: userID, AuthKeyID: key, Payload: base64.RawURLEncoding.EncodeToString(random), Domain: s.domain, IssuedAt: now, ExpiresAt: now.Add(5 * time.Minute)}
	if err := s.store.PutWalletChallenge(ctx, c); err != nil {
		return domain.WalletChallenge{}, err
	}
	return c, nil
}

func (s *Service) Links(ctx context.Context, ids []int64) ([]domain.WalletLink, error) {
	if len(ids) > 100 {
		return nil, ErrProviderRequest
	}
	return s.store.WalletLinks(ctx, ids)
}

// UserByAddress maps a verified TON address back to its account, so the server
// can address an on-chain counterparty (a collectible gift's seller).
func (s *Service) UserByAddress(ctx context.Context, address string) (int64, bool, error) {
	return s.store.WalletUserByAddress(ctx, address)
}

// State reports the account's current wallet plus its balance from whichever
// source is configured. An unbound account is reported as not-ok rather than as
// an empty address, so the client renders "no wallet" instead of a broken one.
func (s *Service) State(ctx context.Context, userID int64) (domain.WalletLink, int64, bool, error) {
	if userID <= 0 {
		return domain.WalletLink{}, 0, false, domain.ErrWalletProofInvalid
	}
	links, err := s.store.WalletLinks(ctx, []int64{userID})
	if err != nil {
		return domain.WalletLink{}, 0, false, err
	}
	if len(links) == 0 {
		return domain.WalletLink{}, 0, false, nil
	}
	balance, err := s.accountBalance(ctx, userID, links[0].Address)
	if err != nil {
		return domain.WalletLink{}, 0, false, err
	}
	return links[0], balance, true, nil
}

// Create mints a TON wallet for an account and keeps its private key sealed
// under the server master key. The client never receives key material: only
// the derived mainnet address and public key leave the process.
//
// Creation consumes the account's current ownership challenge, which is what
// makes a client retry return the same wallet instead of minting a second one.
// Replacing an existing wallet still requires the caller to have passed the
// account password check (allowReplacement).
func (s *Service) Create(ctx context.Context, userID int64, key [8]byte, allowReplacement bool) (domain.WalletLink, int64, error) {
	if s == nil || s.keys == nil {
		return domain.WalletLink{}, 0, ErrWalletCreationDisabled
	}
	if userID <= 0 || key == ([8]byte{}) {
		return domain.WalletLink{}, 0, domain.ErrWalletProofInvalid
	}
	c, found, err := s.store.WalletChallenge(ctx, userID, key)
	if err != nil {
		return domain.WalletLink{}, 0, err
	}
	now := s.now().UTC()
	if !found || !now.Before(c.ExpiresAt) {
		return domain.WalletLink{}, 0, domain.ErrWalletProofInvalid
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return domain.WalletLink{}, 0, err
	}
	addr, err := InitialAddress(public, false)
	if err != nil {
		return domain.WalletLink{}, 0, err
	}
	link := domain.WalletLink{UserID: userID, Address: addr.String(), PublicKey: bytes.Clone(public)}
	// The local ledger is the balance source; without one the creation must
	// fail rather than persist a wallet whose reported balance is fictional.
	balance, err := s.accountBalance(ctx, userID, link.Address)
	if err != nil {
		return domain.WalletLink{}, 0, err
	}
	ciphertext, nonce, err := s.keys.Seal(private)
	// Drop the plaintext key as early as possible; it is never stored or logged.
	clear(private)
	if err != nil {
		return domain.WalletLink{}, 0, err
	}
	stored := &StoredWalletKey{
		Ciphertext: base64.RawStdEncoding.EncodeToString(ciphertext),
		Nonce:      base64.RawStdEncoding.EncodeToString(nonce),
		CreatedAt:  now,
		Origin:     "telesrv",
	}
	// A retry returns the wallet that won the first commit; the candidate key
	// generated above is discarded unwritten.
	committed, err := s.commitLink(ctx, userID, func(prepare func(domain.WalletLink) error) (domain.WalletLink, error) {
		committed, _, err := s.store.CommitWalletCreated(ctx, c, link, stored, allowReplacement, now, prepare)
		return committed, err
	})
	if err != nil {
		return domain.WalletLink{}, 0, err
	}
	return committed, balance, nil
}

func (s *Service) ReplaceImported(ctx context.Context, userID int64, key [8]byte, publicKey []byte, timestamp int, signature []byte, allowReplacement bool) (domain.WalletLink, int64, error) {
	if userID <= 0 || len(publicKey) != 32 || len(signature) != 64 || timestamp <= 0 {
		return domain.WalletLink{}, 0, domain.ErrWalletProofInvalid
	}
	c, found, err := s.store.WalletChallenge(ctx, userID, key)
	if err != nil {
		return domain.WalletLink{}, 0, err
	}
	now := s.now().UTC()
	if !found || !now.Before(c.ExpiresAt) || int64(timestamp) < c.IssuedAt.Unix()-30 || int64(timestamp) > now.Unix()+30 {
		return domain.WalletLink{}, 0, domain.ErrWalletProofInvalid
	}
	addr, err := InitialAddress(publicKey, false)
	if err != nil {
		return domain.WalletLink{}, 0, domain.ErrWalletProofInvalid
	}
	if err = VerifyProof(0, addr.Data(), publicKey, c.Domain, uint64(timestamp), c.Payload, signature); err != nil {
		return domain.WalletLink{}, 0, domain.ErrWalletProofInvalid
	}
	// A failed balance lookup must not manufacture a zero balance or mutate
	// the persisted association. The client retains its local secret on error.
	balance, err := s.accountBalance(ctx, userID, addr.String())
	if err != nil {
		return domain.WalletLink{}, 0, err
	}
	link := domain.WalletLink{UserID: userID, Address: addr.String(), PublicKey: bytes.Clone(publicKey)}
	request := append(bytes.Clone(publicKey), binary.LittleEndian.AppendUint32(nil, uint32(timestamp))...)
	request = append(request, signature...)
	committed, err := s.commitLink(ctx, userID, func(prepare func(domain.WalletLink) error) (domain.WalletLink, error) {
		err := s.store.CommitWalletLink(ctx, c, link, sha256.Sum256(request), allowReplacement, now, prepare)
		return link, err
	})
	if err != nil {
		return domain.WalletLink{}, 0, err
	}
	return committed, balance, nil
}
func (s *Service) commitLink(ctx context.Context, userID int64, commit func(func(domain.WalletLink) error) (domain.WalletLink, error)) (domain.WalletLink, error) {
	if s.linkCommit != nil {
		return s.linkCommit(ctx, userID, commit)
	}
	return commit(nil)
}

func (s *Service) Balance(ctx context.Context, address string) (int64, error) {
	if s == nil || s.provider == nil {
		return 0, ErrProviderUnavailable
	}
	query := url.Values{"address": {address}}.Encode()
	raw, err := s.provider.Perform(ctx, "/api/v2/getAddressBalance", &query, nil)
	if err != nil {
		return 0, err
	}
	var response struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal([]byte(raw), &response) != nil || !response.OK {
		return 0, ErrProviderResponse
	}
	var value string
	if json.Unmarshal(response.Result, &value) != nil {
		value = string(response.Result)
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n < 0 {
		return 0, ErrProviderResponse
	}
	return n, nil
}

func (s *Service) Perform(ctx context.Context, endpoint string, query, payload *string) (string, error) {
	if s == nil || s.provider == nil {
		return "", ErrProviderUnavailable
	}
	return s.provider.Perform(ctx, endpoint, query, payload)
}

// Transactions returns history from the configured ledger and fails closed without it.
func (s *Service) Transactions(ctx context.Context, userID int64, query domain.StarsTransactionQuery) (domain.TonTransactionPage, error) {
	if s == nil || userID <= 0 {
		return domain.TonTransactionPage{}, domain.ErrWalletProofInvalid
	}
	if s.transactions == nil {
		return domain.TonTransactionPage{}, ErrProviderUnavailable
	}
	page, err := s.transactions.AccountTransactions(ctx, userID, query)
	if err != nil {
		return domain.TonTransactionPage{}, err
	}
	if page.Transactions == nil {
		page.Transactions = []domain.TonTransaction{}
	}
	return page, nil
}
