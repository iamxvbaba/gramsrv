package wallet

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/flock"
	"telesrv/internal/domain"
	"telesrv/internal/ton"
)

var ErrWalletStore = errors.New("wallet state storage unavailable")

// FileStore is single-writer, durable wallet storage independent of PostgreSQL.
// A process lock prevents two server instances from racing over the same files.
// Per-user state changes use fsync + atomic rename, including challenge use and
// wallet replacement in the same record. Keys telesrv generated itself are
// stored only sealed under the wallet master key; imported wallets never have
// private key material here.
type FileStore struct {
	mu     sync.Mutex
	dir    string
	lock   *flock.Flock
	closed bool
}

type storedChallenge struct {
	Challenge   domain.WalletChallenge `json:"challenge"`
	Consumed    bool                   `json:"consumed"`
	Operation   string                 `json:"operation,omitempty"`
	RequestHash []byte                 `json:"request_hash,omitempty"`
}

type walletRecord struct {
	CardAddress string                     `json:"card_address,omitempty"`
	CardLayout  json.RawMessage            `json:"card_layout,omitempty"`
	Version     int                        `json:"version"`
	Link        *domain.WalletLink         `json:"link,omitempty"`
	Key         *StoredWalletKey           `json:"key,omitempty"`
	Backup      *domain.WalletBackup       `json:"backup,omitempty"`
	Challenges  map[string]storedChallenge `json:"challenges"`
}

// StoredWalletKey is telesrv's custody of a wallet it generated itself. Only
// the sealed private key and its nonce are persisted; the plaintext key exists
// in memory for the lifetime of the request and is never logged.
type StoredWalletKey struct {
	Ciphertext string    `json:"ciphertext"`
	Nonce      string    `json:"nonce"`
	CreatedAt  time.Time `json:"created_at"`
	Origin     string    `json:"origin"`
}

func NewFileStore(dir string) (*FileStore, error) {
	if dir == "" {
		return nil, ErrWalletStore
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("wallet state directory must have mode 0700")
	}
	lock := flock.New(filepath.Join(dir, ".lock"), flock.SetPermissions(0600))
	ok, err := lock.TryLock()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("wallet state is locked by another server")
	}
	return &FileStore{dir: dir, lock: lock}, nil
}

func (s *FileStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	return s.lock.Close()
}

func (s *FileStore) read(userID int64) (walletRecord, error) {
	empty := walletRecord{Version: 1, Challenges: map[string]storedChallenge{}}
	if s.closed || userID <= 0 {
		return empty, ErrWalletStore
	}
	f, err := os.Open(filepath.Join(s.dir, strconv.FormatInt(userID, 10)+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return empty, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil || len(data) > 65536 {
		return empty, ErrWalletStore
	}
	var record walletRecord
	if json.Unmarshal(data, &record) != nil || record.Version != 1 || len(record.Challenges) > 32 {
		return empty, ErrWalletStore
	}
	if record.Link != nil && (record.Link.UserID != userID || len(record.Link.PublicKey) != 32 || record.Link.Address == "") {
		return empty, ErrWalletStore
	}
	if record.Backup != nil {
		if !record.Backup.Enabled || record.Backup.Token == "" || len(record.Backup.Token) > 128 ||
			len(record.Backup.Parts) == 0 || len(record.Backup.Parts) > 8 || len(record.Backup.PublicKey) > 64 {
			return empty, ErrWalletStore
		}
		total := 0
		for _, part := range record.Backup.Parts {
			if len(part) == 0 || len(part) > 4096 {
				return empty, ErrWalletStore
			}
			total += len(part)
		}
		if total > 16384 {
			return empty, ErrWalletStore
		}
	}
	for key, c := range record.Challenges {
		if c.Challenge.UserID != userID || key != hex.EncodeToString(c.Challenge.AuthKeyID[:]) {
			return empty, ErrWalletStore
		}
	}
	if record.Challenges == nil {
		record.Challenges = map[string]storedChallenge{}
	}
	return record, nil
}

func (s *FileStore) write(userID int64, record walletRecord) error {
	return s.writePrepared(userID, record, nil)
}
func (s *FileStore) writePrepared(userID int64, record walletRecord, prepare func(domain.WalletLink) error) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if len(data) > 65536 {
		return ErrWalletStore
	}
	f, err := os.CreateTemp(s.dir, ".wallet-tmp-")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	dest := filepath.Join(s.dir, strconv.FormatInt(userID, 10)+".json")
	oldData, oldErr := os.ReadFile(dest)
	if oldErr != nil && !os.IsNotExist(oldErr) {
		return oldErr
	}
	if err = os.Rename(name, dest); err != nil {
		return err
	}
	if prepare != nil {
		if err := prepare(*record.Link); err != nil {
			// The database side effect failed after the wallet file swap; restore
			// the previous record atomically so the link and cleared status never
			// diverge.
			var restoreErr error
			if oldErr == nil {
				restoreErr = writeFileAtomic(s.dir, dest, oldData)
			} else if removeErr := os.Remove(dest); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
				restoreErr = removeErr
			}
			if restoreErr != nil {
				return errors.Join(err, restoreErr)
			}
			return err
		}
	}
	dir, err := os.Open(s.dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func writeFileAtomic(dir, dest string, data []byte) error {
	f, err := os.CreateTemp(dir, ".wallet-restore-")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, dest); err != nil {
		return err
	}
	dirHandle, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer dirHandle.Close()
	return dirHandle.Sync()
}

func (s *FileStore) PutWalletChallenge(ctx context.Context, c domain.WalletChallenge) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	record, err := s.read(c.UserID)
	if err != nil {
		return err
	}
	for key, old := range record.Challenges {
		if !c.IssuedAt.Before(old.Challenge.ExpiresAt) {
			delete(record.Challenges, key)
		}
	}
	key := hex.EncodeToString(c.AuthKeyID[:])
	if _, exists := record.Challenges[key]; !exists && len(record.Challenges) >= 32 {
		return ErrWalletStore
	}
	record.Challenges[key] = storedChallenge{Challenge: c}
	return s.write(c.UserID, record)
}

