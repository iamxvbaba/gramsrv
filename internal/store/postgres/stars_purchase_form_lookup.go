package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"telesrv/internal/domain"
)

// StarsPurchaseFormByID reads a persisted fiat Stars form so the payment
// reconciler can rebuild the exact settlement command when the buyer never
// returned to the client. It mirrors the decoding in validateStarsPurchaseForm.
func (s *StarsPurchaseStore) StarsPurchaseFormByID(ctx context.Context, formID int64) (domain.StarsPurchaseForm, bool, error) {
	if s == nil || s.db == nil || formID == 0 {
		return domain.StarsPurchaseForm{}, false, nil
	}
	var buyerID int64
	var kind string
	var recipientID pgtype.Int8
	var spendPeerType pgtype.Text
	var spendPeerID pgtype.Int8
	var purposeJSON []byte
	var stars, amount int64
	var currency string
	var issuedAt, expiresAt int
	err := s.db.QueryRow(ctx, `
SELECT buyer_user_id,kind,recipient_user_id,spend_peer_type,spend_peer_id,purpose_json,stars,currency,amount,issued_at,expires_at
FROM stars_purchase_forms WHERE form_id=$1`, formID).
		Scan(&buyerID, &kind, &recipientID, &spendPeerType, &spendPeerID, &purposeJSON, &stars, &currency, &amount, &issuedAt, &expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.StarsPurchaseForm{}, false, nil
	}
	if err != nil {
		return domain.StarsPurchaseForm{}, false, fmt.Errorf("load stars purchase form: %w", err)
	}
	form := domain.StarsPurchaseForm{
		FormID:           formID,
		Kind:             domain.StarsPurchaseKind(kind),
		BuyerUserID:      buyerID,
		RecipientUserID:  nullableStarsRecipient(recipientID),
		SpendPurposePeer: nullableStarsPeer(spendPeerType, spendPeerID),
		Stars:            stars,
		Currency:         currency,
		Amount:           amount,
		IssuedAt:         issuedAt,
		ExpiresAt:        expiresAt,
	}
	if form.Kind == domain.StarsPurchaseGiveaway {
		var giveaway domain.StarsGiveawayPurchase
		if err := json.Unmarshal(purposeJSON, &giveaway); err != nil {
			return domain.StarsPurchaseForm{}, false, fmt.Errorf("decode stars giveaway purpose: %w", err)
		}
		form.Giveaway = &giveaway
	}
	return form, true, nil
}
