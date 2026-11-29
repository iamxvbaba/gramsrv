package domain

import (
	"errors"
	"time"
)

var (
	ErrWalletProofInvalid     = errors.New("wallet ownership proof invalid")
	ErrWalletPasswordRequired = errors.New("wallet replacement requires password check")
)

type WalletLink struct {
	UserID    int64
	Address   string
	PublicKey []byte
}

type WalletChallenge struct {
	UserID    int64
	AuthKeyID [8]byte
	Payload   string
	Domain    string
	IssuedAt  time.Time
	ExpiresAt time.Time
}

// WalletBackup is the client's encrypted secret-phrase backup as telesrv stores
// it. The parts are opaque: the client encrypts and shards its own mnemonic and
// the server only relays the bytes, so it never needs the wallet's key
// derivation. The Token identifies the set; PublicKey is the key the client
// registered for the backup.
type WalletBackup struct {
	Enabled   bool
	Token     string
	PublicKey []byte
	Parts     [][]byte
	CreatedAt time.Time
}