func (s *FileStore) WalletChallenge(ctx context.Context, userID int64, key [8]byte) (domain.WalletChallenge, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return domain.WalletChallenge{}, false, err
	}
	record, err := s.read(userID)
	if err != nil {
		return domain.WalletChallenge{}, false, err
	}
	c, ok := record.Challenges[hex.EncodeToString(key[:])]
	return c.Challenge, ok, nil
}

// ConsumeWalletChallenge marks a challenge consumed by a non-mutating ownership
// proof (VerifyOwnership), preventing replay of the same signed challenge.
func (s *FileStore) ConsumeWalletChallenge(ctx context.Context, c domain.WalletChallenge, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	record, err := s.read(c.UserID)
	if err != nil {
		return err
	}
	key := hex.EncodeToString(c.AuthKeyID[:])
	stored, found := record.Challenges[key]
	if !found || stored.Consumed || stored.Challenge.Payload != c.Payload || stored.Challenge.Domain != c.Domain || !now.Before(stored.Challenge.ExpiresAt) {
		return domain.ErrWalletProofInvalid
	}
	stored.Consumed = true
	stored.Operation = "verify"
	record.Challenges[key] = stored
	return s.write(c.UserID, record)
}

func (s *FileStore) CommitWalletLink(ctx context.Context, c domain.WalletChallenge, link domain.WalletLink, hash [32]byte, allowReplacement bool, now time.Time, prepare func(domain.WalletLink) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.UserID != link.UserID || len(link.PublicKey) != 32 || link.Address == "" {
		return domain.ErrWalletProofInvalid
	}
	record, err := s.read(c.UserID)
	if err != nil {
		return err
	}
	key := hex.EncodeToString(c.AuthKeyID[:])
	stored, found := record.Challenges[key]
	if !found || stored.Challenge.Payload != c.Payload || stored.Challenge.Domain != c.Domain || !now.Before(stored.Challenge.ExpiresAt) {
		return domain.ErrWalletProofInvalid
	}
	if stored.Consumed {
		if stored.Operation != "import" || !bytes.Equal(stored.RequestHash, hash[:]) || record.Link == nil || !bytes.Equal(record.Link.PublicKey, link.PublicKey) {
			return domain.ErrWalletProofInvalid
		}
		// A retry after a crash between the file swap and its database side
		// effect must re-run the idempotent prepare hook to reconcile state.
		if prepare != nil {
			return prepare(*record.Link)
		}
		return nil
	}
	if record.Link != nil && !allowReplacement && !bytes.Equal(record.Link.PublicKey, link.PublicKey) {
		return domain.ErrWalletPasswordRequired
	}
	stored.Consumed = true
	stored.RequestHash = bytes.Clone(hash[:])
	stored.Operation = "import"
	record.Challenges[key] = stored
	link.PublicKey = bytes.Clone(link.PublicKey)
	record.Link = &link
	record.Key = nil
	return s.writePrepared(c.UserID, record, prepare)
}

