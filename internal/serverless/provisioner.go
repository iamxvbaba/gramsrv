package serverless

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"

	"telesrv/internal/domain"
)

// RegisterFunc registers (or rotates) an app's CLI secret.
type RegisterFunc func(ctx context.Context, appID, secret string, botID int64) error

// Provisioner mints CLI access tokens for bots that enable serverless. BotFather
// calls it through its provisioner hook.
type Provisioner struct {
	Register RegisterFunc
	Rand     func() (string, error)
}

// NewProvisioner returns a provisioner that registers apps through register.
func NewProvisioner(register RegisterFunc) *Provisioner {
	return &Provisioner{Register: register, Rand: randomProvisionSecret}
}

// ProvisionServerless mints and registers a token of the form app<id>:<secret>,
// keyed by the bot user id.
func (p *Provisioner) ProvisionServerless(ctx context.Context, botUserID int64) (string, error) {
	if p == nil || p.Register == nil {
		return "", ErrHostUnavailable
	}
	secret, err := p.Rand()
	if err != nil {
		return "", err
	}
	appID := fmt.Sprintf("app%d", botUserID)
	if err := p.Register(ctx, appID, secret, botUserID); err != nil {
		return "", err
	}
	return domain.FormatBotCLIToken(appID, secret), nil
}

// randomProvisionSecret returns a URL-safe secret whose characters satisfy the
// CLI token format.
func randomProvisionSecret() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
