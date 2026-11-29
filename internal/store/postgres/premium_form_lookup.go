package postgres

import (
	"context"
	"errors"

	"telesrv/internal/domain"
)

// PremiumPaymentFormByID reads a persisted Premium payment form so the payment
// reconciler can rebuild the exact settlement command.
func (s *PremiumStore) PremiumPaymentFormByID(ctx context.Context, buyerUserID, formID int64) (domain.PremiumPaymentForm, bool, error) {
	if s == nil || s.db == nil || buyerUserID <= 0 || formID == 0 {
		return domain.PremiumPaymentForm{}, false, nil
	}
	form, _, _, err := loadPremiumPaymentForm(ctx, s.db, buyerUserID, formID, false)
	if errors.Is(err, domain.ErrPremiumFormExpired) {
		return domain.PremiumPaymentForm{}, false, nil
	}
	if err != nil {
		return domain.PremiumPaymentForm{}, false, err
	}
	return form, true, nil
}