// CommitWalletCreated persists a telesrv-generated wallet together with its
// sealed private key.
//
// Creation has no client-side secret to prove, so the ownership challenge only
// binds the operation to this authorization and makes a retry safe: when the
// challenge was already consumed by a creation, the stored link is returned and
// reused=true, and the freshly generated key material is discarded unwritten.
// The balance is deliberately NOT persisted here; a failing balance lookup must
// never leave a half-applied binding behind.
func (s *FileStore) CommitWalletCreated(
	ctx context.Context,
	c domain.WalletChallenge,
	link domain.WalletLink,
	key *StoredWalletKey,
	allowReplacement bool,
	now time.Time,
	prepare func(domain.WalletLink) error,
) (domain.WalletLink, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return domain.WalletLink{}, false, err
	}
	if c.UserID != link.UserID || len(link.PublicKey) != 32 || link.Address == "" || key == nil || key.Ciphertext == "" || key.Nonce == "" {
		return domain.WalletLink{}, false, domain.ErrWalletProofInvalid
	}
	record, err := s.read(c.UserID)
	if err != nil {
		return domain.WalletLink{}, false, err
	}
	key8 := hex.EncodeToString(c.AuthKeyID[:])
	stored, found := record.Challenges[key8]
	if !found || stored.Challenge.Payload != c.Payload || stored.Challenge.Domain != c.Domain || !now.Before(stored.Challenge.ExpiresAt) {
		return domain.WalletLink{}, false, domain.ErrWalletProofInvalid
	}
	if stored.Consumed {
		// Retry of a committed creation: answer with the wallet that won, and
		// never with the discarded candidate. Re-run the idempotent prepare hook
		// to reconcile a crash between the file swap and the database side effect.
		if stored.Operation != "create" || record.Link == nil || record.Key == nil || !bytes.Equal(stored.RequestHash, record.Link.PublicKey) {
			return domain.WalletLink{}, false, domain.ErrWalletProofInvalid
		}
		if prepare != nil {
			if err := prepare(*record.Link); err != nil {
				return domain.WalletLink{}, false, err
			}
		}
		return *record.Link, true, nil
	}
	if record.Link != nil && !allowReplacement && !bytes.Equal(record.Link.PublicKey, link.PublicKey) {
		return domain.WalletLink{}, false, domain.ErrWalletPasswordRequired
	}
	stored.Consumed = true
	stored.RequestHash = bytes.Clone(link.PublicKey)
	stored.Operation = "create"
	record.Challenges[key8] = stored
	link.PublicKey = bytes.Clone(link.PublicKey)
	record.Link = &link
	record.Key = key
	return link, false, s.writePrepared(c.UserID, record, prepare)
}

func (s *FileStore) WalletLinks(ctx context.Context, ids []int64) ([]domain.WalletLink, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	result := make([]domain.WalletLink, 0, len(ids))
	seen := make(map[int64]bool)
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		r, err := s.read(id)
		if err != nil {
			return nil, err
		}
		if r.Link != nil {
			result = append(result, *r.Link)
		}
	}
	return result, nil
}

// WalletUserByAddress maps a verified TON address back to the account bound to
// it. The wallet state directory is small (one file per bound account), so a
// directory scan is the honest implementation; it is only used to address an
// on-chain counterparty, not on any hot path.
func (s *FileStore) WalletUserByAddress(ctx context.Context, address string) (int64, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, false, err
	}
	want := canonicalWalletAddress(address)
	if want == "" {
		return 0, false, nil
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return 0, false, err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") || strings.HasPrefix(name, ".") {
			continue
		}
		userID, err := strconv.ParseInt(strings.TrimSuffix(name, ".json"), 10, 64)
		if err != nil || userID <= 0 {
			continue
		}
		record, err := s.read(userID)
		if err != nil {
			return 0, false, err
		}
		if record.Link != nil && canonicalWalletAddress(record.Link.Address) == want {
			return userID, true, nil
		}
	}
	return 0, false, nil
}

// canonicalWalletAddress normalizes a TON address for comparison, falling back
// to the trimmed raw string when it is not parseable.
func canonicalWalletAddress(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if addr, err := ton.ParseAddress(trimmed); err == nil {
		return addr.String()
	}
	return trimmed
}

// WalletKey returns the sealed custody key for a server-generated wallet. An
// imported wallet has no stored key, so found is false rather than an error.
func (s *FileStore) WalletKey(ctx context.Context, userID int64) (*StoredWalletKey, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	record, err := s.read(userID)
	if err != nil {
		return nil, false, err
	}
	if record.Key == nil {
		return nil, false, nil
	}
	key := *record.Key
	return &key, true, nil
}

// WalletBackup returns the stored encrypted phrase backup, if any.
func (s *FileStore) WalletBackup(ctx context.Context, userID int64) (domain.WalletBackup, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return domain.WalletBackup{}, false, err
	}
	record, err := s.read(userID)
	if err != nil {
		return domain.WalletBackup{}, false, err
	}
	if record.Backup == nil {
		return domain.WalletBackup{}, false, nil
	}
	return *record.Backup, true, nil
}

// CommitWalletBackup stores the client's encrypted phrase backup. A wallet must
// be bound first.
func (s *FileStore) CommitWalletBackup(ctx context.Context, userID int64, backup domain.WalletBackup) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if userID <= 0 || !backup.Enabled || backup.Token == "" || len(backup.Parts) == 0 {
		return ErrWalletStore
	}
	record, err := s.read(userID)
	if err != nil {
		return err
	}
	if record.Link == nil {
		return domain.ErrWalletProofInvalid
	}
	stored := backup
	stored.PublicKey = append([]byte(nil), backup.PublicKey...)
	stored.Parts = make([][]byte, len(backup.Parts))
	for i, part := range backup.Parts {
		stored.Parts[i] = append([]byte(nil), part...)
	}
	record.Backup = &stored
	return s.write(userID, record)
}

// ClearWalletBackup removes a stored phrase backup.
func (s *FileStore) ClearWalletBackup(ctx context.Context, userID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	record, err := s.read(userID)
	if err != nil {
		return err
	}
	if record.Backup == nil {
		return nil
	}
	record.Backup = nil
	return s.write(userID, record)
}

// ValidateKeyCipher fails startup if persisted custody keys cannot be opened by
// the configured master key. It also binds each secret to its stored public key.
func (s *FileStore) ValidateKeyCipher(keys *KeyCipher) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	dir, err := os.Open(s.dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	for {
		entries, err := dir.ReadDir(128)
		if err != nil && err != io.EOF {
			return err
		}
		for _, entry := range entries {
			name := entry.Name()
			if !strings.HasSuffix(name, ".json") {
				continue
			}
			id, parseErr := strconv.ParseInt(strings.TrimSuffix(name, ".json"), 10, 64)
			if parseErr != nil || entry.IsDir() {
				return ErrWalletStore
			}
			record, readErr := s.read(id)
			if readErr != nil {
				return readErr
			}
			if record.Key == nil {
				continue
			}
			if record.Link == nil {
				return ErrWalletStore
			}
			ciphertext, e := base64.RawStdEncoding.DecodeString(record.Key.Ciphertext)
			if e != nil {
				return ErrWalletStore
			}
			nonce, e := base64.RawStdEncoding.DecodeString(record.Key.Nonce)
			if e != nil {
				return ErrWalletStore
			}
			private, e := keys.Open(ciphertext, nonce)
			if e != nil {
				return ErrWalletKeyFile
			}
			valid := len(private) == ed25519.PrivateKeySize && bytes.Equal(ed25519.PrivateKey(private).Public().(ed25519.PublicKey), record.Link.PublicKey)
			clear(private)
			if !valid {
				return ErrWalletKeyFile
			}
		}
		if err == io.EOF {
			return nil
		}
	}
}

func (s *FileStore) CardLayout(userID int64, address string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.read(userID)
	if err != nil || record.Link == nil || record.Link.Address != address || record.CardAddress != address {
		return nil, err
	}
	return record.CardLayout, nil
}
func (s *FileStore) SetCardLayout(userID int64, address string, layout []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.read(userID)
	if err != nil {
		return err
	}
	if record.Link == nil || record.Link.Address != address {
		return ErrWalletStore
	}
	record.CardAddress, record.CardLayout = address, layout
	return s.write(userID, record)
}
